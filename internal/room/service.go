package room

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/googleworkspace"
)

const (
	MaxScheduleDays = 31
	dateLayout      = "2006-01-02"
)

// ErrInvalidFilter indicates an invalid query parameter value or combination.
var ErrInvalidFilter = errors.New("invalid filter parameter")

// ClosureProvider supplies administrative closures overlapping a time window.
type ClosureProvider interface {
	ListOverlapping(ctx context.Context, campusID string, from, to time.Time) ([]domain.Closure, error)
}

// ClientLookup resolves the WorkspaceClient for a campusID for out-of-window schedule fetches.
type ClientLookup func(campusID string) (googleworkspace.WorkspaceClient, bool)

// ListFilter represents the 7 mandatory optional query parameters on GET /api/v1/rooms.
type ListFilter struct {
	Building    string
	Type        string
	Status      string
	CapacityMin *int
	CapacityMax *int
	Sort        string // name | capacity | status
	Order       string // asc | desc
}

// Validate checks filter parameter constraints and returns ErrInvalidFilter on error.
func (f ListFilter) Validate() error {
	if f.Status != "" && !domain.RoomStatus(strings.ToLower(f.Status)).IsValid() {
		return fmt.Errorf("%w: status must be one of available, occupied, upcoming, maintenance", ErrInvalidFilter)
	}
	if f.CapacityMin != nil && *f.CapacityMin < 0 {
		return fmt.Errorf("%w: capacity_min must be >= 0", ErrInvalidFilter)
	}
	if f.CapacityMax != nil && *f.CapacityMax < 0 {
		return fmt.Errorf("%w: capacity_max must be >= 0", ErrInvalidFilter)
	}
	if f.CapacityMin != nil && f.CapacityMax != nil && *f.CapacityMin > *f.CapacityMax {
		return fmt.Errorf("%w: capacity_min cannot be greater than capacity_max", ErrInvalidFilter)
	}
	switch strings.ToLower(f.Sort) {
	case "", "name", "capacity", "status":
	default:
		return fmt.Errorf("%w: sort must be one of name, capacity, status", ErrInvalidFilter)
	}
	switch strings.ToLower(f.Order) {
	case "", "asc", "desc":
	default:
		return fmt.Errorf("%w: order must be asc or desc", ErrInvalidFilter)
	}
	return nil
}

// RoomWithStatus pairs room metadata with its evaluated live availability state.
type RoomWithStatus struct {
	Room       domain.Room
	Evaluation domain.RoomEvaluation
}

// Service implements read use cases for buildings, rooms, schedules, and health.
type Service struct {
	registry     *cache.Registry
	closures     ClosureProvider
	clientLookup ClientLookup
	nowFn        func() time.Time
}

// NewService constructs a room Service backed by the in-memory cache Registry.
func NewService(registry *cache.Registry, closures ClosureProvider, clientLookup ClientLookup) *Service {
	return &Service{
		registry:     registry,
		closures:     closures,
		clientLookup: clientLookup,
		nowFn:        func() time.Time { return time.Now().UTC() },
	}
}

// WithClock overrides the clock function for deterministic testing.
func (s *Service) WithClock(nowFn func() time.Time) *Service {
	if nowFn != nil {
		s.nowFn = nowFn
	}
	return s
}

// ListBuildings returns all cached buildings for campus without calling Google.
func (s *Service) ListBuildings(_ context.Context, campus domain.Campus) ([]domain.Building, error) {
	cc, ok := s.registry.Get(campus.ID)
	if !ok {
		return nil, domain.ErrCacheNotReady
	}
	meta := cc.Metadata()
	if meta == nil {
		return nil, domain.ErrCacheNotReady
	}
	return slices.Clone(meta.Buildings), nil
}

