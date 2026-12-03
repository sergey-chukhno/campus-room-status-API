package room

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

const (
	minSearchDuration     = 15 * time.Minute
	maxSearchDuration     = 12 * time.Hour
	defaultAlternatives   = 5
	maxAlternativesLimit  = 20
	scoreSameBuilding     = 100
	scoreSufficientCap    = 50
	scoreCompatibleType   = 30
)

// SearchRequest holds criteria for GET /api/v1/rooms/find-available.
type SearchRequest struct {
	Date        string // Optional YYYY-MM-DD (defaults to today in campus TZ)
	Start       string // Optional HH:MM in campus TZ or RFC3339 (defaults to now)
	Duration    string // Required Go duration (e.g. "2h", "90m"), 15m..12h
	CapacityMin *int
	Type        string
	Building    string
}

// AlternativeSuggestion represents an available room ranked against a target room.
type AlternativeSuggestion struct {
	Room         domain.Room
	Score        int
	MatchReasons []string
}

// FindAvailable returns all rooms matching criteria that are free for the ENTIRE
// requested [from, to) interval across both Google Calendar events and closures.
func (s *Service) FindAvailable(ctx context.Context, campus domain.Campus, req SearchRequest) ([]domain.Room, time.Time, time.Time, error) {
	dur, err := time.ParseDuration(strings.TrimSpace(req.Duration))
	if err != nil || dur < minSearchDuration || dur > maxSearchDuration {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("%w: duration must be between %s and %s (e.g. 1h, 90m)", ErrInvalidFilter, minSearchDuration, maxSearchDuration)
	}
	if req.CapacityMin != nil && *req.CapacityMin < 0 {
		return nil, time.Time{}, time.Time{}, fmt.Errorf("%w: capacity_min must be >= 0", ErrInvalidFilter)
	}

	loc := loadCampusLocation(campus.Timezone)
	from, err := resolveSearchStart(s.nowFn(), loc, req.Date, req.Start)
	if err != nil {
		return nil, time.Time{}, time.Time{}, err
	}
	to := from.Add(dur)

	cc, ok := s.registry.Get(campus.ID)
	if !ok {
		return nil, time.Time{}, time.Time{}, domain.ErrCacheNotReady
	}
	meta := cc.Metadata()
	if meta == nil {
		return nil, time.Time{}, time.Time{}, domain.ErrCacheNotReady
	}

	// Pre-filter metadata candidates before checking events.
	candidates := make([]domain.Room, 0, len(meta.Rooms))
	for _, r := range meta.Rooms {
		if req.Building != "" && !strings.EqualFold(r.Building.ID, req.Building) {
			continue
		}
		if req.Type != "" && !strings.EqualFold(r.Type, req.Type) {
			continue
		}
		if req.CapacityMin != nil && r.Capacity < *req.CapacityMin {
			continue
		}
		candidates = append(candidates, r)
	}

	// Resolve events from cache if [from, to) is covered, else bounded on-demand fetch.
	var eventsByRoom map[string][]domain.Event
	eventsSnap := cc.Events()
	if eventsSnap != nil && eventsSnap.CoversWindow(from, to) {
		eventsByRoom = eventsSnap.EventsByRoom
	} else {
		if s.clientLookup == nil {
			return nil, time.Time{}, time.Time{}, domain.ErrCacheNotReady
		}
		client, ok := s.clientLookup(campus.ID)
		if !ok || client == nil {
			return nil, time.Time{}, time.Time{}, domain.ErrCacheNotReady
		}
		fetched, fetchErr := client.FetchEventsForRooms(ctx, candidates, from, to)
		if fetchErr != nil {
			return nil, time.Time{}, time.Time{}, fmt.Errorf("%w: %v", domain.ErrCacheNotReady, fetchErr)
		}
		eventsByRoom = fetched
	}

	var closures []domain.Closure
	if s.closures != nil {
		closures, err = s.closures.ListOverlapping(ctx, campus.ID, from, to)
		if err != nil {
			return nil, time.Time{}, time.Time{}, fmt.Errorf("load closures for search: %w", err)
		}
	}

	available := make([]domain.Room, 0, len(candidates))
	for _, r := range candidates {
		if domain.IsAvailableForInterval(from, to, r, eventsByRoom[r.Code], closures) {
			available = append(available, r)
		}
	}

	// Closest-fit capacity first, then deterministic code order.
	slices.SortFunc(available, func(a, b domain.Room) int {
		if cmp := compareInt(a.Capacity, b.Capacity); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.Code, b.Code)
	})

	return available, from, to, nil
}

