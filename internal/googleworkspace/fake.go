package googleworkspace

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

var (
	ErrSimulatedAdminOutage    = errors.New("simulated google admin sdk outage")
	ErrSimulatedCalendarOutage = errors.New("simulated google calendar api outage")
)

// FakeClient is a thread-safe in-memory WorkspaceClient for local development,
// unit/integration tests, and outage simulation.
type FakeClient struct {
	mu           sync.RWMutex
	buildings    []domain.Building
	rooms        []domain.Room
	eventsByRoom map[string][]domain.Event
	adminDown    bool
	calendarDown bool
	delay        time.Duration
}

// NewFakeClient returns a FakeClient pre-populated with realistic campus fixtures.
func NewFakeClient() *FakeClient {
	now := time.Now().UTC().Truncate(time.Hour)
	return &FakeClient{
		buildings: []domain.Building{
			{
				ID:      "BAT-A",
				Name:    "Bâtiment A - Informatique",
				Address: "10 rue de l'Innovation",
				Floors:  []string{"RDC", "1", "2"},
			},
			{
				ID:      "BAT-B",
				Name:    "Bâtiment B - Général",
				Address: "12 rue de l'Innovation",
				Floors:  []string{"RDC", "1"},
			},
		},
		rooms: []domain.Room{
			{
				Code:          "AMPHI-A",
				Name:          "Amphithéâtre A",
				ResourceID:    "AMPHI-A",
				ResourceEmail: "amphi-a@fake.campus.local",
				Building:      domain.BuildingRef{ID: "BAT-A", Name: "Bâtiment A - Informatique"},
				Floor:         "1",
				Capacity:      150,
				Type:          "Cours magistral",
			},
			{
				Code:          "LAB-INFO-1",
				Name:          "Laboratoire Informatique 1",
				ResourceID:    "LAB-INFO-1",
				ResourceEmail: "lab-info-1@fake.campus.local",
				Building:      domain.BuildingRef{ID: "BAT-A", Name: "Bâtiment A - Informatique"},
				Floor:         "2",
				Capacity:      30,
				Type:          "TP",
			},
			{
				Code:          "SALLE-B101",
				Name:          "Salle B101",
				ResourceID:    "SALLE-B101",
				ResourceEmail: "salle-b101@fake.campus.local",
				Building:      domain.BuildingRef{ID: "BAT-B", Name: "Bâtiment B - Général"},
				Floor:         "1",
				Capacity:      25,
				Type:          "TD",
			},
		},
		eventsByRoom: map[string][]domain.Event{
			"AMPHI-A": {
				{
					ID:        "fake-ev-1",
					Title:     "Cours Architecture Logicielle",
					Start:     now,
					End:       now.Add(2 * time.Hour),
					Organizer: "M. Dupont",
				},
				{
					ID:        "fake-ev-2",
					Title:     "Cours Base de données",
					Start:     now.Add(3 * time.Hour),
					End:       now.Add(5 * time.Hour),
					Organizer: "Mme Martin",
				},
			},
			"LAB-INFO-1": {
				{
					ID:        "fake-ev-3",
					Title:     "TP DevOps",
					Start:     now.Add(2 * time.Hour),
					End:       now.Add(4 * time.Hour),
					Organizer: "M. Bernard",
				},
			},
			"SALLE-B101": {},
		},
	}
}

// SetOutage toggles simulated Google Admin SDK and/or Calendar API failures.
func (f *FakeClient) SetOutage(adminDown, calendarDown bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.adminDown = adminDown
	f.calendarDown = calendarDown
}

// SetDelay configures an optional artificial latency for concurrency tests.
func (f *FakeClient) SetDelay(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delay = d
}

// SetEvents replaces the event list for a given room code.
func (f *FakeClient) SetEvents(roomCode string, events []domain.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.eventsByRoom[roomCode] = slices.Clone(events)
}

func (f *FakeClient) FetchMetadata(ctx context.Context) (MetadataResult, error) {
	if err := f.waitDelay(ctx); err != nil {
		return MetadataResult{}, err
	}

	f.mu.RLock()
	defer f.mu.RUnlock()

	if f.adminDown {
		return MetadataResult{}, ErrSimulatedAdminOutage
	}

	buildings := make([]domain.Building, len(f.buildings))
	for i, b := range f.buildings {
		b.Floors = slices.Clone(b.Floors)
		buildings[i] = b
	}

	return MetadataResult{
		Buildings: buildings,
		Rooms:     slices.Clone(f.rooms),
	}, nil
}

func (f *FakeClient) FetchEventsForRooms(ctx context.Context, rooms []domain.Room, from, to time.Time) (map[string][]domain.Event, error) {
	if err := f.waitDelay(ctx); err != nil {
		return nil, err
	}

	f.mu.RLock()
	defer f.mu.RUnlock()

	if f.calendarDown {
		return nil, ErrSimulatedCalendarOutage
	}

	result := make(map[string][]domain.Event, len(rooms))
	for _, r := range rooms {
		result[r.Code] = filterWindow(f.eventsByRoom[r.Code], from, to)
	}
	return result, nil
}

func (f *FakeClient) FetchRoomEvents(ctx context.Context, room domain.Room, from, to time.Time) ([]domain.Event, error) {
	if err := f.waitDelay(ctx); err != nil {
		return nil, err
	}

	f.mu.RLock()
	defer f.mu.RUnlock()

	if f.calendarDown {
		return nil, ErrSimulatedCalendarOutage
	}

	return filterWindow(f.eventsByRoom[room.Code], from, to), nil
}

func (f *FakeClient) waitDelay(ctx context.Context) error {
	f.mu.RLock()
	d := f.delay
	f.mu.RUnlock()
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func filterWindow(events []domain.Event, from, to time.Time) []domain.Event {
	out := make([]domain.Event, 0, len(events))
	for _, ev := range events {
		if ev.Start.Before(to) && ev.End.After(from) {
			out = append(out, ev)
		}
	}
	return out
}