// ListRooms evaluates, filters, and sorts cached rooms for campus without calling Google.
func (s *Service) ListRooms(ctx context.Context, campus domain.Campus, filter ListFilter) ([]RoomWithStatus, error) {
	if err := filter.Validate(); err != nil {
		return nil, err
	}

	cc, ok := s.registry.Get(campus.ID)
	if !ok {
		return nil, domain.ErrCacheNotReady
	}
	meta := cc.Metadata()
	eventsSnap := cc.Events()
	if meta == nil || eventsSnap == nil {
		return nil, domain.ErrCacheNotReady
	}

	now := s.nowFn()
	loc := loadCampusLocation(campus.Timezone)

	var activeClosures []domain.Closure
	if s.closures != nil {
		var err error
		activeClosures, err = s.closures.ListOverlapping(ctx, campus.ID, now, now.Add(time.Second))
		if err != nil {
			return nil, fmt.Errorf("load active closures: %w", err)
		}
	}

	results := make([]RoomWithStatus, 0, len(meta.Rooms))
	for _, r := range meta.Rooms {
		eval := domain.EvaluateRoom(now, loc, r, eventsSnap.EventsByRoom[r.Code], activeClosures)
		if !matchesFilter(r, eval.Status, filter) {
			continue
		}
		results = append(results, RoomWithStatus{Room: r, Evaluation: eval})
	}

	sortRooms(results, filter.Sort, filter.Order)
	return results, nil
}

// GetRoom returns full live details and today's schedule for a single room code.
func (s *Service) GetRoom(ctx context.Context, campus domain.Campus, code string) (RoomWithStatus, error) {
	cc, ok := s.registry.Get(campus.ID)
	if !ok {
		return RoomWithStatus{}, domain.ErrCacheNotReady
	}
	meta := cc.Metadata()
	eventsSnap := cc.Events()
	if meta == nil || eventsSnap == nil {
		return RoomWithStatus{}, domain.ErrCacheNotReady
	}

	room, found := lookupRoom(meta, code)
	if !found {
		return RoomWithStatus{}, domain.ErrRoomNotFound
	}

	now := s.nowFn()
	loc := loadCampusLocation(campus.Timezone)

	var activeClosures []domain.Closure
	if s.closures != nil {
		var err error
		activeClosures, err = s.closures.ListOverlapping(ctx, campus.ID, now, now.Add(time.Second))
		if err != nil {
			return RoomWithStatus{}, fmt.Errorf("load active closures: %w", err)
		}
	}

	eval := domain.EvaluateRoom(now, loc, room, eventsSnap.EventsByRoom[room.Code], activeClosures)
	return RoomWithStatus{Room: room, Evaluation: eval}, nil
}