// SuggestAlternatives returns currently available rooms in the same campus ranked by:
//  1. Same building (+100)
//  2. Sufficient capacity (+50)
//  3. Compatible room type (+30)
//  4. Closest capacity difference, then room code ASC
func (s *Service) SuggestAlternatives(ctx context.Context, campus domain.Campus, targetCode string, limit int) (domain.Room, []AlternativeSuggestion, error) {
	if limit <= 0 {
		limit = defaultAlternatives
	}
	if limit > maxAlternativesLimit {
		limit = maxAlternativesLimit
	}

	cc, ok := s.registry.Get(campus.ID)
	if !ok {
		return domain.Room{}, nil, domain.ErrCacheNotReady
	}
	meta := cc.Metadata()
	eventsSnap := cc.Events()
	if meta == nil || eventsSnap == nil {
		return domain.Room{}, nil, domain.ErrCacheNotReady
	}

	target, found := lookupRoom(meta, targetCode)
	if !found {
		return domain.Room{}, nil, domain.ErrRoomNotFound
	}

	now := s.nowFn()
	loc := loadCampusLocation(campus.Timezone)

	var activeClosures []domain.Closure
	if s.closures != nil {
		var err error
		activeClosures, err = s.closures.ListOverlapping(ctx, campus.ID, now, now.Add(time.Second))
		if err != nil {
			return domain.Room{}, nil, fmt.Errorf("load active closures: %w", err)
		}
	}

	suggestions := make([]AlternativeSuggestion, 0)
	for _, candidate := range meta.Rooms {
		if strings.EqualFold(candidate.Code, target.Code) {
			continue
		}
		eval := domain.EvaluateRoom(now, loc, candidate, eventsSnap.EventsByRoom[candidate.Code], activeClosures)
		if eval.Status != domain.StatusAvailable {
			continue
		}

		score := 0
		reasons := make([]string, 0, 3)
		if candidate.Building.ID != "" && candidate.Building.ID == target.Building.ID {
			score += scoreSameBuilding
			reasons = append(reasons, "same_building")
		}
		if candidate.Capacity >= target.Capacity {
			score += scoreSufficientCap
			reasons = append(reasons, "sufficient_capacity")
		}
		if target.Type != "" && strings.EqualFold(candidate.Type, target.Type) {
			score += scoreCompatibleType
			reasons = append(reasons, "compatible_type")
		}
		if len(reasons) == 0 {
			reasons = append(reasons, "available_on_campus")
		}

		suggestions = append(suggestions, AlternativeSuggestion{
			Room:         candidate,
			Score:        score,
			MatchReasons: reasons,
		})
	}

	slices.SortFunc(suggestions, func(a, b AlternativeSuggestion) int {
		if a.Score != b.Score {
			return compareInt(b.Score, a.Score) // higher score first
		}
		diffA := int(math.Abs(float64(a.Room.Capacity - target.Capacity)))
		diffB := int(math.Abs(float64(b.Room.Capacity - target.Capacity)))
		if diffA != diffB {
			return compareInt(diffA, diffB) // closest capacity first
		}
		return strings.Compare(a.Room.Code, b.Room.Code)
	})

	if len(suggestions) > limit {
		suggestions = suggestions[:limit]
	}

	return target, suggestions, nil
}

func resolveSearchStart(now time.Time, loc *time.Location, dateStr, startStr string) (time.Time, error) {
	dateStr = strings.TrimSpace(dateStr)
	startStr = strings.TrimSpace(startStr)

	if startStr != "" {
		if parsedRFC, err := time.Parse(time.RFC3339, startStr); err == nil {
			return parsedRFC.UTC(), nil
		}
	}

	baseDay := now.In(loc)
	if dateStr != "" {
		d, err := time.ParseInLocation(dateLayout, dateStr, loc)
		if err != nil {
			return time.Time{}, fmt.Errorf("%w: date must be YYYY-MM-DD", domain.ErrInvalidPeriod)
		}
		baseDay = d
	}

	if startStr == "" {
		if dateStr == "" {
			return now.UTC(), nil
		}
		return time.Date(baseDay.Year(), baseDay.Month(), baseDay.Day(), 8, 0, 0, 0, loc).UTC(), nil
	}

	hm, err := time.Parse("15:04", startStr)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: start must be HH:MM or RFC3339", domain.ErrInvalidPeriod)
	}
	return time.Date(baseDay.Year(), baseDay.Month(), baseDay.Day(), hm.Hour(), hm.Minute(), 0, 0, loc).UTC(), nil
}
