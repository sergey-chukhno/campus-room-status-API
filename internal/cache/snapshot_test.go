package cache

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

func TestCampusCache_ConcurrentReadsAndAtomicSwaps(t *testing.T) {
	cc := NewCampusCache()
	now := time.Now().UTC()

	// Seed initial consistent generation (gen 0): building count == room count == 2.
	cc.SetMetadata(makeGenerationMetadata(0, now))
	cc.SetEvents(makeGenerationEvents(0, now))

	const readers = 16
	const writers = 4
	const iterations = 200

	var wg sync.WaitGroup

	// Concurrent writers publishing whole immutable snapshots.
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := 1; i <= iterations; i++ {
				gen := workerID*1000 + i
				cc.SetMetadata(makeGenerationMetadata(gen, now.Add(time.Duration(i)*time.Second)))
				cc.SetEvents(makeGenerationEvents(gen, now.Add(time.Duration(i)*time.Second)))
			}
		}(w)
	}

	// Concurrent readers asserting every observed snapshot is internally consistent
	// (never partially updated).
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations*2; i++ {
				meta := cc.Metadata()
				if meta == nil {
					t.Error("observed nil metadata snapshot after seed")
					return
				}
				if len(meta.Rooms) != 2 || len(meta.RoomsByCode) != 2 {
					t.Errorf("observed inconsistent metadata snapshot: rooms=%d map=%d", len(meta.Rooms), len(meta.RoomsByCode))
					return
				}
				// Both rooms in a single snapshot must belong to the same generation building name.
				if meta.Rooms[0].Building.Name != meta.Rooms[1].Building.Name {
					t.Errorf("observed torn metadata snapshot: %q != %q", meta.Rooms[0].Building.Name, meta.Rooms[1].Building.Name)
					return
				}

				ev := cc.Events()
				if ev == nil || len(ev.EventsByRoom["AMPHI-A"]) != 1 {
					t.Error("observed inconsistent events snapshot")
					return
				}
			}
		}()
	}

	wg.Wait()
}

func TestCampusCache_TTLAndWindowCoverage(t *testing.T) {
	base := time.Date(2025, 1, 23, 14, 0, 0, 0, time.UTC)

	meta := NewMetadataSnapshot(nil, nil, base, 60*time.Minute)
	if meta.IsExpired(base.Add(59*time.Minute + 59*time.Second)) {
		t.Error("metadata should not be expired before 60m")
	}
	if !meta.IsExpired(base.Add(60 * time.Minute)) {
		t.Error("metadata should be expired at exactly 60m")
	}

	ev := NewEventsSnapshot(nil, base, base.Add(7*24*time.Hour), base, 2*time.Minute)
	if ev.IsExpired(base.Add(119 * time.Second)) {
		t.Error("events should not be expired before 2m")
	}
	if !ev.IsExpired(base.Add(2 * time.Minute)) {
		t.Error("events should be expired at exactly 2m")
	}
	if !ev.CoversWindow(base.Add(time.Hour), base.Add(48*time.Hour)) {
		t.Error("expected window to be covered")
	}
	if ev.CoversWindow(base.Add(-time.Hour), base.Add(time.Hour)) {
		t.Error("expected out-of-range start not to be covered")
	}
}

func TestCampusCache_HealthTransitionsAndStalePreservation(t *testing.T) {
	cc := NewCampusCache()
	now := time.Date(2025, 1, 23, 14, 0, 0, 0, time.UTC)

	// 1. Cold start (empty cache) -> unhealthy.
	h := cc.Health("1.0.0", 5)
	if h.Status != "unhealthy" || h.GoogleAdminAPIConnected || h.GoogleCalendarAPIConnected || h.LastSync != nil {
		t.Fatalf("cold start health = %#v, want unhealthy with nil LastSync", h)
	}

	// 2. Successful initial load -> healthy.
	cc.SetMetadata(makeGenerationMetadata(1, now))
	cc.SetEvents(makeGenerationEvents(1, now.Add(time.Minute)))
	h = cc.Health("1.0.0", 3)
	if h.Status != "healthy" || !h.GoogleAdminAPIConnected || !h.GoogleCalendarAPIConnected {
		t.Fatalf("after load health = %#v, want healthy", h)
	}
	if h.LastSync == nil || !h.LastSync.Equal(now.Add(time.Minute)) {
		t.Errorf("LastSync = %v, want %v", h.LastSync, now.Add(time.Minute))
	}

	// 3. Calendar failure -> degraded, but last-known-good EventsSnapshot is preserved!
	cc.MarkCalendarFailure(errors.New("quota exceeded"))
	h = cc.Health("1.0.0", 4)
	if h.Status != "degraded" || !h.GoogleAdminAPIConnected || h.GoogleCalendarAPIConnected {
		t.Fatalf("after calendar failure health = %#v, want degraded (admin=true, cal=false)", h)
	}
	if cc.Events() == nil || len(cc.Events().EventsByRoom["AMPHI-A"]) != 1 {
		t.Fatal("stale EventsSnapshot must be preserved during calendar outage")
	}

	// 4. Recovery -> healthy again.
	cc.SetEvents(makeGenerationEvents(2, now.Add(3*time.Minute)))
	h = cc.Health("1.0.0", 2)
	if h.Status != "healthy" || !h.GoogleCalendarAPIConnected {
		t.Fatalf("after recovery health = %#v, want healthy", h)
	}
}

func TestRegistry_MultiCampusIsolation(t *testing.T) {
	reg := NewRegistry()
	now := time.Now().UTC()

	marseille := reg.GetOrCreate("campus-marseille")
	paris := reg.GetOrCreate("campus-paris")

	marseille.SetMetadata(makeGenerationMetadata(1, now))
	marseille.SetEvents(makeGenerationEvents(1, now))
	paris.MarkAdminFailure(errors.New("paris workspace down"))

	if gotM, ok := reg.Get("campus-marseille"); !ok || gotM.Health("1.0.0", 1).Status != "healthy" {
		t.Errorf("expected marseille healthy, got %v", ok)
	}
	if gotP, ok := reg.Get("campus-paris"); !ok || gotP.Health("1.0.0", 1).Status != "unhealthy" {
		t.Errorf("expected paris unhealthy, got %v", ok)
	}
	if _, ok := reg.Get("campus-unknown"); ok {
		t.Error("expected unknown campus to return false")
	}
}

func makeGenerationMetadata(gen int, at time.Time) *MetadataSnapshot {
	bName := fmt.Sprintf("Building-Gen-%d", gen)
	return NewMetadataSnapshot(
		[]domain.Building{{ID: "BAT-A", Name: bName, Floors: []string{"1", "2"}}},
		[]domain.Room{
			{Code: "AMPHI-A", Name: "Amphi A", Building: domain.BuildingRef{ID: "BAT-A", Name: bName}, Capacity: 150},
			{Code: "LAB-1", Name: "Lab 1", Building: domain.BuildingRef{ID: "BAT-A", Name: bName}, Capacity: 30},
		},
		at,
		60*time.Minute,
	)
}

func makeGenerationEvents(gen int, at time.Time) *EventsSnapshot {
	return NewEventsSnapshot(
		map[string][]domain.Event{
			"AMPHI-A": {{ID: fmt.Sprintf("ev-%d", gen), Title: "Class", Start: at, End: at.Add(time.Hour)}},
		},
		at,
		at.Add(24*time.Hour),
		at,
		2*time.Minute,
	)
}
