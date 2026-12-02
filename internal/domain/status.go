package domain

import (
	"slices"
	"time"
)

// UpcomingThreshold is the mandatory window before the next event where a free room
// transitions from "available" to "upcoming" (< 30 minutes).
const UpcomingThreshold = 30 * time.Minute

// EvaluateRoom computes the deterministic status, current/next events, and today's schedule
// for a room at the given instant and campus timezone.
//
// Status precedence:
//  1. Active administrative closure (room or building scope) -> maintenance
//  2. Ongoing non-cancelled event (start <= now < end) -> occupied
//  3. Next future non-cancelled event starting in < 30 minutes -> upcoming
//  4. Otherwise -> available
//
// Overlapping ongoing events are resolved deterministically by earliest Start,
// then earliest End, then ID. Caller slices are never mutated.
func EvaluateRoom(now time.Time, loc *time.Location, room Room, events []Event, closures []Closure) RoomEvaluation {
	if loc == nil {
		loc = time.UTC
	}

	validEvents := filterAndSortEvents(events)
	scheduleToday := scheduleForDaySorted(now, loc, validEvents)
	activeClosure := findActiveClosure(now, room, closures)

	var currentEvent *Event
	var nextEvent *Event

	for i := range validEvents {
		ev := validEvents[i]
		if !now.Before(ev.Start) && now.Before(ev.End) {
			if currentEvent == nil {
				evCopy := ev
				currentEvent = &evCopy
			}
			continue
		}
		if ev.Start.After(now) {
			evCopy := ev
			nextEvent = &evCopy
			break
		}
	}

	var status RoomStatus
	switch {
	case activeClosure != nil:
		status = StatusMaintenance
	case currentEvent != nil:
		status = StatusOccupied
	case nextEvent != nil && nextEvent.Start.Sub(now) < UpcomingThreshold:
		status = StatusUpcoming
	default:
		status = StatusAvailable
	}

	return RoomEvaluation{
		Status:        status,
		CurrentEvent:  currentEvent,
		NextEvent:     nextEvent,
		ScheduleToday: scheduleToday,
		ActiveClosure: activeClosure,
	}
}

// ScheduleForDay returns all valid non-cancelled events overlapping the calendar day
// containing day in the given location, sorted deterministically.
func ScheduleForDay(day time.Time, loc *time.Location, events []Event) []Event {
	if loc == nil {
		loc = time.UTC
	}
	return scheduleForDaySorted(day, loc, filterAndSortEvents(events))
}

// IsAvailableForInterval reports whether room is completely free for the half-open
// interval [start, end), accounting for both non-cancelled events and applicable closures.
// Back-to-back boundaries (event.End == start or event.Start == end) do not conflict.
func IsAvailableForInterval(start, end time.Time, room Room, events []Event, closures []Closure) bool {
	if !end.After(start) {
		return false
	}

	for _, c := range closures {
		if !closureAppliesToRoom(c, room) || !c.EndsAt.After(c.StartsAt) {
			continue
		}
		if intervalsOverlap(c.StartsAt, c.EndsAt, start, end) {
			return false
		}
	}

	for _, ev := range events {
		if ev.Cancelled || !ev.End.After(ev.Start) {
			continue
		}
		if intervalsOverlap(ev.Start, ev.End, start, end) {
			return false
		}
	}

	return true
}

func scheduleForDaySorted(day time.Time, loc *time.Location, sortedEvents []Event) []Event {
	inLoc := day.In(loc)
	dayStart := time.Date(inLoc.Year(), inLoc.Month(), inLoc.Day(), 0, 0, 0, 0, loc)
	dayEnd := dayStart.AddDate(0, 0, 1)

	result := make([]Event, 0)
	for _, ev := range sortedEvents {
		if intervalsOverlap(ev.Start, ev.End, dayStart, dayEnd) {
			result = append(result, ev)
		}
	}
	return result
}

func filterAndSortEvents(events []Event) []Event {
	valid := make([]Event, 0, len(events))
	for _, ev := range events {
		if ev.Cancelled || !ev.End.After(ev.Start) {
			continue
		}
		valid = append(valid, ev)
	}

	slices.SortFunc(valid, func(a, b Event) int {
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
		switch {
		case a.ID < b.ID:
			return -1
		case a.ID > b.ID:
			return 1
		default:
			return 0
		}
	})

	return valid
}

func findActiveClosure(now time.Time, room Room, closures []Closure) *Closure {
	var best *Closure
	for i := range closures {
		c := closures[i]
		if !closureAppliesToRoom(c, room) || !c.EndsAt.After(c.StartsAt) {
			continue
		}
		if !now.Before(c.StartsAt) && now.Before(c.EndsAt) {
			if best == nil || c.StartsAt.Before(best.StartsAt) {
				cCopy := c
				best = &cCopy
			}
		}
	}
	return best
}

func closureAppliesToRoom(c Closure, room Room) bool {
	switch c.ScopeType {
	case ClosureScopeRoom:
		return c.TargetCode == room.Code
	case ClosureScopeBuilding:
		return room.Building.ID != "" && c.TargetCode == room.Building.ID
	default:
		return false
	}
}

func intervalsOverlap(aStart, aEnd, bStart, bEnd time.Time) bool {
	return aStart.Before(bEnd) && aEnd.After(bStart)
}
