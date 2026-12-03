package syncer

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/googleworkspace"
)

type staticOverrides struct {
	items []domain.MetadataOverride
}

func (s staticOverrides) ListByCampus(_ context.Context, _ string) ([]domain.MetadataOverride, error) {
	return s.items, nil
}

type countingClient struct {
	inner      *googleworkspace.FakeClient
	metaCalls  atomic.Int32
	eventCalls atomic.Int32
}

func (c *countingClient) FetchMetadata(ctx context.Context) (googleworkspace.MetadataResult, error) {
	c.metaCalls.Add(1)
	return c.inner.FetchMetadata(ctx)
}

func (c *countingClient) FetchEventsForRooms(ctx context.Context, rooms []domain.Room, from, to time.Time) (map[string][]domain.Event, error) {
	c.eventCalls.Add(1)
	return c.inner.FetchEventsForRooms(ctx, rooms, from, to)
}

func (c *countingClient) FetchRoomEvents(ctx context.Context, room domain.Room, from, to time.Time) ([]domain.Event, error) {
	return c.inner.FetchRoomEvents(ctx, room, from, to)
}

func strPtr(s string) *string { return &s }

func testCampus() domain.Campus {
	return domain.Campus{
		ID:        "campus-1",
		Slug:      "marseille",
		Name:      "Campus Marseille",
		Timezone:  "Europe/Paris",
		IsDefault: true,
	}
}

func TestSyncer_StartupSyncWithOverrides(t *testing.T) {
	fake := googleworkspace.NewFakeClient()
	cc := cache.NewCampusCache()

	var hookFired atomic.Bool
	s := NewCampusSyncer(Options{
		Campus: testCampus(),
		WorkspaceCfg: domain.WorkspaceConfig{
			MetadataTTL: 60 * time.Minute,
			EventsTTL:   2 * time.Minute,
		},
		Client: fake,
		Cache:  cc,
		Overrides: staticOverrides{
			items: []domain.MetadataOverride{
				{
					EntityType:   domain.OverrideEntityRoom,
					ExternalKey:  "amphi-a@fake.campus.local",
					CodeOverride: strPtr("AMPHI-OVERRIDE"),
				},
			},
		},
		OnEventsSynced: func(_ context.Context, _ domain.Campus, _ *cache.MetadataSnapshot, _, _ *cache.EventsSnapshot) {
			hookFired.Store(true)
		},
	})

	if err := s.SyncInitial(context.Background()); err != nil {
		t.Fatalf("SyncInitial: %v", err)
	}

	if !cc.IsReady() {
		t.Fatal("expected cache to be ready after SyncInitial")
	}
	if _, ok := cc.Metadata().RoomsByCode["AMPHI-OVERRIDE"]; !ok {
		t.Fatal("expected overridden room code AMPHI-OVERRIDE in MetadataSnapshot")
	}
	if h := cc.Health("1.0.0", 2); h.Status != "healthy" {
		t.Errorf("health status = %q, want healthy", h.Status)
	}
	if !hookFired.Load() {
		t.Error("expected OnEventsSynced callback to fire")
	}
}

func TestSyncer_OutagePreservesStaleCacheAndRecovers(t *testing.T) {
	fake := googleworkspace.NewFakeClient()
	cc := cache.NewCampusCache()

	s := NewCampusSyncer(Options{
		Campus: testCampus(),
		WorkspaceCfg: domain.WorkspaceConfig{
			MetadataTTL: 60 * time.Minute,
			EventsTTL:   2 * time.Minute,
		},
		Client: fake,
		Cache:  cc,
	})

	// 1. Initial sync succeeds -> healthy.
	if err := s.SyncInitial(context.Background()); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	initialMeta := cc.Metadata()
	initialEvents := cc.Events()

	// 2. Simulate full Google outage -> refresh fails, stale snapshots remain intact, health is degraded.
	fake.SetOutage(true, true)
	if err := s.RefreshMetadata(context.Background()); !errors.Is(err, googleworkspace.ErrSimulatedAdminOutage) {
		t.Fatalf("expected simulated admin outage, got %v", err)
	}
	if err := s.RefreshEvents(context.Background()); !errors.Is(err, googleworkspace.ErrSimulatedCalendarOutage) {
		t.Fatalf("expected simulated calendar outage, got %v", err)
	}
	if cc.Metadata() != initialMeta || cc.Events() != initialEvents {
		t.Fatal("last-known-good snapshots must not be replaced during Google outage")
	}
	h := cc.Health("1.0.0", 2)
	if h.Status != "degraded" || h.GoogleAdminAPIConnected || h.GoogleCalendarAPIConnected {
		t.Fatalf("outage health = %#v, want degraded with both flags false", h)
	}

	// 3. Google recovers -> health returns to healthy and snapshots advance.
	fake.SetOutage(false, false)
	if err := s.SyncInitial(context.Background()); err != nil {
		t.Fatalf("recovery sync: %v", err)
	}
	h = cc.Health("1.0.0", 2)
	if h.Status != "healthy" || !h.GoogleAdminAPIConnected || !h.GoogleCalendarAPIConnected {
		t.Fatalf("recovered health = %#v, want healthy", h)
	}
}

