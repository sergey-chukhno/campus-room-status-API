package room

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/googleworkspace"
)

func intPtr(v int) *int { return &v }

func seededService(t *testing.T, now time.Time) (*Service, domain.Campus, *googleworkspace.FakeClient) {
	t.Helper()
	campus := domain.Campus{ID: "c1", Slug: "default", Name: "Campus", Timezone: "UTC", IsDefault: true}
	reg := cache.NewRegistry()
	cc := reg.GetOrCreate(campus.ID)
	fake := googleworkspace.NewFakeClient()

	meta, err := fake.FetchMetadata(context.Background())
	if err != nil {
		t.Fatalf("fake metadata: %v", err)
	}
	cc.SetMetadata(cache.NewMetadataSnapshot(meta.Buildings, meta.Rooms, now, time.Hour))

	eventsByRoom := map[string][]domain.Event{
		"AMPHI-A": {
			{ID: "e1", Title: "Architecture", Start: now.Add(-30 * time.Minute), End: now.Add(90 * time.Minute), Organizer: "M. Dupont"},
			{ID: "e2", Title: "Databases", Start: now.Add(2 * time.Hour), End: now.Add(4 * time.Hour), Organizer: "Mme Martin"},
		},
		"LAB-INFO-1": {
			{ID: "e3", Title: "TP DevOps", Start: now.Add(15 * time.Minute), End: now.Add(2 * time.Hour), Organizer: "M. Bernard"},
		},
		"SALLE-B101": {},
	}
	cc.SetEvents(cache.NewEventsSnapshot(eventsByRoom, now.Truncate(24*time.Hour), now.Truncate(24*time.Hour).AddDate(0, 0, 7), now, 2*time.Minute))

	svc := NewService(reg, nil, func(campusID string) (googleworkspace.WorkspaceClient, bool) {
		if campusID == campus.ID {
			return fake, true
		}
		return nil, false
	}).WithClock(func() time.Time { return now })

	return svc, campus, fake
}

func TestService_ListRooms_FiltersAndSorting(t *testing.T) {
	now := time.Date(2025, 1, 23, 14, 30, 0, 0, time.UTC)
	svc, campus, _ := seededService(t, now)

	// Filter by building + status=occupied -> only AMPHI-A.
	got, err := svc.ListRooms(context.Background(), campus, ListFilter{Building: "BAT-A", Status: "occupied"})
	if err != nil {
		t.Fatalf("ListRooms: %v", err)
	}
	if len(got) != 1 || got[0].Room.Code != "AMPHI-A" {
		t.Fatalf("got %#v, want [AMPHI-A]", got)
	}

	// Filter by status=upcoming -> LAB-INFO-1 (starts in 15m).
	upcoming, err := svc.ListRooms(context.Background(), campus, ListFilter{Status: "upcoming"})
	if err != nil {
		t.Fatalf("ListRooms upcoming: %v", err)
	}
	if len(upcoming) != 1 || upcoming[0].Room.Code != "LAB-INFO-1" {
		t.Fatalf("got %#v, want [LAB-INFO-1]", upcoming)
	}

	// Sort by capacity desc with capacity_min=25 -> AMPHI-A (150), LAB-INFO-1 (30), SALLE-B101 (25).
	sorted, err := svc.ListRooms(context.Background(), campus, ListFilter{
		CapacityMin: intPtr(25),
		Sort:        "capacity",
		Order:       "desc",
	})
	if err != nil {
		t.Fatalf("ListRooms sorted: %v", err)
	}
	if len(sorted) != 3 || sorted[0].Room.Code != "AMPHI-A" || sorted[2].Room.Code != "SALLE-B101" {
		t.Fatalf("unexpected sort order: %#v", sorted)
	}

	// Invalid filter: capacity_min > capacity_max.
	if _, err := svc.ListRooms(context.Background(), campus, ListFilter{
		CapacityMin: intPtr(50),
		CapacityMax: intPtr(20),
	}); !errors.Is(err, ErrInvalidFilter) {
		t.Errorf("expected ErrInvalidFilter, got %v", err)
	}
}

func TestService_GetRoomSchedule_CachedAndValidation(t *testing.T) {
	now := time.Date(2025, 1, 23, 14, 30, 0, 0, time.UTC)
	svc, campus, _ := seededService(t, now)

	// Within cached 7-day window -> served from RAM.
	rm, events, err := svc.GetRoomSchedule(context.Background(), campus, "AMPHI-A", "2025-01-23", "2025-01-24")
	if err != nil {
		t.Fatalf("GetRoomSchedule: %v", err)
	}
	if rm.Code != "AMPHI-A" || len(events) != 2 {
		t.Fatalf("got room=%s events=%d, want AMPHI-A with 2 events", rm.Code, len(events))
	}

	// Exceeding 31 days -> ErrInvalidPeriod.
	if _, _, err := svc.GetRoomSchedule(context.Background(), campus, "AMPHI-A", "2025-01-01", "2025-03-15"); !errors.Is(err, domain.ErrInvalidPeriod) {
		t.Errorf("expected ErrInvalidPeriod for >31d range, got %v", err)
	}

	// Unknown room -> ErrRoomNotFound.
	if _, _, err := svc.GetRoomSchedule(context.Background(), campus, "NOPE", "2025-01-23", "2025-01-24"); !errors.Is(err, domain.ErrRoomNotFound) {
		t.Errorf("expected ErrRoomNotFound, got %v", err)
	}
}
