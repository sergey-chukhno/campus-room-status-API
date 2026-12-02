package domain

import (
	"testing"
	"time"
)

func mustTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatalf("parse time %q: %v", value, err)
	}
	return parsed
}

func sampleRoom() Room {
	return Room{
		Code:          "AMPHI-A",
		Name:          "Amphithéâtre A",
		ResourceEmail: "amphi-a@example.edu",
		Building:      BuildingRef{ID: "BAT-A", Name: "Bâtiment A"},
		Floor:         "1",
		Capacity:      150,
		Type:          "Cours magistral",
	}
}

func TestEvaluateRoom_StatusesAndBoundaries(t *testing.T) {
	room := sampleRoom()

	tests := []struct {
		name            string
		now             string
		events          []Event
		closures        []Closure
		wantStatus      RoomStatus
		wantCurrentID   string
		wantNextID      string
		wantHasClosure  bool
	}{
		{
			name:       "no events and no closures is available",
			now:        "2025-01-23T14:00:00Z",
			wantStatus: StatusAvailable,
		},
		{
			name: "exact 30 minutes before next event is available",
			now:  "2025-01-23T13:30:00Z",
			events: []Event{
				{ID: "e1", Title: "Architecture", Start: mustTime(t, "2025-01-23T14:00:00Z"), End: mustTime(t, "2025-01-23T16:00:00Z")},
			},
			wantStatus: StatusAvailable,
			wantNextID: "e1",
		},
		{
			name: "29m59s before next event is upcoming",
			now:  "2025-01-23T13:30:01Z",
			events: []Event{
				{ID: "e1", Title: "Architecture", Start: mustTime(t, "2025-01-23T14:00:00Z"), End: mustTime(t, "2025-01-23T16:00:00Z")},
			},
			wantStatus: StatusUpcoming,
			wantNextID: "e1",
		},
		{
			name: "exact event start is occupied",
			now:  "2025-01-23T14:00:00Z",
			events: []Event{
				{ID: "e1", Title: "Architecture", Start: mustTime(t, "2025-01-23T14:00:00Z"), End: mustTime(t, "2025-01-23T16:00:00Z")},
			},
			wantStatus:    StatusOccupied,
			wantCurrentID: "e1",
		},
		{
			name: "exact event end transitions to available when no next event",
			now:  "2025-01-23T16:00:00Z",
			events: []Event{
				{ID: "e1", Title: "Architecture", Start: mustTime(t, "2025-01-23T14:00:00Z"), End: mustTime(t, "2025-01-23T16:00:00Z")},
			},
			wantStatus: StatusAvailable,
		},
		{
			name: "back-to-back events switch immediately at boundary",
			now:  "2025-01-23T16:00:00Z",
			events: []Event{
				{ID: "e2", Title: "DB", Start: mustTime(t, "2025-01-23T16:00:00Z"), End: mustTime(t, "2025-01-23T18:00:00Z")},
				{ID: "e1", Title: "Arch", Start: mustTime(t, "2025-01-23T14:00:00Z"), End: mustTime(t, "2025-01-23T16:00:00Z")},
			},
			wantStatus:    StatusOccupied,
			wantCurrentID: "e2",
		},
		{
			name: "overlapping events pick earliest start deterministically and keep future next event",
			now:  "2025-01-23T14:15:00Z",
			events: []Event{
				{ID: "e3", Title: "Later Class", Start: mustTime(t, "2025-01-23T15:00:00Z"), End: mustTime(t, "2025-01-23T16:00:00Z")},
				{ID: "e2", Title: "Second Ongoing", Start: mustTime(t, "2025-01-23T14:00:00Z"), End: mustTime(t, "2025-01-23T15:30:00Z")},
				{ID: "e1", Title: "Earliest Ongoing", Start: mustTime(t, "2025-01-23T13:00:00Z"), End: mustTime(t, "2025-01-23T17:00:00Z")},
			},
			wantStatus:    StatusOccupied,
			wantCurrentID: "e1",
			wantNextID:    "e3",
		},
		{
			name: "cancelled events are ignored",
			now:  "2025-01-23T14:15:00Z",
			events: []Event{
				{ID: "e1", Title: "Cancelled", Start: mustTime(t, "2025-01-23T14:00:00Z"), End: mustTime(t, "2025-01-23T16:00:00Z"), Cancelled: true},
				{ID: "e2", Title: "Next", Start: mustTime(t, "2025-01-23T14:30:00Z"), End: mustTime(t, "2025-01-23T15:30:00Z")},
			},
			wantStatus: StatusUpcoming,
			wantNextID: "e2",
		},
		{
			name: "room closure overrides ongoing event",
			now:  "2025-01-23T14:15:00Z",
			events: []Event{
				{ID: "e1", Title: "Class", Start: mustTime(t, "2025-01-23T14:00:00Z"), End: mustTime(t, "2025-01-23T16:00:00Z")},
			},
			closures: []Closure{
				{ID: "c1", ScopeType: ClosureScopeRoom, TargetCode: "AMPHI-A", StartsAt: mustTime(t, "2025-01-23T13:00:00Z"), EndsAt: mustTime(t, "2025-01-23T18:00:00Z"), Reason: "Projector repair"},
			},
			wantStatus:     StatusMaintenance,
			wantCurrentID:  "e1",
			wantHasClosure: true,
		},
		{
			name: "building closure overrides available room",
			now:  "2025-01-23T14:15:00Z",
			closures: []Closure{
				{ID: "c1", ScopeType: ClosureScopeBuilding, TargetCode: "BAT-A", StartsAt: mustTime(t, "2025-01-23T08:00:00Z"), EndsAt: mustTime(t, "2025-01-23T20:00:00Z"), Reason: "Power maintenance"},
			},
			wantStatus:     StatusMaintenance,
			wantHasClosure: true,
		},
		{
			name: "closure for another building or room does not affect room",
			now:  "2025-01-23T14:15:00Z",
			closures: []Closure{
				{ID: "c1", ScopeType: ClosureScopeBuilding, TargetCode: "BAT-B", StartsAt: mustTime(t, "2025-01-23T08:00:00Z"), EndsAt: mustTime(t, "2025-01-23T20:00:00Z")},
				{ID: "c2", ScopeType: ClosureScopeRoom, TargetCode: "LAB-1", StartsAt: mustTime(t, "2025-01-23T08:00:00Z"), EndsAt: mustTime(t, "2025-01-23T20:00:00Z")},
			},
			wantStatus: StatusAvailable,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			eval := EvaluateRoom(mustTime(t, tc.now), time.UTC, room, tc.events, tc.closures)

			if eval.Status != tc.wantStatus {
				t.Errorf("Status = %q, want %q", eval.Status, tc.wantStatus)
			}
			gotCurrent := ""
			if eval.CurrentEvent != nil {
				gotCurrent = eval.CurrentEvent.ID
			}
			if gotCurrent != tc.wantCurrentID {
				t.Errorf("CurrentEvent.ID = %q, want %q", gotCurrent, tc.wantCurrentID)
			}
			gotNext := ""
			if eval.NextEvent != nil {
				gotNext = eval.NextEvent.ID
			}
			if gotNext != tc.wantNextID {
				t.Errorf("NextEvent.ID = %q, want %q", gotNext, tc.wantNextID)
			}
			if (eval.ActiveClosure != nil) != tc.wantHasClosure {
				t.Errorf("ActiveClosure present = %v, want %v", eval.ActiveClosure != nil, tc.wantHasClosure)
			}
		})
	}
}