func TestSyncer_ColdStartOutageReportsUnhealthy(t *testing.T) {
	fake := googleworkspace.NewFakeClient()
	fake.SetOutage(true, true)
	cc := cache.NewCampusCache()

	s := NewCampusSyncer(Options{
		Campus: testCampus(),
		WorkspaceCfg: domain.WorkspaceConfig{
			MetadataTTL: 60 * time.Minute,
			EventsTTL:   2 * time.Minute,
		},
		Client: fake,
		Cache:  cc,
	})

	if err := s.SyncInitial(context.Background()); err == nil {
		t.Fatal("expected cold-start error when Google is down")
	}
	if cc.IsReady() {
		t.Fatal("cache must not report ready after failed cold start")
	}
	if h := cc.Health("1.0.0", 1); h.Status != "unhealthy" {
		t.Errorf("cold-start health = %q, want unhealthy", h.Status)
	}
}

func TestSyncer_SingleflightPreventsStampede(t *testing.T) {
	fake := googleworkspace.NewFakeClient()
	fake.SetDelay(40 * time.Millisecond)
	cc := cache.NewCampusCache()
	counted := &countingClient{inner: fake}

	s := NewCampusSyncer(Options{
		Campus: testCampus(),
		WorkspaceCfg: domain.WorkspaceConfig{
			MetadataTTL: 60 * time.Minute,
			EventsTTL:   2 * time.Minute,
		},
		Client: counted,
		Cache:  cc,
	})

	// Launch 10 concurrent metadata refreshes at the exact same moment.
	const callers = 10
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.RefreshMetadata(context.Background()); err != nil {
				t.Errorf("RefreshMetadata: %v", err)
			}
		}()
	}
	wg.Wait()

	if got := counted.metaCalls.Load(); got != 1 {
		t.Fatalf("singleflight failed: %d concurrent callers triggered %d upstream calls, want 1", callers, got)
	}

	// Launch 10 concurrent events refreshes at the exact same moment.
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.RefreshEvents(context.Background()); err != nil {
				t.Errorf("RefreshEvents: %v", err)
			}
		}()
	}
	wg.Wait()

	if got := counted.eventCalls.Load(); got != 1 {
		t.Fatalf("singleflight failed: %d concurrent callers triggered %d upstream event calls, want 1", callers, got)
	}
}

func TestSyncer_BackgroundRefreshAndGracefulShutdown(t *testing.T) {
	fake := googleworkspace.NewFakeClient()
	counted := &countingClient{inner: fake}
	cc := cache.NewCampusCache()

	s := NewCampusSyncer(Options{
		Campus: testCampus(),
		WorkspaceCfg: domain.WorkspaceConfig{
			MetadataTTL: 35 * time.Millisecond,
			EventsTTL:   20 * time.Millisecond,
		},
		Client: counted,
		Cache:  cc,
	})

	mgr := NewManager(s)
	if errs := mgr.SyncInitialAll(context.Background()); len(errs) != 0 {
		t.Fatalf("SyncInitialAll errors: %v", errs)
	}

	ctx, cancel := context.WithCancel(context.Background())
	mgr.StartAll(ctx)

	// Allow several background ticks to fire.
	time.Sleep(85 * time.Millisecond)

	// Trigger graceful shutdown and assert goroutines exit promptly.
	cancel()
	done := make(chan struct{})
	go func() {
		mgr.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("Manager.Wait() timed out during graceful shutdown")
	}

	if counted.eventCalls.Load() < 2 {
		t.Errorf("expected background events ticker to fire at least once after startup, got %d total calls", counted.eventCalls.Load())
	}
	if counted.metaCalls.Load() < 2 {
		t.Errorf("expected background metadata ticker to fire at least once after startup, got %d total calls", counted.metaCalls.Load())
	}
}
