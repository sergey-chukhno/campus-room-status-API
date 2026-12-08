package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/webhook"
)

type memWebhookStore struct {
	subs       map[string]domain.WebhookSubscription
	deliveries map[string][]domain.WebhookDelivery
}

func newMemWebhookStore() *memWebhookStore {
	return &memWebhookStore{
		subs:       make(map[string]domain.WebhookSubscription),
		deliveries: make(map[string][]domain.WebhookDelivery),
	}
}

func (m *memWebhookStore) CreateSubscription(_ context.Context, sub domain.WebhookSubscription) (domain.WebhookSubscription, error) {
	sub.ID = "wh-1"
	sub.CreatedAt = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	m.subs[sub.ID] = sub
	return sub, nil
}

func (m *memWebhookStore) ListSubscriptionsByCampus(_ context.Context, campusID string) ([]domain.WebhookSubscription, error) {
	out := []domain.WebhookSubscription{}
	for _, s := range m.subs {
		if s.CampusID == campusID {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *memWebhookStore) DeleteSubscription(_ context.Context, campusID, id string) error {
	s, ok := m.subs[id]
	if !ok || s.CampusID != campusID {
		return domain.ErrWebhookNotFound
	}
	delete(m.subs, id)
	return nil
}

func (m *memWebhookStore) ListDeliveriesBySubscription(_ context.Context, campusID, id string, _ int) ([]domain.WebhookDelivery, error) {
	s, ok := m.subs[id]
	if !ok || s.CampusID != campusID {
		return nil, domain.ErrWebhookNotFound
	}
	return m.deliveries[id], nil
}

func TestWebhookHandlers_AuthSSRFAndCRUD(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	campus := domain.Campus{ID: "c-1", Slug: "paris", Name: "Paris", IsDefault: true}
	store := newMemWebhookStore()
	svc := webhook.NewService(store, false)

	router := NewRouter(RouterOptions{
		Version:        "test",
		CampusResolver: staticCampusResolver{def: campus, campuses: map[string]domain.Campus{"paris": campus}},
		WebhookService: svc,
		AdminAPIKeys:   []string{"secret-admin-key"},
		NowFn:          func() time.Time { return now },
	})

	// 1. Missing API key -> 401
	rec401 := httptest.NewRecorder()
	router.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/api/v1/admin/webhooks", nil))
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("missing key status = %d, want 401", rec401.Code)
	}

	// 2. SSRF URL (cloud metadata) -> 400
	ssrfBody := `{"url":"https://169.254.169.254/latest/meta-data/","events":["room.status_changed"]}`
	reqSSRF := httptest.NewRequest(http.MethodPost, "/api/v1/admin/webhooks", bytes.NewBufferString(ssrfBody))
	reqSSRF.Header.Set("X-API-Key", "secret-admin-key")
	recSSRF := httptest.NewRecorder()
	router.ServeHTTP(recSSRF, reqSSRF)
	if recSSRF.Code != http.StatusBadRequest {
		t.Fatalf("SSRF url status = %d, want 400 (body: %s)", recSSRF.Code, recSSRF.Body.String())
	}

	// 3. Valid HTTPS webhook -> 201, secret is NEVER echoed in response
	validBody := `{"url":"https://hooks.example.org/campus","events":["room.status_changed","closure.created"],"signing_secret_ref":"super-secret-value"}`
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/v1/admin/webhooks", bytes.NewBufferString(validBody))
	reqCreate.Header.Set("X-API-Key", "secret-admin-key")
	recCreate := httptest.NewRecorder()
	router.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("valid webhook status = %d, want 201 (body: %s)", recCreate.Code, recCreate.Body.String())
	}
	if strings.Contains(recCreate.Body.String(), "super-secret-value") {
		t.Fatal("webhook signing secret leaked in HTTP response!")
	}
	var created webhookSubscriptionDTO
	if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created webhook: %v", err)
	}
	if !created.HasSigningSecret || created.ID != "wh-1" {
		t.Errorf("unexpected created dto: %+v", created)
	}

	// 4. List webhooks -> 200 (1 item)
	reqList := httptest.NewRequest(http.MethodGet, "/api/v1/admin/webhooks", nil)
	reqList.Header.Set("X-API-Key", "secret-admin-key")
	recList := httptest.NewRecorder()
	router.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("list webhooks status = %d, want 200", recList.Code)
	}

	// 5. List deliveries -> 200
	reqDel := httptest.NewRequest(http.MethodGet, "/api/v1/admin/webhooks/wh-1/deliveries", nil)
	reqDel.Header.Set("X-API-Key", "secret-admin-key")
	recDel := httptest.NewRecorder()
	router.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusOK {
		t.Fatalf("list deliveries status = %d, want 200", recDel.Code)
	}

	// 6. Delete webhook -> 204
	reqDelete := httptest.NewRequest(http.MethodDelete, "/api/v1/admin/webhooks/wh-1", nil)
	reqDelete.Header.Set("X-API-Key", "secret-admin-key")
	recDelete := httptest.NewRecorder()
	router.ServeHTTP(recDelete, reqDelete)
	if recDelete.Code != http.StatusNoContent {
		t.Fatalf("delete webhook status = %d, want 204", recDelete.Code)
	}
}