func TestScheduleForDay_CampusTimezone(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatalf("load Europe/Paris: %v", err)
	}

	// 2025-01-23 23:30 UTC is 2025-01-24 00:30 in Europe/Paris (UTC+1 in January).
	now := mustTime(t, "2025-01-23T23:30:00Z")
	events := []Event{
		{ID: "jan23-paris", Title: "Yesterday in Paris", Start: mustTime(t, "2025-01-23T14:00:00Z"), End: mustTime(t, "2025-01-23T16:00:00Z")},
		{ID: "jan24-paris", Title: "Today in Paris", Start: mustTime(t, "2025-01-24T08:00:00Z"), End: mustTime(t, "2025-01-24T10:00:00Z")},
		{ID: "cancelled", Title: "Cancelled", Start: mustTime(t, "2025-01-24T10:00:00Z"), End: mustTime(t, "2025-01-24T11:00:00Z"), Cancelled: true},
	}

	sched := ScheduleForDay(now, paris, events)
	if len(sched) != 1 || sched[0].ID != "jan24-paris" {
		t.Fatalf("ScheduleForDay = %#v, want only jan24-paris", sched)
	}
}

func TestIsAvailableForInterval(t *testing.T) {
	room := sampleRoom()
	events := []Event{
		{ID: "e1", Start: mustTime(t, "2025-01-23T10:00:00Z"), End: mustTime(t, "2025-01-23T12:00:00Z")},
		{ID: "e2", Start: mustTime(t, "2025-01-23T14:00:00Z"), End: mustTime(t, "2025-01-23T16:00:00Z"), Cancelled: true},
	}
	closures := []Closure{
		{ID: "c1", ScopeType: ClosureScopeBuilding, TargetCode: "BAT-A", StartsAt: mustTime(t, "2025-01-23T17:00:00Z"), EndsAt: mustTime(t, "2025-01-23T19:00:00Z")},
	}

	tests := []struct {
		name  string
		start string
		end   string
		want  bool
	}{
		{"invalid zero-length interval", "2025-01-23T08:00:00Z", "2025-01-23T08:00:00Z", false},
		{"free before event (back-to-back end)", "2025-01-23T08:00:00Z", "2025-01-23T10:00:00Z", true},
		{"partial overlap at start", "2025-01-23T09:30:00Z", "2025-01-23T10:30:00Z", false},
		{"free after event (back-to-back start)", "2025-01-23T12:00:00Z", "2025-01-23T14:00:00Z", true},
		{"cancelled event does not block", "2025-01-23T14:00:00Z", "2025-01-23T16:00:00Z", true},
		{"building closure blocks interval", "2025-01-23T16:30:00Z", "2025-01-23T17:30:00Z", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := IsAvailableForInterval(mustTime(t, tc.start), mustTime(t, tc.end), room, events, closures)
			if got != tc.want {
				t.Errorf("IsAvailableForInterval(%s, %s) = %v, want %v", tc.start, tc.end, got, tc.want)
			}
		})
	}
}
