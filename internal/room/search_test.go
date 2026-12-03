package room

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

type staticClosures struct {
	items []domain.Closure
}

func (s staticClosures) ListOverlapping(_ context.Context, _ string, from, to time.Time) ([]domain.Closure, error) {
	out := make([]domain.Closure, 0)
	for _, c := range s.items {
		if c.StartsAt.Before(to) && c.EndsAt.After(from) {
			out = append(out, c)
		}
	}
	return out, nil
}

func TestService_FindAvailable_RespectsFullIntervalAndClosures(t *testing.T) {
	now := time.Date(2025, 1, 23, 10, 0, 0, 0, time.UTC)
	campus := domain.Campus{ID: "c1", Slug: "default", Timezone: "UTC", IsDefault: true}

	reg := cache.NewRegistry()
	cc := reg.GetOrCreate(campus.ID)
	cc.SetMetadata(cache.NewMetadataSnapshot(
		[]domain.Building{{ID: "BAT-A", Name: "Bat A"}, {ID: "BAT-B", Name: "Bat B"}},
		[]domain.Room{
			{Code: "ROOM-A1", Name: "A1", Building: domain.BuildingRef{ID: "BAT-A", Name: "Bat A"}, Capacity: 30, Type: "TP"},
			{Code: "ROOM-A2", Name: "A2", Building: domain.BuildingRef{ID: "BAT-A", Name: "Bat A"}, Capacity: 40, Type: "TP"},
			{Code: "ROOM-B1", Name: "B1", Building: domain.BuildingRef{ID: "BAT-B", Name: "Bat B"}, Capacity: 35, Type: "TP"},
		},
		now, time.Hour,
	))
	// ROOM-A1 has an event starting 1h into a 2h requested slot (10:00..12:00) -> NOT available for full 2h.
	cc.SetEvents(cache.NewEventsSnapshot(
		map[string][]domain.Event{
			"ROOM-A1": {{ID: "e1", Start: now.Add(1 * time.Hour), End: now.Add(2 * time.Hour)}},
			"ROOM-A2": {},
			"ROOM-B1": {},
		},
		now.Truncate(24*time.Hour),
		now.Truncate(24*time.Hour).AddDate(0, 0, 7),
		now, 2*time.Minute,
	))

	// Building BAT-B is closed during 10:30..11:30 -> excludes ROOM-B1.
	closures := staticClosures{
		items: []domain.Closure{
			{ID: "cl-1", ScopeType: domain.ClosureScopeBuilding, TargetCode: "BAT-B", StartsAt: now.Add(30 * time.Minute), EndsAt: now.Add(90 * time.Minute)},
		},
	}

	svc := NewService(reg, closures, nil).WithClock(func() time.Time { return now })

	avail, _, _, err := svc.FindAvailable(context.Background(), campus, SearchRequest{
		Date:        "2025-01-23",
		Start:       "10:00",
		Duration:    "2h",
		CapacityMin: intPtr(25),
		Type:        "TP",
	})
	if err != nil {
		t.Fatalf("FindAvailable: %v", err)
	}
	if len(avail) != 1 || avail[0].Code != "ROOM-A2" {
		t.Fatalf("got %#v, want only [ROOM-A2]", avail)
	}

	// Invalid duration (>12h) must fail validation.
	if _, _, _, err := svc.FindAvailable(context.Background(), campus, SearchRequest{
		Duration: "24h",
	}); !errors.Is(err, ErrInvalidFilter) {
		t.Errorf("expected ErrInvalidFilter for 24h duration, got %v", err)
	}
}

func TestService_SuggestAlternatives_DeterministicRanking(t *testing.T) {
	now := time.Date(2025, 1, 23, 14, 0, 0, 0, time.UTC)
	campus := domain.Campus{ID: "c1", Slug: "default", Timezone: "UTC", IsDefault: true}

	reg := cache.NewRegistry()
	cc := reg.GetOrCreate(campus.ID)
	cc.SetMetadata(cache.NewMetadataSnapshot(
		[]domain.Building{{ID: "BAT-A", Name: "Bat A"}, {ID: "BAT-B", Name: "Bat B"}},
		[]domain.Room{
			{Code: "TARGET-TP", Name: "Target", Building: domain.BuildingRef{ID: "BAT-A", Name: "Bat A"}, Capacity: 30, Type: "TP"},
			{Code: "BEST-MATCH", Name: "Best", Building: domain.BuildingRef{ID: "BAT-A", Name: "Bat A"}, Capacity: 35, Type: "TP"},         // 100+50+30 = 180
			{Code: "SAME-BLDG-SMALL", Name: "Small", Building: domain.BuildingRef{ID: "BAT-A", Name: "Bat A"}, Capacity: 20, Type: "TP"}, // 100+30 = 130
			{Code: "OTHER-BLDG-TP", Name: "Other", Building: domain.BuildingRef{ID: "BAT-B", Name: "Bat B"}, Capacity: 30, Type: "TP"},   // 50+30 = 80
			{Code: "OCCUPIED-TP", Name: "Busy", Building: domain.BuildingRef{ID: "BAT-A", Name: "Bat A"}, Capacity: 30, Type: "TP"},      // excluded
		},
		now, time.Hour,
	))
	cc.SetEvents(cache.NewEventsSnapshot(
		map[string][]domain.Event{
			"TARGET-TP":   {{ID: "e1", Start: now.Add(-10 * time.Minute), End: now.Add(time.Hour)}},
			"OCCUPIED-TP": {{ID: "e2", Start: now.Add(-10 * time.Minute), End: now.Add(time.Hour)}},
		},
		now.Truncate(24*time.Hour),
		now.Truncate(24*time.Hour).AddDate(0, 0, 7),
		now, 2*time.Minute,
	))

	svc := NewService(reg, nil, nil).WithClock(func() time.Time { return now })

	_, suggestions, err := svc.SuggestAlternatives(context.Background(), campus, "TARGET-TP", 5)
	if err != nil {
		t.Fatalf("SuggestAlternatives: %v", err)
	}
	if len(suggestions) != 3 {
		t.Fatalf("got %d suggestions, want 3 (occupied room excluded)", len(suggestions))
	}
	if suggestions[0].Room.Code != "BEST-MATCH" || suggestions[1].Room.Code != "SAME-BLDG-SMALL" || suggestions[2].Room.Code != "OTHER-BLDG-TP" {
		t.Errorf("unexpected ranking order: %#v", suggestions)
	}
}
