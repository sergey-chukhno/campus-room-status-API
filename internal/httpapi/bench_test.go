package httpapi

import (
	"context"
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

func TestSecurityHeadersMiddleware(t *testing.T) {
	h, _, _, _ := setupTestAPI(t, 100, 100)

	for _, path := range []string{"/api/v1/health", "/docs"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s X-Content-Type-Options = %q, want nosniff", path, got)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s X-Frame-Options = %q, want DENY", path, got)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s Referrer-Policy = %q, want no-referrer", path, got)
		}
		if got := rec.Header().Get("Permissions-Policy"); got == "" {
			t.Errorf("%s missing Permissions-Policy header", path)
		}
	}
}

// BenchmarkListRooms_CachedHTTP measures end-to-end HTTP handler latency and memory
// allocations for GET /api/v1/rooms served from the in-memory snapshot cache
// (middleware + campus resolution + room evaluation + JSON encoding).
func BenchmarkListRooms_CachedHTTP(b *testing.B) {
	now := time.Date(2026, 12, 11, 10, 30, 0, 0, time.UTC)
	campus := domain.Campus{ID: "c-bench", Slug: "default", Name: "Default", Timezone: "Europe/Paris", IsDefault: true}

	reg := cache.NewRegistry()
	fake := googleworkspace.NewFakeClient()
	meta, err := fake.FetchMetadata(context.Background())
	if err != nil {
		b.Fatalf("FetchMetadata: %v", err)
	}
	evts := map[string][]domain.Event{
		"AMPHI-A": {
			{ID: "e1", Title: "Architecture Logicielle", Start: now.Add(-30 * time.Minute), End: now.Add(90 * time.Minute), Organizer: "M. Dupont"},
			{ID: "e2", Title: "Base de donnees", Start: now.Add(2 * time.Hour), End: now.Add(4 * time.Hour), Organizer: "Mme Martin"},
		},
		"LAB-INFO-1": {
			{ID: "e3", Title: "TP DevOps", Start: now.Add(15 * time.Minute), End: now.Add(2 * time.Hour), Organizer: "M. Bernard"},
		},
	}
	cc := reg.GetOrCreate(campus.ID)
	cc.SetMetadata(cache.NewMetadataSnapshot(meta.Buildings, meta.Rooms, now, time.Hour))
	cc.SetEvents(cache.NewEventsSnapshot(evts, now.Add(-time.Hour), now.Add(24*time.Hour), now, 2*time.Minute))

	roomSvc := room.NewService(reg, nil, func(string) (googleworkspace.WorkspaceClient, bool) {
		return fake, true
	}).WithClock(func() time.Time { return now })

	silentLogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := NewRouter(RouterOptions{
		Version:        "bench",
		Logger:         silentLogger,
		CampusResolver: staticCampusResolver{def: campus, campuses: map[string]domain.Campus{"default": campus}},
		RoomService:    roomSvc,
		RateLimitRPS:   1_000_000,
		RateLimitBurst: 1_000_000,
		NowFn:          func() time.Time { return now },
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/rooms", nil)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("status = %d, want 200", rec.Code)
		}
	}
}
