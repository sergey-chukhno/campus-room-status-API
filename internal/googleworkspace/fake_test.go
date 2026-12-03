package googleworkspace

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestFakeClient_NormalAndOutageModes(t *testing.T) {
	ctx := context.Background()
	fake := NewFakeClient()

	meta, err := fake.FetchMetadata(ctx)
	if err != nil {
		t.Fatalf("FetchMetadata: %v", err)
	}
	if len(meta.Buildings) < 2 || len(meta.Rooms) < 3 {
		t.Fatalf("expected seeded buildings and rooms, got %d buildings, %d rooms", len(meta.Buildings), len(meta.Rooms))
	}

	now := time.Now().UTC()
	events, err := fake.FetchEventsForRooms(ctx, meta.Rooms, now.Add(-1*time.Hour), now.Add(6*time.Hour))
	if err != nil {
		t.Fatalf("FetchEventsForRooms: %v", err)
	}
	if len(events["AMPHI-A"]) == 0 {
		t.Error("expected seeded events for AMPHI-A")
	}

	fake.SetOutage(true, false)
	if _, err := fake.FetchMetadata(ctx); !errors.Is(err, ErrSimulatedAdminOutage) {
		t.Errorf("expected ErrSimulatedAdminOutage, got %v", err)
	}

	fake.SetOutage(false, true)
	if _, err := fake.FetchEventsForRooms(ctx, meta.Rooms, now, now.Add(time.Hour)); !errors.Is(err, ErrSimulatedCalendarOutage) {
		t.Errorf("expected ErrSimulatedCalendarOutage, got %v", err)
	}
}
