package webhook

import (
	"context"
	"fmt"
	"strings"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/realtime"
)

// Store defines the persistence operations required by Service.
type Store interface {
	CreateSubscription(ctx context.Context, sub domain.WebhookSubscription) (domain.WebhookSubscription, error)
	ListSubscriptionsByCampus(ctx context.Context, campusID string) ([]domain.WebhookSubscription, error)
	DeleteSubscription(ctx context.Context, campusID, id string) error
	ListDeliveriesBySubscription(ctx context.Context, campusID, subscriptionID string, limit int) ([]domain.WebhookDelivery, error)
}

// CreateSubscriptionInput holds admin-supplied parameters for registering a webhook.
type CreateSubscriptionInput struct {
	URL              string
	Events           []string
	SigningSecretRef string
}

// Service validates and manages outbound webhook subscriptions per campus.
type Service struct {
	store        Store
	allowHTTPDev bool
}

// NewService constructs a webhook Service.
func NewService(store Store, allowHTTPDev bool) *Service {
	return &Service{
		store:        store,
		allowHTTPDev: allowHTTPDev,
	}
}

// CreateSubscription validates the target URL (SSRF policy) and event types, then persists the subscription.
func (s *Service) CreateSubscription(ctx context.Context, campusID string, in CreateSubscriptionInput) (domain.WebhookSubscription, error) {
	if err := ValidateTargetURL(in.URL, s.allowHTTPDev); err != nil {
		return domain.WebhookSubscription{}, err
	}

	events, err := normalizeAndValidateEvents(in.Events)
	if err != nil {
		return domain.WebhookSubscription{}, err
	}

	return s.store.CreateSubscription(ctx, domain.WebhookSubscription{
		CampusID:         campusID,
		URL:              strings.TrimSpace(in.URL),
		Events:           events,
		SigningSecretRef: strings.TrimSpace(in.SigningSecretRef),
		Active:           true,
	})
}

// ListSubscriptions returns all webhook subscriptions for campusID.
func (s *Service) ListSubscriptions(ctx context.Context, campusID string) ([]domain.WebhookSubscription, error) {
	return s.store.ListSubscriptionsByCampus(ctx, campusID)
}

// DeleteSubscription removes a webhook subscription scoped to campusID.
func (s *Service) DeleteSubscription(ctx context.Context, campusID, id string) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: webhook id is required", domain.ErrInvalidWebhook)
	}
	return s.store.DeleteSubscription(ctx, campusID, id)
}

// ListDeliveries returns recent delivery attempts for a subscription scoped to campusID.
func (s *Service) ListDeliveries(ctx context.Context, campusID, subscriptionID string, limit int) ([]domain.WebhookDelivery, error) {
	if strings.TrimSpace(subscriptionID) == "" {
		return nil, fmt.Errorf("%w: webhook id is required", domain.ErrInvalidWebhook)
	}
	return s.store.ListDeliveriesBySubscription(ctx, campusID, subscriptionID, limit)
}

func normalizeAndValidateEvents(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: at least one event type is required", domain.ErrInvalidWebhook)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, ev := range raw {
		e := strings.ToLower(strings.TrimSpace(ev))
		switch realtime.EventType(e) {
		case realtime.EventRoomStatusChanged, realtime.EventClosureCreated, realtime.EventClosureDeleted:
		default:
			return nil, fmt.Errorf("%w: unsupported event type %q", domain.ErrInvalidWebhook, ev)
		}
		if _, dup := seen[e]; !dup {
			seen[e] = struct{}{}
			out = append(out, e)
		}
	}
	return out, nil
}
