package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/realtime"
)

const (
	MaxDeliveryAttempts   = 5
	defaultPollInterval   = 2 * time.Second
	defaultClaimLease     = 60 * time.Second
	defaultClaimBatchSize = 20
	maxResponseReadBytes  = 4096
)

// backoffSchedule defines exponential retry delays after attempt 1..4;
// attempt 5 transitions the delivery to 'dead'.
var backoffSchedule = []time.Duration{
	30 * time.Second,
	2 * time.Minute,
	10 * time.Minute,
	30 * time.Minute,
}

// QueueStore defines the durable queue operations required by Enqueuer and Worker.
type QueueStore interface {
	ListActiveByCampusAndEvent(ctx context.Context, campusID, eventType string) ([]domain.WebhookSubscription, error)
	EnqueueDelivery(ctx context.Context, subscriptionID, eventID, eventType string, payload []byte) error
	ClaimDueDeliveries(ctx context.Context, now time.Time, leaseDuration time.Duration, limit int) ([]domain.ClaimedWebhookDelivery, error)
	MarkDelivered(ctx context.Context, deliveryID string, httpStatus int, deliveredAt time.Time) error
	MarkRetryOrDead(ctx context.Context, deliveryID string, status domain.WebhookDeliveryStatus, httpStatus *int, lastErr string, nextAttemptAt time.Time) error
}

// Worker subscribes to realtime.Broker to enqueue durable deliveries and polls
// PostgreSQL using FOR UPDATE SKIP LOCKED to dispatch signed HTTP POSTs with backoff.
type Worker struct {
	store        QueueStore
	broker       *realtime.Broker
	httpClient   *http.Client
	logger       *slog.Logger
	pollInterval time.Duration
	nowFn        func() time.Time
}

// NewWorker constructs a webhook Worker backed by an SSRF-safe HTTP client.
func NewWorker(store QueueStore, broker *realtime.Broker, logger *slog.Logger) *Worker {
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{
		store:        store,
		broker:       broker,
		httpClient:   NewSafeHTTPClient(10 * time.Second),
		logger:       logger,
		pollInterval: defaultPollInterval,
		nowFn:        func() time.Time { return time.Now().UTC() },
	}
}

// WithHTTPClient overrides the HTTP client (for deterministic unit tests without TCP sockets).
func (w *Worker) WithHTTPClient(client *http.Client) *Worker {
	if client != nil {
		w.httpClient = client
	}
	return w
}

// WithClock overrides the clock for deterministic unit tests.
func (w *Worker) WithClock(nowFn func() time.Time) *Worker {
	if nowFn != nil {
		w.nowFn = nowFn
	}
	return w
}

// RunEnqueuer listens to realtime.Broker and durably persists matching deliveries until ctx is cancelled.
func (w *Worker) RunEnqueuer(ctx context.Context) {
	if w.broker == nil || w.store == nil {
		return
	}
	ch, unsub := w.broker.Subscribe(realtime.Filter{})
	defer unsub()

	for {
		select {
		case <-ctx.Done():
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			w.enqueueEvent(ctx, evt)
		}
	}
}

func (w *Worker) enqueueEvent(ctx context.Context, evt realtime.Event) {
	opCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	subs, err := w.store.ListActiveByCampusAndEvent(opCtx, evt.CampusID, string(evt.Type))
	if err != nil {
		w.logger.Warn("webhook enqueuer failed to list subscriptions", "campus_id", evt.CampusID, "event_type", evt.Type, "error", err)
		return
	}
	if len(subs) == 0 {
		return
	}

	payload, err := json.Marshal(evt)
	if err != nil {
		w.logger.Warn("webhook enqueuer failed to marshal event", "event_id", evt.ID, "error", err)
		return
	}

	for _, sub := range subs {
		if err := w.store.EnqueueDelivery(opCtx, sub.ID, evt.ID, string(evt.Type), payload); err != nil {
			w.logger.Warn("webhook enqueuer failed to enqueue delivery", "subscription_id", sub.ID, "event_id", evt.ID, "error", err)
		}
	}
}

// RunDispatcher periodically claims due deliveries and dispatches them until ctx is cancelled.
func (w *Worker) RunDispatcher(ctx context.Context) {
	if w.store == nil {
		return
	}
	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		w.ProcessBatch(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ProcessBatch claims up to defaultClaimBatchSize due deliveries and dispatches each one.
func (w *Worker) ProcessBatch(ctx context.Context) int {
	opCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	claimed, err := w.store.ClaimDueDeliveries(opCtx, w.nowFn().UTC(), defaultClaimLease, defaultClaimBatchSize)
	cancel()
	if err != nil {
		w.logger.Warn("webhook dispatcher failed to claim due deliveries", "error", err)
		return 0
	}

	for _, item := range claimed {
		if ctx.Err() != nil {
			break
		}
		w.deliverOne(ctx, item)
	}
	return len(claimed)
}

func (w *Worker) deliverOne(ctx context.Context, item domain.ClaimedWebhookDelivery) {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, item.TargetURL, bytes.NewReader(item.Payload))
	if err != nil {
		w.recordFailure(ctx, item, nil, fmt.Sprintf("build request: %v", err))
		return
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "RoomStatusCampus-Webhook/1.0")
	req.Header.Set(HeaderEvent, item.EventType)
	req.Header.Set(HeaderDelivery, item.EventID)

	if secret := ResolveSigningSecret(item.SigningSecretRef); secret != "" {
		req.Header.Set(HeaderSignature, SignPayload(secret, item.Payload))
	}

	resp, err := w.httpClient.Do(req) // #nosec G704 -- TargetURL is SSRF-validated at registration and dial time by NewSafeHTTPClient
	if err != nil {
		w.recordFailure(ctx, item, nil, truncateErr(err.Error()))
		return
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseReadBytes))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		saveCtx, saveCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer saveCancel()
		if err := w.store.MarkDelivered(saveCtx, item.ID, resp.StatusCode, w.nowFn().UTC()); err != nil {
			w.logger.Warn("webhook mark delivered failed", "delivery_id", item.ID, "error", err)
		}
		return
	}

	code := resp.StatusCode
	w.recordFailure(ctx, item, &code, fmt.Sprintf("non-2xx response status %d", resp.StatusCode))
}

func (w *Worker) recordFailure(ctx context.Context, item domain.ClaimedWebhookDelivery, httpStatus *int, errMsg string) {
	nextAttemptNum := item.Attempts + 1
	status := domain.WebhookDeliveryFailed
	nextAt := w.nowFn().UTC()

	if nextAttemptNum >= MaxDeliveryAttempts {
		status = domain.WebhookDeliveryDead
	} else {
		delayIdx := nextAttemptNum - 1
		if delayIdx >= len(backoffSchedule) {
			delayIdx = len(backoffSchedule) - 1
		}
		nextAt = nextAt.Add(backoffSchedule[delayIdx])
	}

	saveCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := w.store.MarkRetryOrDead(saveCtx, item.ID, status, httpStatus, truncateErr(errMsg), nextAt); err != nil {
		w.logger.Warn("webhook mark retry/dead failed", "delivery_id", item.ID, "status", status, "error", err)
	}
}

func truncateErr(s string) string {
	const maxLen = 500
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