// GetRoomSchedule returns non-cancelled events for room code over the inclusive date range
// [startDate, endDate] (YYYY-MM-DD in campus timezone, max 31 days).
// Serves directly from RAM when covered by EventsSnapshot; otherwise fetches on demand.
func (s *Service) GetRoomSchedule(ctx context.Context, campus domain.Campus, code, startDate, endDate string) (domain.Room, []domain.Event, error) {
	loc := loadCampusLocation(campus.Timezone)

	startDay, err := time.ParseInLocation(dateLayout, strings.TrimSpace(startDate), loc)
	if err != nil {
		return domain.Room{}, nil, fmt.Errorf("%w: start must be YYYY-MM-DD", domain.ErrInvalidPeriod)
	}
	endDay, err := time.ParseInLocation(dateLayout, strings.TrimSpace(endDate), loc)
	if err != nil {
		return domain.Room{}, nil, fmt.Errorf("%w: end must be YYYY-MM-DD", domain.ErrInvalidPeriod)
	}
	if endDay.Before(startDay) {
		return domain.Room{}, nil, fmt.Errorf("%w: end must be on or after start", domain.ErrInvalidPeriod)
	}

	from := startDay.UTC()
	to := endDay.AddDate(0, 0, 1).UTC()
	if to.Sub(from) > MaxScheduleDays*24*time.Hour {
		return domain.Room{}, nil, fmt.Errorf("%w: period cannot exceed %d days", domain.ErrInvalidPeriod, MaxScheduleDays)
	}

	cc, ok := s.registry.Get(campus.ID)
	if !ok {
		return domain.Room{}, nil, domain.ErrCacheNotReady
	}
	meta := cc.Metadata()
	if meta == nil {
		return domain.Room{}, nil, domain.ErrCacheNotReady
	}

	room, found := lookupRoom(meta, code)
	if !found {
		return domain.Room{}, nil, domain.ErrRoomNotFound
	}

	var rawEvents []domain.Event
	eventsSnap := cc.Events()
	if eventsSnap != nil && eventsSnap.CoversWindow(from, to) {
		rawEvents = eventsSnap.EventsByRoom[room.Code]
	} else {
		if s.clientLookup == nil {
			return domain.Room{}, nil, domain.ErrCacheNotReady
		}
		client, ok := s.clientLookup(campus.ID)
		if !ok || client == nil {
			return domain.Room{}, nil, domain.ErrCacheNotReady
		}
		fetched, fetchErr := client.FetchRoomEvents(ctx, room, from, to)
		if fetchErr != nil {
			return domain.Room{}, nil, fmt.Errorf("%w: %v", domain.ErrCacheNotReady, fetchErr)
		}
		rawEvents = fetched
	}

	filtered := make([]domain.Event, 0, len(rawEvents))
	for _, ev := range rawEvents {
		if ev.Cancelled || !ev.End.After(ev.Start) {
			continue
		}
		if ev.Start.Before(to) && ev.End.After(from) {
			filtered = append(filtered, ev)
		}
	}
	slices.SortFunc(filtered, func(a, b domain.Event) int {
		if !a.Start.Equal(b.Start) {
			if a.Start.Before(b.Start) {
				return -1
			}
			return 1
		}
		if !a.End.Equal(b.End) {
			if a.End.Before(b.End) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	return room, filtered, nil
}

// Health returns the cached connectivity and sync status for campus without calling Google.
func (s *Service) Health(_ context.Context, campus domain.Campus, version string, responseTimeMS int64) domain.HealthStatus {
	cc, ok := s.registry.Get(campus.ID)
	if !ok {
		return domain.HealthStatus{
			Status:         "unhealthy",
			Version:        version,
			ResponseTimeMS: responseTimeMS,
		}
	}
	return cc.Health(version, responseTimeMS)
}

func lookupRoom(meta *cache.MetadataSnapshot, code string) (domain.Room, bool) {
	if r, ok := meta.RoomsByCode[code]; ok {
		return r, true
	}
	for _, r := range meta.Rooms {
		if strings.EqualFold(r.Code, code) {
			return r, true
		}
	}
	return domain.Room{}, false
}

func matchesFilter(r domain.Room, status domain.RoomStatus, f ListFilter) bool {
	if f.Building != "" && !strings.EqualFold(r.Building.ID, f.Building) {
		return false
	}
	if f.Type != "" && !strings.EqualFold(r.Type, f.Type) {
		return false
	}
	if f.Status != "" && !strings.EqualFold(string(status), f.Status) {
		return false
	}
	if f.CapacityMin != nil && r.Capacity < *f.CapacityMin {
		return false
	}
	if f.CapacityMax != nil && r.Capacity > *f.CapacityMax {
		return false
	}
	return true
}

func sortRooms(items []RoomWithStatus, sortBy, order string) {
	field := strings.ToLower(strings.TrimSpace(sortBy))
	if field == "" {
		field = "name"
	}
	desc := strings.EqualFold(strings.TrimSpace(order), "desc")

	slices.SortFunc(items, func(a, b RoomWithStatus) int {
		var cmp int
		switch field {
		case "capacity":
			cmp = compareInt(a.Room.Capacity, b.Room.Capacity)
		case "status":
			cmp = strings.Compare(string(a.Evaluation.Status), string(b.Evaluation.Status))
		default:
			cmp = strings.Compare(strings.ToLower(a.Room.Name), strings.ToLower(b.Room.Name))
		}
		if cmp == 0 {
			cmp = strings.Compare(a.Room.Code, b.Room.Code)
		}
		if desc {
			return -cmp
		}
		return cmp
	})
}

func compareInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func loadCampusLocation(tz string) *time.Location {
	if tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}
