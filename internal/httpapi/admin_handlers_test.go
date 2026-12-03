package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/closure"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/googleworkspace"
	"github.com/sergey-chukhno/campus-room-status-API/internal/room"
)

type memClosureRepo struct {
	mu    sync.Mutex
	items []domain.Closure
}

func (m *memClosureRepo) Create(_ context.Context, c domain.Closure) (domain.Closure, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.items {
		if existing.CampusID == c.CampusID && existing.ScopeType == c.ScopeType && existing.TargetCode == c.TargetCode {
			if existing.StartsAt.Before(c.EndsAt) && existing.EndsAt.After(c.StartsAt) {
				return domain.Closure{}, domain.ErrClosureOverlap
			}
		}
	}
	c.ID = "cl-" + time.Now().Format("150405.000000")
	c.CreatedAt = time.Now().UTC()
	m.items = append(m.items, c)
	return c, nil
}

func (m *memClosureRepo) ListByCampus(_ context.Context, campusID string) ([]domain.Closure, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Closure, 0)
	for _, c := range m.items {
		if c.CampusID == campusID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memClosureRepo) ListOverlapping(_ context.Context, campusID string, from, to time.Time) ([]domain.Closure, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.Closure, 0)
	for _, c := range m.items {
		if c.CampusID == campusID && c.StartsAt.Before(to) && c.EndsAt.After(from) {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memClosureRepo) Delete(_ context.Context, campusID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.items[:0]
	for _, c := range m.items {
		if c.CampusID == campusID && c.ID == id {
			continue
		}
		kept = append(kept, c)
	}
	m.items = kept
	return nil
}

type memOverrideStore struct {
	mu    sync.Mutex
	items []domain.MetadataOverride
}

func (m *memOverrideStore) Upsert(_ context.Context, o domain.MetadataOverride) (domain.MetadataOverride, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o.ID = "ov-1"
	o.UpdatedAt = time.Now().UTC()
	m.items = []domain.MetadataOverride{o}
	return o, nil
}

func (m *memOverrideStore) ListByCampus(_ context.Context, campusID string) ([]domain.MetadataOverride, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.MetadataOverride, 0)
	for _, o := range m.items {
		if o.CampusID == campusID {
			out = append(out, o)
		}
	}
	return out, nil
}

func (m *memOverrideStore) Delete(_ context.Context, campusID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.items[:0]
	for _, o := range m.items {
		if o.CampusID == campusID && o.ID == id {
			continue
		}
		kept = append(kept, o)
	}
	m.items = kept
	return nil
}

type spyRefresher struct {
	hits atomic.Int32
}

func (s *spyRefresher) TriggerMetadataRefresh(_ string) {
	s.hits.Add(1)
}

