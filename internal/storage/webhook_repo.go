package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// WebhookRepository manages durable webhook subscriptions and delivery queue rows.
type WebhookRepository struct {
	pool *pgxpool.Pool
}

// NewWebhookRepository constructs a WebhookRepository backed by pool.
func NewWebhookRepository(pool *pgxpool.Pool) *WebhookRepository {
	return &WebhookRepository{pool: pool}
}

// CreateSubscription persists a new webhook subscription for a campus.
func (r *WebhookRepository) CreateSubscription(ctx context.Context, sub domain.WebhookSubscription) (domain.WebhookSubscription, error) {
	const q = `
		INSERT INTO webhook_subscriptions (campus_id, url, events, signing_secret_ref, active)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, campus_id, url, events, signing_secret_ref, active, created_at
	`
	var out domain.WebhookSubscription
	err := r.pool.QueryRow(
		ctx, q,
		sub.CampusID, sub.URL, sub.Events, sub.SigningSecretRef, sub.Active,
	).Scan(
		&out.ID, &out.CampusID, &out.URL, &out.Events,
		&out.SigningSecretRef, &out.Active, &out.CreatedAt,
	)
	if err != nil {
		return domain.WebhookSubscription{}, fmt.Errorf("create webhook subscription: %w", err)
	}
	return out, nil
}

// ListSubscriptionsByCampus returns all webhook subscriptions belonging to campusID.
func (r *WebhookRepository) ListSubscriptionsByCampus(ctx context.Context, campusID string) ([]domain.WebhookSubscription, error) {
	const q = `
		SELECT id, campus_id, url, events, signing_secret_ref, active, created_at
		FROM webhook_subscriptions
		WHERE campus_id = $1
		ORDER BY created_at DESC
	`
	rows, err := r.pool.Query(ctx, q, campusID)
	if err != nil {
		return nil, fmt.Errorf("list webhook subscriptions: %w", err)
	}
	defer rows.Close()

	subs := []domain.WebhookSubscription{}
	for rows.Next() {
		var s domain.WebhookSubscription
		if err := rows.Scan(&s.ID, &s.CampusID, &s.URL, &s.Events, &s.SigningSecretRef, &s.Active, &s.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan webhook subscription: %w", err)
		}
		subs = append(subs, s)
	}
	return subs, rows.Err()
}

// ListActiveByCampusAndEvent returns active subscriptions for campusID interested in eventType.
func (r *WebhookRepository) ListActiveByCampusAndEvent(ctx context.Context, campusID, eventType string) ([]domain.WebhookSubscription, error) {
	const q = `
		SELECT id, campus_id, url, events, signing_secret_ref, active, created_at
		FROM webhook_subscriptions
		WHERE campus_id = $1
		  AND active = TRUE
		  AND $2 = ANY(events)
	`
	rows, err := r.pool.Query(ctx, q, campusID, eventType)
	if err != nil {
		return nil, fmt.Errorf("list active webhook subscriptions: %w", err)
	}
	defer rows.Close()

	subs := []domain.WebhookSubscription{}
	for rows.Next() {
		var s domain.WebhookSubscription
		if err := rows.Scan(&s.ID, &s.CampusID, &s.URL, &s.Events, &s.SigningSecretRef, &s.Active, &s.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan active webhook subscription: %w", err)
		}
		subs = append(subs, s)
	}
	return subs, rows.Err()
}

