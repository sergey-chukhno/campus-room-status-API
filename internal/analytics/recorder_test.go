package analytics

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

type memObsStore struct {
	mu      sync.Mutex
	byKey   map[string]domain.OccupancyObservation
	pruned  int
	lastCut time.Time
}

func newMemObsStore() *memObsStore {
	return &memObsStore{byKey: make(map[string]domain.OccupancyObservation)}
}

func (m *memObsStore) UpsertObservations(_ context.Context, obs []domain.OccupancyObservation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range obs {
		key := o.CampusID + "|" + o.RoomCode + "|" + o.ObservedAt.UTC().Format(time.RFC3339)
		m.byKey[key] = o
	}
	return nil
}

func (m *memObsStore) PruneOlderThan(_ context.Context, _ string, cutoff time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruned++
	m.lastCut = cutoff
	return 0, nil
}

type staticClosures struct {
	items []domain.Closure
}

func (s staticClosures) ListOverlapping(_ context.Context, _ string, _, _ time.Time) ([]domain.Closure, error) {
	return s.items, nil
}

func TestRecorder_15MinBucketingTimezoneAndClosures(t *testing.T) {
	store := newMemObsStore()
	// 2026-12-07 23:22 UTC is 2026-12-08 00:22 in Europe/Paris (Tuesday, slot_hour=0).
	// Truncated to 15-min bucket -> 23:15 UTC == 00:15 Europe/Paris (Tuesday, day_of_week=2, slot_hour=0).
	now := time.Date(2026, 12, 7, 23, 22, 41, 0, time.UTC)

	campus := domain.Campus{ID: "c1", Slug: "marseille", Timezone: "Europe/Paris"}
	rooms := []domain.Room{
		{Code: "AMPHI-A", Building: domain.BuildingRef{ID: "BAT-A"}, Capacity: 150},
		{Code: "LAB-1", Building: domain.BuildingRef{ID: "BAT-A"}, Capacity: 30},
	}
	meta := cache.NewMetadataSnapshot(nil, rooms, now, time.Hour)
	events := cache.NewEventsSnapshot(
		map[string][]domain.Event{
			"AMPHI-A": {{ID: "e1", Start: now.Add(-10 * time.Minute), End: now.Add(time.Hour)}},
			"LAB-1":   {},
		},
		now.Add(-time.Hour), now.Add(24*time.Hour), now, 2*time.Minute,
	)

	// Active closure on LAB-1 must be recorded as StatusMaintenance.
	closures := staticClosures{
		items: []domain.Closure{
			{ID: "cl-1", ScopeType: domain.ClosureScopeRoom, TargetCode: "LAB-1", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)},
		},
	}

	rec := NewRecorder(store, closures, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithClock(func() time.Time { return now })

	if err := rec.RecordSnapshot(context.Background(), campus, meta, events); err != nil {
		t.Fatalf("RecordSnapshot: %v", err)
	}

	// Second call 2 minutes later (23:24 UTC) truncates to the EXACT same 23:15 UTC bucket -> still 2 rows total!
	rec.WithClock(func() time.Time { return now.Add(2 * time.Minute) })
	if err := rec.RecordSnapshot(context.Background(), campus, meta, events); err != nil {
		t.Fatalf("second RecordSnapshot: %v", err)
	}

	if len(store.byKey) != 2 {
		t.Fatalf("stored %d rows, want 2 (15-min bucket must deduplicate 2-min syncs)", len(store.byKey))
	}

	wantBucket := time.Date(2026, 12, 7, 23, 15, 0, 0, time.UTC)
	amphi := store.byKey["c1|AMPHI-A|"+wantBucket.Format(time.RFC3339)]
	if amphi.Status != domain.StatusOccupied || amphi.DayOfWeek != int(time.Tuesday) || amphi.SlotHour != 0 {
		t.Errorf("unexpected AMPHI-A observation: %#v (want occupied, Tuesday=2, hour=0 in Europe/Paris)", amphi)
	}

	lab := store.byKey["c1|LAB-1|"+wantBucket.Format(time.RFC3339)]
	if lab.Status != domain.StatusMaintenance {
		t.Errorf("LAB-1 status = %q, want maintenance", lab.Status)
	}
}

func TestRecorder_SeedDemoHistoryAndRetentionLoop(t *testing.T) {
	store := newMemObsStore()
	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	campus := domain.Campus{ID: "c1", Slug: "default", Timezone: "Europe/Paris"}
	rooms := []domain.Room{
		{Code: "AMPHI-A", Building: domain.BuildingRef{ID: "BAT-A"}, Capacity: 150, Type: "Cours magistral"},
		{Code: "LAB-INFO-1", Building: domain.BuildingRef{ID: "BAT-A"}, Capacity: 30, Type: "TP"},
	}

	rec := NewRecorder(store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).
		WithClock(func() time.Time { return now })

	n1, err := rec.SeedDemoHistory(context.Background(), campus, rooms)
	if err != nil {
		t.Fatalf("first SeedDemoHistory: %v", err)
	}
	if n1 == 0 || len(store.byKey) != n1 {
		t.Fatalf("expected seeded rows > 0, got n1=%d stored=%d", n1, len(store.byKey))
	}

	// Re-seeding is 100% idempotent.
	if _, err := rec.SeedDemoHistory(context.Background(), campus, rooms); err != nil {
		t.Fatalf("second SeedDemoHistory: %v", err)
	}
	if len(store.byKey) != n1 {
		t.Errorf("re-seeding duplicated rows: got %d, want %d", len(store.byKey), n1)
	}

	// Retention loop runs immediately and exits cleanly on cancel.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		rec.RunRetentionLoop(ctx, []string{"c1"}, 90, 20*time.Millisecond)
		close(done)
	}()
	time.Sleep(35 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("RunRetentionLoop did not exit cleanly on cancel")
	}
	if store.pruned < 1 {
		t.Error("expected retention loop to prune at least once")
	}
}
