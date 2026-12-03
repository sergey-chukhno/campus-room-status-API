package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/googleworkspace"
	"github.com/sergey-chukhno/campus-room-status-API/internal/room"
)

type staticCampusResolver struct {
	campuses map[string]domain.Campus
	def      domain.Campus
}

func (s staticCampusResolver) GetBySlug(_ context.Context, slug string) (domain.Campus, error) {
	if c, ok := s.campuses[slug]; ok {
		return c, nil
	}
	return domain.Campus{}, domain.ErrCampusNotFound
}

func (s staticCampusResolver) GetDefault(_ context.Context) (domain.Campus, error) {
	return s.def, nil
}

func setupTestAPI(t *testing.T, rps float64, burst int) (http.Handler, *cache.Registry, domain.Campus, domain.Campus) {
	t.Helper()
	now := time.Date(2025, 1, 23, 14, 30, 0, 0, time.UTC)

	defCampus := domain.Campus{ID: "c-marseille", Slug: "marseille", Name: "Marseille", Timezone: "UTC", IsDefault: true}
	parisCampus := domain.Campus{ID: "c-paris", Slug: "paris", Name: "Paris", Timezone: "UTC", IsDefault: false}

	reg := cache.NewRegistry()
	fake := googleworkspace.NewFakeClient()
	meta, err := fake.FetchMetadata(context.Background())
	if err != nil {
		t.Fatalf("fake metadata: %v", err)
	}

	ccMarseille := reg.GetOrCreate(defCampus.ID)
	ccMarseille.SetMetadata(cache.NewMetadataSnapshot(meta.Buildings, meta.Rooms, now, time.Hour))
	ccMarseille.SetEvents(cache.NewEventsSnapshot(
		map[string][]domain.Event{
			"AMPHI-A": {
				{ID: "e1", Title: "Cours Architecture Logicielle", Start: now.Add(-30 * time.Minute), End: now.Add(90 * time.Minute), Organizer: "M. Dupont"},
				{ID: "e2", Title: "Cours Base de données", Start: now.Add(2 * time.Hour), End: now.Add(4 * time.Hour), Organizer: "Mme Martin"},
			},
			"LAB-INFO-1": {
				{ID: "e3", Title: "TP DevOps", Start: now.Add(90 * time.Minute), End: now.Add(210 * time.Minute), Organizer: "M. Bernard"},
			},
			"SALLE-B101": {},
		},
		now.Truncate(24*time.Hour),
		now.Truncate(24*time.Hour).AddDate(0, 0, 7),
		now,
		2*time.Minute,
	))

	// Paris campus intentionally left unseeded (cold-start empty) to test 503 & isolation.
	reg.GetOrCreate(parisCampus.ID)

	roomSvc := room.NewService(reg, nil, nil).WithClock(func() time.Time { return now })
	resolver := staticCampusResolver{
		campuses: map[string]domain.Campus{
			"marseille": defCampus,
			"paris":     parisCampus,
		},
		def: defCampus,
	}

	silentLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	handler := NewRouter(RouterOptions{
		Version:        "1.0.0",
		Logger:         silentLogger,
		CampusResolver: resolver,
		RoomService:    roomSvc,
		AdminAPIKeys:   []string{"secret-admin-key"},
		RateLimitRPS:   rps,
		RateLimitBurst: burst,
		NowFn:          func() time.Time { return now },
	})

	return handler, reg, defCampus, parisCampus
}