// DeleteSubscription removes a webhook subscription scoped to campusID (cascading deliveries).
func (r *WebhookRepository) DeleteSubscription(ctx context.Context, campusID, id string) error {
	const q = `
		DELETE FROM webhook_subscriptions
		WHERE campus_id = $1 AND id = $2
	`
	tag, err := r.pool.Exec(ctx, q, campusID, id)
	if err != nil {
		return fmt.Errorf("delete webhook subscription %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrWebhookNotFound
	}
	return nil
}

// EnqueueDelivery idempotently queues a webhook delivery (ignoring duplicate (subscription_id, event_id)).
func (r *WebhookRepository) EnqueueDelivery(ctx context.Context, subscriptionID, eventID, eventType string, payload []byte) error {
	const q = `
		INSERT INTO webhook_deliveries (subscription_id, event_id, event_type, payload, status, attempts, next_attempt_at)
		VALUES ($1, $2, $3, $4, 'pending', 0, NOW())
		ON CONFLICT (subscription_id, event_id) DO NOTHING
	`
	if _, err := r.pool.Exec(ctx, q, subscriptionID, eventID, eventType, payload); err != nil {
		return fmt.Errorf("enqueue webhook delivery: %w", err)
	}
	return nil
}

// ClaimDueDeliveries atomically claims up to limit due pending/failed deliveries
// using FOR UPDATE OF d SKIP LOCKED and advances next_attempt_at by leaseDuration
// so locks are released before outbound HTTP calls begin.
func (r *WebhookRepository) ClaimDueDeliveries(ctx context.Context, now time.Time, leaseDuration time.Duration, limit int) ([]domain.ClaimedWebhookDelivery, error) {
	if limit <= 0 {
		limit = 20
	}
	if leaseDuration <= 0 {
		leaseDuration = 60 * time.Second
	}

	const q = `
		WITH claimed AS (
			SELECT d.id
			FROM webhook_deliveries d
			JOIN webhook_subscriptions s ON s.id = d.subscription_id
			WHERE d.status IN ('pending', 'failed')
			  AND d.next_attempt_at <= $1
			  AND s.active = TRUE
			ORDER BY d.next_attempt_at ASC
			LIMIT $2
			FOR UPDATE OF d SKIP LOCKED
		)
		UPDATE webhook_deliveries d
		SET next_attempt_at = $3
		FROM claimed c, webhook_subscriptions s
		WHERE d.id = c.id
		  AND s.id = d.subscription_id
		RETURNING
			d.id, d.subscription_id, d.event_id, d.event_type, d.payload,
			d.status, d.attempts, d.next_attempt_at, d.last_http_status,
			d.last_error, d.created_at, d.delivered_at,
			s.url, s.signing_secret_ref
	`

	rows, err := r.pool.Query(ctx, q, now.UTC(), limit, now.UTC().Add(leaseDuration))
	if err != nil {
		return nil, fmt.Errorf("claim due webhook deliveries: %w", err)
	}
	defer rows.Close()

	claimed := []domain.ClaimedWebhookDelivery{}
	for rows.Next() {
		var item domain.ClaimedWebhookDelivery
		var statusStr string
		if err := rows.Scan(
			&item.ID, &item.SubscriptionID, &item.EventID, &item.EventType, &item.Payload,
			&statusStr, &item.Attempts, &item.NextAttemptAt, &item.LastHTTPStatus,
			&item.LastError, &item.CreatedAt, &item.DeliveredAt,
			&item.TargetURL, &item.SigningSecretRef,
		); err != nil {
			return nil, fmt.Errorf("scan claimed webhook delivery: %w", err)
		}
		item.Status = domain.WebhookDeliveryStatus(statusStr)
		claimed = append(claimed, item)
	}
	return claimed, rows.Err()
}

// MarkDelivered records a successful 2xx webhook delivery.
func (r *WebhookRepository) MarkDelivered(ctx context.Context, deliveryID string, httpStatus int, deliveredAt time.Time) error {
	const q = `
		UPDATE webhook_deliveries
		SET status = 'delivered',
		    attempts = attempts + 1,
		    last_http_status = $2,
		    last_error = '',
		    delivered_at = $3
		WHERE id = $1
	`
	if _, err := r.pool.Exec(ctx, q, deliveryID, httpStatus, deliveredAt.UTC()); err != nil {
		return fmt.Errorf("mark webhook delivery %s delivered: %w", deliveryID, err)
	}
	return nil
}

// MarkRetryOrDead records a failed attempt, scheduling exponential backoff or marking dead.
func (r *WebhookRepository) MarkRetryOrDead(ctx context.Context, deliveryID string, status domain.WebhookDeliveryStatus, httpStatus *int, lastErr string, nextAttemptAt time.Time) error {
	const q = `
		UPDATE webhook_deliveries
		SET status = $2,
		    attempts = attempts + 1,
		    last_http_status = $3,
		    last_error = $4,
		    next_attempt_at = $5
		WHERE id = $1
	`
	if _, err := r.pool.Exec(ctx, q, deliveryID, string(status), httpStatus, lastErr, nextAttemptAt.UTC()); err != nil {
		return fmt.Errorf("mark webhook delivery %s %s: %w", deliveryID, status, err)
	}
	return nil
}

// ListDeliveriesBySubscription returns recent delivery rows for a subscription scoped to campusID.
func (r *WebhookRepository) ListDeliveriesBySubscription(ctx context.Context, campusID, subscriptionID string, limit int) ([]domain.WebhookDelivery, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}

	// Verify subscription exists in campusID first so cross-campus lookups return ErrWebhookNotFound.
	const existsQ = `SELECT 1 FROM webhook_subscriptions WHERE campus_id = $1 AND id = $2`
	var one int
	if err := r.pool.QueryRow(ctx, existsQ, campusID, subscriptionID).Scan(&one); err != nil {
		return nil, domain.ErrWebhookNotFound
	}

	const q = `
		SELECT id, subscription_id, event_id, event_type, payload,
		       status, attempts, next_attempt_at, last_http_status,
		       last_error, created_at, delivered_at
		FROM webhook_deliveries
		WHERE subscription_id = $1
		ORDER BY created_at DESC
		LIMIT $2
	`
	rows, err := r.pool.Query(ctx, q, subscriptionID, limit)
	if err != nil {
		return nil, fmt.Errorf("list webhook deliveries: %w", err)
	}
	defer rows.Close()

	deliveries := []domain.WebhookDelivery{}
	for rows.Next() {
		var d domain.WebhookDelivery
		var statusStr string
		if err := rows.Scan(
			&d.ID, &d.SubscriptionID, &d.EventID, &d.EventType, &d.Payload,
			&statusStr, &d.Attempts, &d.NextAttemptAt, &d.LastHTTPStatus,
			&d.LastError, &d.CreatedAt, &d.DeliveredAt,
		); err != nil {
			return nil, fmt.Errorf("scan webhook delivery: %w", err)
		}
		d.Status = domain.WebhookDeliveryStatus(statusStr)
		deliveries = append(deliveries, d)
	}
	return deliveries, rows.Err()
}
