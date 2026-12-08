package webhook

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/realtime"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type stubQueueStore struct {
	claimed      []domain.ClaimedWebhookDelivery
	deliveredID  string
	deliveredSt  int
	retryID      string
	retryStatus  domain.WebhookDeliveryStatus
	retryCode    *int
	retryNextAt  time.Time
}

func (s *stubQueueStore) ListActiveByCampusAndEvent(_ context.Context, _, _ string) ([]domain.WebhookSubscription, error) {
	return nil, nil
}
func (s *stubQueueStore) EnqueueDelivery(_ context.Context, _, _, _ string, _ []byte) error {
	return nil
}
func (s *stubQueueStore) ClaimDueDeliveries(_ context.Context, _ time.Time, _ time.Duration, _ int) ([]domain.ClaimedWebhookDelivery, error) {
	return s.claimed, nil
}
func (s *stubQueueStore) MarkDelivered(_ context.Context, id string, code int, _ time.Time) error {
	s.deliveredID = id
	s.deliveredSt = code
	return nil
}
func (s *stubQueueStore) MarkRetryOrDead(_ context.Context, id string, status domain.WebhookDeliveryStatus, code *int, _ string, nextAt time.Time) error {
	s.retryID = id
	s.retryStatus = status
	s.retryCode = code
	s.retryNextAt = nextAt
	return nil
}

func TestWorker_ProcessBatch_SignedSuccessAndDeadLetter(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	payload := []byte(`{"id":"evt-123","type":"room.status_changed"}`)
	secret := "whsec_live_test"

	// 1. Successful signed 200 delivery
	var gotSig, gotEvent, gotDelivery string
	storeOK := &stubQueueStore{
		claimed: []domain.ClaimedWebhookDelivery{
			{
				WebhookDelivery: domain.WebhookDelivery{
					ID:        "del-1",
					EventID:   "evt-123",
					EventType: string(realtime.EventRoomStatusChanged),
					Payload:   payload,
					Attempts:  0,
				},
				TargetURL:        "https://hooks.example.org/campus",
				SigningSecretRef: secret,
			},
		},
	}

	clientOK := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotSig = r.Header.Get(HeaderSignature)
			gotEvent = r.Header.Get(HeaderEvent)
			gotDelivery = r.Header.Get(HeaderDelivery)
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader("ok")),
			}, nil
		}),
	}

	wOK := NewWorker(storeOK, nil, nil).WithHTTPClient(clientOK).WithClock(func() time.Time { return now })
	if n := wOK.ProcessBatch(context.Background()); n != 1 {
		t.Fatalf("ProcessBatch returned %d, want 1", n)
	}
	if storeOK.deliveredID != "del-1" || storeOK.deliveredSt != 200 {
		t.Fatalf("expected del-1 delivered with 200, got %s (%d)", storeOK.deliveredID, storeOK.deliveredSt)
	}
	if !VerifySignature(secret, payload, gotSig) {
		t.Errorf("receiver HMAC verification failed for signature %q", gotSig)
	}
	if gotEvent != string(realtime.EventRoomStatusChanged) || gotDelivery != "evt-123" {
		t.Errorf("unexpected webhook headers: event=%q delivery=%q", gotEvent, gotDelivery)
	}

	// 2. Attempt 5 failure (Attempts == 4 prior) -> transitions to dead letter
	storeDead := &stubQueueStore{
		claimed: []domain.ClaimedWebhookDelivery{
			{
				WebhookDelivery: domain.WebhookDelivery{
					ID:        "del-5",
					EventID:   "evt-999",
					EventType: string(realtime.EventClosureCreated),
					Payload:   payload,
					Attempts:  4,
				},
				TargetURL: "https://hooks.example.org/campus",
			},
		},
	}
	client503 := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader("down")),
			}, nil
		}),
	}
	wDead := NewWorker(storeDead, nil, nil).WithHTTPClient(client503).WithClock(func() time.Time { return now })
	wDead.ProcessBatch(context.Background())

	if storeDead.retryID != "del-5" || storeDead.retryStatus != domain.WebhookDeliveryDead {
		t.Fatalf("expected del-5 marked dead on 5th failure, got %s (%s)", storeDead.retryID, storeDead.retryStatus)
	}
	if storeDead.retryCode == nil || *storeDead.retryCode != 503 {
		t.Errorf("expected last_http_status=503, got %v", storeDead.retryCode)
	}
}