func TestMandatoryEndpoints_JVSIContract(t *testing.T) {
	handler, _, _, _ := setupTestAPI(t, 100, 100)

	// 1. GET /api/v1/buildings
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/buildings", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /buildings status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var bResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &bResp); err != nil {
		t.Fatalf("decode buildings: %v", err)
	}
	if bResp["timestamp"] != "2025-01-23T14:30:00Z" {
		t.Errorf("timestamp = %v", bResp["timestamp"])
	}
	if bldgs, ok := bResp["buildings"].([]any); !ok || len(bldgs) != 2 {
		t.Fatalf("expected 2 buildings, got %#v", bResp["buildings"])
	}

	// 2. GET /api/v1/rooms?building=BAT-A&status=available
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/rooms?building=BAT-A&status=available", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /rooms status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var rResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &rResp); err != nil {
		t.Fatalf("decode rooms: %v", err)
	}
	if rResp["count"] != float64(1) {
		t.Errorf("count = %v, want 1", rResp["count"])
	}
	filters := rResp["filters"].(map[string]any)
	if filters["building"] != "BAT-A" || filters["status"] != "available" {
		t.Errorf("filters = %#v, want building=BAT-A, status=available", filters)
	}
	roomsArr := rResp["rooms"].([]any)
	firstRoom := roomsArr[0].(map[string]any)
	if firstRoom["code"] != "LAB-INFO-1" || firstRoom["status"] != "available" {
		t.Errorf("unexpected room: %#v", firstRoom)
	}
	// Verify current_event key is explicitly present as null (JVSI contract).
	if val, exists := firstRoom["current_event"]; !exists || val != nil {
		t.Errorf("expected current_event=null, exists=%v val=%v", exists, val)
	}

	// 3. GET /api/v1/rooms/AMPHI-A
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/rooms/AMPHI-A", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /rooms/AMPHI-A status = %d, want 200", rec.Code)
	}
	var dResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &dResp); err != nil {
		t.Fatalf("decode room detail: %v", err)
	}
	roomObj := dResp["room"].(map[string]any)
	if roomObj["code"] != "AMPHI-A" || roomObj["status"] != "occupied" {
		t.Errorf("unexpected room detail: %#v", roomObj)
	}
	if sched, ok := roomObj["schedule_today"].([]any); !ok || len(sched) != 2 {
		t.Errorf("expected 2 events in schedule_today, got %#v", roomObj["schedule_today"])
	}

	// 4. GET /api/v1/rooms/AMPHI-A/schedule?start=2025-01-23&end=2025-01-24
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/rooms/AMPHI-A/schedule?start=2025-01-23&end=2025-01-24", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /schedule status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var sResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &sResp); err != nil {
		t.Fatalf("decode schedule: %v", err)
	}
	if sResp["room_code"] != "AMPHI-A" {
		t.Errorf("room_code = %v, want AMPHI-A", sResp["room_code"])
	}
	if evs, ok := sResp["events"].([]any); !ok || len(evs) != 2 {
		t.Errorf("expected 2 schedule events, got %#v", sResp["events"])
	}

	// 5. GET /api/v1/health
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health status = %d, want 200", rec.Code)
	}
	var hResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &hResp); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if hResp["status"] != "healthy" || hResp["version"] != "1.0.0" ||
		hResp["google_admin_api_connected"] != true || hResp["google_calendar_api_connected"] != true {
		t.Errorf("unexpected health payload: %#v", hResp)
	}
}

func TestStaleCacheAndColdStart503(t *testing.T) {
	handler, reg, defCampus, _ := setupTestAPI(t, 100, 100)

	// Simulate Google outage on default campus -> /rooms STILL returns 200 OK from stale cache,
	// while /health returns 200 with status="degraded" and google_calendar_api_connected=false.
	cc, _ := reg.Get(defCampus.ID)
	cc.MarkCalendarFailure(errors.New("google 503"))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/rooms", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected stale cache 200 during outage, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for degraded health, got %d", rec.Code)
	}
	var hResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &hResp)
	if hResp["status"] != "degraded" || hResp["google_calendar_api_connected"] != false {
		t.Errorf("expected degraded health with calendar=false, got %#v", hResp)
	}

	// Cold-start empty campus (?campus=paris) -> /rooms returns 503 and /health returns 503 unhealthy.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/rooms?campus=paris", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on cold-start empty campus, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health?campus=paris", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on cold-start unhealthy /health, got %d", rec.Code)
	}
}

func TestErrorsRateLimitAndMiddleware(t *testing.T) {
	handler, _, _, _ := setupTestAPI(t, 1, 2)

	// 404 ROOM_NOT_FOUND
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/rooms/DOES-NOT-EXIST", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	var env errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	if env.Error.Code != "ROOM_NOT_FOUND" || env.Error.Timestamp == "" {
		t.Errorf("unexpected error envelope: %#v", env)
	}

	// 400 INVALID_PARAMETERS
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/rooms?capacity_min=abc", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}

	// 3rd immediate request from same IP exceeds burst=2 -> 429 RATE_LIMIT_EXCEEDED.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/buildings", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 3rd burst request, got %d", rec.Code)
	}

	// Verify Panic recovery returns clean 500 JSON envelope.
	silentLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	panicking := RecoverMiddleware(silentLogger, time.Now)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("unexpected boom")
	}))
	rec = httptest.NewRecorder()
	panicking.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/boom", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 from RecoverMiddleware, got %d", rec.Code)
	}

	// Verify AdminAuthMiddleware rejects bad key and accepts valid key.
	adminProtected := AdminAuthMiddleware([]string{"valid-key"}, time.Now)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	rec = httptest.NewRecorder()
	adminProtected.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without key, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	authReq := httptest.NewRequest(http.MethodPost, "/admin", nil)
	authReq.Header.Set("X-API-Key", "valid-key")
	adminProtected.ServeHTTP(rec, authReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid X-API-Key, got %d", rec.Code)
	}
}