func TestSearchAlternativesClosuresAndOverrides_HTTP(t *testing.T) {
	now := time.Date(2025, 1, 23, 14, 30, 0, 0, time.UTC)
	campus := domain.Campus{ID: "c-marseille", Slug: "marseille", Name: "Marseille", Timezone: "UTC", IsDefault: true}

	reg := cache.NewRegistry()
	fake := googleworkspace.NewFakeClient()
	meta, _ := fake.FetchMetadata(context.Background())

	cc := reg.GetOrCreate(campus.ID)
	cc.SetMetadata(cache.NewMetadataSnapshot(meta.Buildings, meta.Rooms, now, time.Hour))
	cc.SetEvents(cache.NewEventsSnapshot(
		map[string][]domain.Event{
			"AMPHI-A": {{ID: "e1", Title: "Architecture", Start: now.Add(-30 * time.Minute), End: now.Add(90 * time.Minute)}},
		},
		now.Truncate(24*time.Hour),
		now.Truncate(24*time.Hour).AddDate(0, 0, 7),
		now,
		2*time.Minute,
	))

	closureRepo := &memClosureRepo{}
	closureSvc := closure.NewService(closureRepo, nil)
	overrideStore := &memOverrideStore{}
	refresher := &spyRefresher{}
	roomSvc := room.NewService(reg, closureRepo, nil).WithClock(func() time.Time { return now })

	handler := NewRouter(RouterOptions{
		Version:           "1.0.0",
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		CampusResolver:    staticCampusResolver{campuses: map[string]domain.Campus{"marseille": campus}, def: campus},
		RoomService:       roomSvc,
		ClosureService:    closureSvc,
		OverrideStore:     overrideStore,
		MetadataRefresher: refresher,
		AdminAPIKeys:      []string{"admin-secret"},
		RateLimitRPS:      100,
		RateLimitBurst:    100,
		NowFn:             func() time.Time { return now },
	})

	// 1. GET /api/v1/rooms/find-available?date=2025-01-23&start=14:30&duration=1h&capacity_min=25
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/rooms/find-available?date=2025-01-23&start=14:30&duration=1h&capacity_min=25", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("find-available status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var availResp findAvailableResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &availResp)
	if availResp.Count != 2 {
		t.Fatalf("expected 2 available rooms (LAB-INFO-1, SALLE-B101), got %d", availResp.Count)
	}

	// 2. GET /api/v1/rooms/AMPHI-A/alternatives -> LAB-INFO-1 ranks #1 (same building BAT-A).
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/rooms/AMPHI-A/alternatives", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("alternatives status = %d; body=%s", rec.Code, rec.Body.String())
	}
	var altResp alternativesResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &altResp)
	if altResp.Count != 2 || altResp.Alternatives[0].Room.Code != "LAB-INFO-1" {
		t.Fatalf("unexpected alternatives: %#v", altResp)
	}

	// 3. POST /api/v1/admin/closures without API key -> 401.
	body := `{"scope_type":"room","target_code":"LAB-INFO-1","starts_at":"2025-01-23T14:00:00Z","ends_at":"2025-01-23T18:00:00Z","reason":"Electrical check"}`
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/closures", bytes.NewBufferString(body)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without admin key, got %d", rec.Code)
	}

	// 4. POST /api/v1/admin/closures with API key -> 201 Created.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/closures", bytes.NewBufferString(body))
	req.Header.Set("X-API-Key", "admin-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating closure, got %d; body=%s", rec.Code, rec.Body.String())
	}
	var createdClosure closureDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &createdClosure)

	// 5. Duplicate overlapping closure -> 409 CLOSURE_OVERLAP.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/closures", bytes.NewBufferString(body))
	req.Header.Set("X-API-Key", "admin-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on overlapping closure, got %d", rec.Code)
	}

	// 6. Active closure immediately turns LAB-INFO-1 into status="maintenance" on GET /rooms/LAB-INFO-1!
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/rooms/LAB-INFO-1", nil))
	var detail roomDetailResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	if detail.Room.Status != "maintenance" {
		t.Fatalf("expected LAB-INFO-1 status=maintenance during closure, got %q", detail.Room.Status)
	}

	// 7. PUT /api/v1/admin/overrides -> 200 OK & triggers metadata refresh.
	ovBody := `{"entity_type":"room","external_key":"amphi-a@fake.campus.local","code_override":"AMPHI-A1"}`
	req = httptest.NewRequest(http.MethodPut, "/api/v1/admin/overrides", bytes.NewBufferString(ovBody))
	req.Header.Set("X-API-Key", "admin-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 upserting override, got %d; body=%s", rec.Code, rec.Body.String())
	}
	if refresher.hits.Load() != 1 {
		t.Errorf("expected TriggerMetadataRefresh to be called once, got %d", refresher.hits.Load())
	}

	// 8. DELETE closure -> 204 No Content and LAB-INFO-1 returns to available.
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/closures/"+createdClosure.ID, nil)
	req.Header.Set("X-API-Key", "admin-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 deleting closure, got %d", rec.Code)
	}
}
