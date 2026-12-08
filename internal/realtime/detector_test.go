package realtime

import (
	"context"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

type stubClosureProvider struct {
	closures []domain.Closure
}

func (s stubClosureProvider) ListOverlapping(_ context.Context, _ string, _, _ time.Time) ([]domain.Closure, error) {
	return s.closures, nil
}

func TestDetector_ColdStartSilenceAndStatusTransitions(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	campus := domain.Campus{ID: "c-1", Slug: "paris", Timezone: "Europe/Paris"}
	meta := &cache.MetadataSnapshot{
		Rooms: []domain.Room{
			{Code: "AMPHI-A", Building: domain.BuildingRef{ID: "BAT-A"}},
			{Code: "LAB-1", Building: domain.BuildingRef{ID: "BAT-B"}},
		},
	}

	broker := NewBroker()
	ch, unsub := broker.Subscribe(Filter{CampusID: "c-1"})
	defer unsub()

	detector := NewDetector(broker, stubClosureProvider{}, nil).WithClock(func() time.Time { return now })
	hook := detector.OnEventsSynced()

	emptyEvents := &cache.EventsSnapshot{EventsByRoom: map[string][]domain.Event{}}
	busyEvents := &cache.EventsSnapshot{
		EventsByRoom: map[string][]domain.Event{
			"AMPHI-A": {
				{ID: "e1", Title: "Go Lecture", Start: now.Add(-15 * time.Minute), End: now.Add(45 * time.Minute)},
			},
		},
	}

	// 1. Cold start (prevEvents == nil) must emit zero events
	hook(context.Background(), campus, meta, nil, emptyEvents)
	select {
	case evt := <-ch:
		t.Fatalf("unexpected event on cold start: %+v", evt)
	case <-time.After(30 * time.Millisecond):
	}

	// 2. AMPHI-A transitions available -> occupied; LAB-1 stays available
	hook(context.Background(), campus, meta, emptyEvents, busyEvents)
	select {
	case evt := <-ch:
		if evt.Type != EventRoomStatusChanged || evt.RoomCode != "AMPHI-A" || evt.BuildingCode != "BAT-A" {
			t.Fatalf("unexpected event header: %+v", evt)
		}
		data, ok := evt.Data.(RoomStatusChangedData)
		if !ok {
			t.Fatalf("unexpected payload type %T", evt.Data)
		}
		if data.PreviousStatus != domain.StatusAvailable || data.CurrentStatus != domain.StatusOccupied {
			t.Errorf("transition = %s -> %s, want available -> occupied", data.PreviousStatus, data.CurrentStatus)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for room.status_changed event")
	}

	// Ensure no extra event emitted for unchanged LAB-1
	select {
	case evt := <-ch:
		t.Fatalf("unexpected extra event: %+v", evt)
	case <-time.After(30 * time.Millisecond):
	}

	// 3. Active closure overrides calendar events: room stays maintenance under both prev & new -> no false transition
	closedDetector := NewDetector(broker, stubClosureProvider{
		closures: []domain.Closure{
			{
				ID:         "cl-active",
				CampusID:   "c-1",
				ScopeType:  domain.ClosureScopeRoom,
				TargetCode: "AMPHI-A",
				StartsAt:   now.Add(-time.Hour),
				EndsAt:     now.Add(time.Hour),
			},
		},
	}, nil).WithClock(func() time.Time { return now })

	closedDetector.OnEventsSynced()(context.Background(), campus, meta, emptyEvents, busyEvents)
	select {
	case evt := <-ch:
		t.Fatalf("expected active closure to suppress calendar transition, got %+v", evt)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestDetector_OnClosureChanged(t *testing.T) {
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	broker := NewBroker()
	ch, unsub := broker.Subscribe(Filter{CampusID: "c-1"})
	defer unsub()

	detector := NewDetector(broker, nil, nil).WithClock(func() time.Time { return now })
	hook := detector.OnClosureChanged()

	c := &domain.Closure{
		ID:         "cl-1",
		CampusID:   "c-1",
		ScopeType:  domain.ClosureScopeRoom,
		TargetCode: "LAB-1",
		StartsAt:   now,
		EndsAt:     now.Add(2 * time.Hour),
		Reason:     "Projector repair",
	}
	hook(context.Background(), "c-1", "created", c)

	select {
	case evt := <-ch:
		if evt.Type != EventClosureCreated || evt.RoomCode != "LAB-1" {
			t.Fatalf("unexpected closure.created event: %+v", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for closure.created")
	}

	hook(context.Background(), "c-1", "deleted", &domain.Closure{ID: "cl-1", CampusID: "c-1"})
	select {
	case evt := <-ch:
		if evt.Type != EventClosureDeleted {
			t.Fatalf("unexpected closure.deleted event: %+v", evt)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for closure.deleted")
	}
}
