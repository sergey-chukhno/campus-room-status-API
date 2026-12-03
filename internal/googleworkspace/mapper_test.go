package googleworkspace

import (
	"testing"

	admin "google.golang.org/api/admin/directory/v1"
	calendar "google.golang.org/api/calendar/v3"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

func strPtr(s string) *string { return &s }

func TestMapBuilding(t *testing.T) {
	b := MapBuilding(&admin.Building{
		BuildingId:   "BAT-A",
		BuildingName: "Bâtiment A - Informatique",
		FloorNames:   []string{"RDC", "1", "2"},
		Address: &admin.BuildingAddress{
			AddressLines: []string{"10 rue de l'Innovation"},
			PostalCode:   "13002",
			Locality:     "Marseille",
		},
	})

	if b.ID != "BAT-A" || b.Name != "Bâtiment A - Informatique" {
		t.Fatalf("unexpected building: %#v", b)
	}
	if b.Address != "10 rue de l'Innovation, 13002 Marseille" {
		t.Errorf("Address = %q, want %q", b.Address, "10 rue de l'Innovation, 13002 Marseille")
	}
	if len(b.Floors) != 3 || b.Floors[0] != "RDC" {
		t.Errorf("Floors = %#v, want [RDC 1 2]", b.Floors)
	}
}

func TestMapCalendarResource_Fallbacks(t *testing.T) {
	bldgNames := map[string]string{"BAT-A": "Bâtiment A - Informatique"}

	// Opaque numeric resourceId -> slugified resourceName; empty resourceType -> mapped category.
	room := MapCalendarResource(&admin.CalendarResource{
		ResourceId:       "1084739201",
		ResourceName:     "Amphithéâtre A",
		ResourceEmail:    "c_188@resource.calendar.google.com",
		BuildingId:       "BAT-A",
		FloorName:        "1",
		Capacity:         150,
		ResourceCategory: "CONFERENCE_ROOM",
	}, bldgNames)

	if room.Code != "AMPHITHEATRE-A" {
		t.Errorf("Code = %q, want AMPHITHEATRE-A", room.Code)
	}
	if room.Type != "Salle de réunion" {
		t.Errorf("Type = %q, want Salle de réunion", room.Type)
	}
	if room.Building.ID != "BAT-A" || room.Building.Name != "Bâtiment A - Informatique" {
		t.Errorf("Building = %#v, want BAT-A / Bâtiment A - Informatique", room.Building)
	}

	// Clean resourceId and explicit resourceType preserved; missing building falls back to DEFAULT.
	room2 := MapCalendarResource(&admin.CalendarResource{
		ResourceId:    "LAB-INFO-1",
		ResourceName:  "Laboratoire Informatique 1",
		ResourceEmail: "lab-1@resource.calendar.google.com",
		Capacity:      30,
		ResourceType:  "TP",
	}, bldgNames)

	if room2.Code != "LAB-INFO-1" || room2.Type != "TP" || room2.Building.ID != "DEFAULT" {
		t.Errorf("unexpected room2: %#v", room2)
	}
}

func TestMapCalendarEvent_TimedAllDayAndNoEmailLeak(t *testing.T) {
	ev, ok := MapCalendarEvent(&calendar.Event{
		Id:      "ev-1",
		Summary: "Cours Go",
		Status:  "confirmed",
		Start:   &calendar.EventDateTime{DateTime: "2025-01-23T14:00:00+01:00"},
		End:     &calendar.EventDateTime{DateTime: "2025-01-23T16:00:00+01:00"},
		Organizer: &calendar.EventOrganizer{
			DisplayName: "M. Dupont",
			Email:       "dupont@private.edu",
		},
	})
	if !ok {
		t.Fatal("expected valid timed event")
	}
	if ev.Organizer != "M. Dupont" {
		t.Errorf("Organizer = %q, want M. Dupont", ev.Organizer)
	}
	if ev.Cancelled {
		t.Error("expected Cancelled=false")
	}

	// Organizer with only email must not leak raw email.
	evNoName, ok := MapCalendarEvent(&calendar.Event{
		Id:        "ev-2",
		Summary:   "All Day",
		Status:    "cancelled",
		Start:     &calendar.EventDateTime{Date: "2025-01-23"},
		End:       &calendar.EventDateTime{Date: "2025-01-24"},
		Organizer: &calendar.EventOrganizer{Email: "secret@private.edu"},
	})
	if !ok {
		t.Fatal("expected valid all-day event")
	}
	if evNoName.Organizer != "" {
		t.Errorf("Organizer leaked raw email: %q", evNoName.Organizer)
	}
	if !evNoName.Cancelled {
		t.Error("expected Cancelled=true")
	}
}

func TestApplyMetadataOverrides(t *testing.T) {
	meta := MetadataResult{
		Buildings: []domain.Building{
			{ID: "BAT-A", Name: "Bldg A", Address: "", Floors: []string{"1"}},
		},
		Rooms: []domain.Room{
			{
				Code:          "AMPHITHEATRE-A",
				Name:          "Amphithéâtre A",
				ResourceEmail: "c_188@resource.calendar.google.com",
				Building:      domain.BuildingRef{ID: "BAT-A", Name: "Bldg A"},
				Floor:         "1",
				Capacity:      150,
				Type:          "Salle de réunion",
			},
		},
	}

	overrides := []domain.MetadataOverride{
		{
			EntityType:      domain.OverrideEntityBuilding,
			ExternalKey:     "BAT-A",
			NameOverride:    strPtr("Bâtiment A - Informatique"),
			AddressOverride: strPtr("10 rue de l'Innovation"),
			FloorsOverride:  []string{"RDC", "1", "2"},
		},
		{
			EntityType:   domain.OverrideEntityRoom,
			ExternalKey:  "c_188@resource.calendar.google.com",
			CodeOverride: strPtr("AMPHI-A"),
			TypeOverride: strPtr("Cours magistral"),
		},
	}

	merged := ApplyMetadataOverrides(meta, overrides)

	if merged.Buildings[0].Name != "Bâtiment A - Informatique" || merged.Buildings[0].Address != "10 rue de l'Innovation" {
		t.Errorf("building override not applied: %#v", merged.Buildings[0])
	}
	if merged.Rooms[0].Code != "AMPHI-A" || merged.Rooms[0].Type != "Cours magistral" {
		t.Errorf("room override not applied: %#v", merged.Rooms[0])
	}
	if merged.Rooms[0].Building.Name != "Bâtiment A - Informatique" {
		t.Errorf("room building name not refreshed: %q", merged.Rooms[0].Building.Name)
	}
	// Original slice must remain unmutated.
	if meta.Rooms[0].Code != "AMPHITHEATRE-A" {
		t.Errorf("input meta was mutated: %q", meta.Rooms[0].Code)
	}
}
