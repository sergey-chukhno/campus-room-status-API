package storage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

func TestWebhookRepository_CRUDQueueAndSkipLocked(t *testing.T) {
	pool, _ := setupTestDB(t)
	campusRepo := NewCampusRepository(pool)
	webhookRepo := NewWebhookRepository(pool)
	ctx := context.Background()

	campusA, err := campusRepo.Create(ctx, domain.Campus{Slug: "wh-a", Name: "WH A", IsDefault: true})
	if err != nil {
		t.Fatalf("create campus A: %v", err)
	}
	campusB, err := campusRepo.Create(ctx, domain.Campus{Slug: "wh-b", Name: "WH B", IsDefault: false})
	if err != nil {
		t.Fatalf("create campus B: %v", err)
	}

	sub, err := webhookRepo.CreateSubscription(ctx, domain.WebhookSubscription{
		CampusID:         campusA.ID,
		URL:              "https://hooks.example.org/campus",
		Events:           []string{"room.status_changed", "closure.created"},
		SigningSecretRef: "test-secret",
		Active:           true,
	})
	if err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}

	// Campus isolation: Campus B cannot list or delete Campus A's subscription
	subsB, err := webhookRepo.ListSubscriptionsByCampus(ctx, campusB.ID)
	if err != nil {
		t.Fatalf("ListSubscriptionsByCampus B: %v", err)
	}
	if len(subsB) != 0 {
		t.Fatalf("expected 0 subscriptions for campus B, got %d", len(subsB))
	}
	if err := webhookRepo.DeleteSubscription(ctx, campusB.ID, sub.ID); !errors.Is(err, domain.ErrWebhookNotFound) {
		t.Fatalf("expected ErrWebhookNotFound deleting cross-campus sub, got %v", err)
	}

	// Enqueue delivery idempotently (second call with same event_id must not duplicate)
	eventID := "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	payload := []byte(`{"id":"7c9e6679-7425-40de-944b-e07fc1f90ae7","type":"room.status_changed"}`)
	if err := webhookRepo.EnqueueDelivery(ctx, sub.ID, eventID, "room.status_changed", payload); err != nil {
		t.Fatalf("EnqueueDelivery 1: %v", err)
	}
	if err := webhookRepo.EnqueueDelivery(ctx, sub.ID, eventID, "room.status_changed", payload); err != nil {
		t.Fatalf("EnqueueDelivery 2 (idempotent): %v", err)
	}

	now := time.Now().UTC().Add(time.Second)

	// First claim returns 1 delivery and leases it for 60s
	claimed1, err := webhookRepo.ClaimDueDeliveries(ctx, now, 60*time.Second, 10)
	if err != nil {
		t.Fatalf("ClaimDueDeliveries 1: %v", err)
	}
	if len(claimed1) != 1 || claimed1[0].TargetURL != sub.URL {
		t.Fatalf("unexpected claimed1: %+v", claimed1)
	}

	// Second immediate claim returns 0 (leased / skipped)
	claimed2, err := webhookRepo.ClaimDueDeliveries(ctx, now, 60*time.Second, 10)
	if err != nil {
		t.Fatalf("ClaimDueDeliveries 2: %v", err)
	}
	if len(claimed2) != 0 {
		t.Fatalf("expected 0 leased deliveries on second claim, got %d", len(claimed2))
	}

	// Mark retry -> failed with attempts=1
	status503 := 503
	if err := webhookRepo.MarkRetryOrDead(ctx, claimed1[0].ID, domain.WebhookDeliveryFailed, &status503, "upstream 503", now.Add(30*time.Second)); err != nil {
		t.Fatalf("MarkRetryOrDead: %v", err)
	}

	// Claim again after backoff expires and mark delivered
	claimed3, err := webhookRepo.ClaimDueDeliveries(ctx, now.Add(35*time.Second), 60*time.Second, 10)
	if err != nil {
		t.Fatalf("ClaimDueDeliveries 3: %v", err)
	}
	if len(claimed3) != 1 || claimed3[0].Attempts != 1 {
		t.Fatalf("expected 1 retry delivery with attempts=1, got %+v", claimed3)
	}

	if err := webhookRepo.MarkDelivered(ctx, claimed3[0].ID, 200, now.Add(36*time.Second)); err != nil {
		t.Fatalf("MarkDelivered: %v", err)
	}

	deliveries, err := webhookRepo.ListDeliveriesBySubscription(ctx, campusA.ID, sub.ID, 10)
	if err != nil {
		t.Fatalf("ListDeliveriesBySubscription: %v", err)
	}
	if len(deliveries) != 1 || deliveries[0].Status != domain.WebhookDeliveryDelivered || deliveries[0].Attempts != 2 {
		t.Fatalf("unexpected delivery history: %+v", deliveries)
	}

	// Delete subscription cascades cleanly
	if err := webhookRepo.DeleteSubscription(ctx, campusA.ID, sub.ID); err != nil {
		t.Fatalf("DeleteSubscription: %v", err)
	}
}
