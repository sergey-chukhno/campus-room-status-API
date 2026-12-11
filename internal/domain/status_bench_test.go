package domain

import (
	"testing"
	"time"
)

// BenchmarkEvaluateRoom measures pure CPU latency and allocations for evaluating
// a room's status against a realistic 8-event daily schedule and active closures.
func BenchmarkEvaluateRoom(b *testing.B) {
	loc, _ := time.LoadLocation("Europe/Paris")
	now := time.Date(2026, 12, 11, 10, 15, 0, 0, loc)
	rm := Room{
		Code:     "AMPHI-A",
		Name:     "Amphitheatre A",
		Building: BuildingRef{ID: "BAT-A", Name: "Batiment A"},
		Capacity: 150,
		Type:     "Cours magistral",
	}

	events := make([]Event, 0, 8)
	for h := 8; h < 16; h++ {
		events = append(events, Event{
			ID:        "evt",
			Title:     "Course",
			Start:     time.Date(2026, 12, 11, h, 0, 0, 0, loc),
			End:       time.Date(2026, 12, 11, h, 50, 0, 0, loc),
			Organizer: "prof@campus.edu",
		})
	}

	closures := []Closure{
		{
			ID:         "cl-other",
			ScopeType:  ClosureScopeRoom,
			TargetCode: "LAB-INFO-1",
			StartsAt:   now.Add(-time.Hour),
			EndsAt:     now.Add(time.Hour),
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = EvaluateRoom(now, loc, rm, events, closures)
	}
}
