package storage

import (
	"context"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

func TestAnalyticsRepository_UpsertPruneAndIsolation(t *testing.T) {
	pool, _ := setupTestDB(t)
	campusRepo := NewCampusRepository(pool)
	analyticsRepo := NewAnalyticsRepository(pool)
	ctx := context.Background()

	campusA, err := campusRepo.Create(ctx, domain.Campus{Slug: "campus-a", Name: "Campus A", IsDefault: true})
	if err != nil {
		t.Fatalf("create campus A: %v", err)
	}
	campusB, err := campusRepo.Create(ctx, domain.Campus{Slug: "campus-b", Name: "Campus B", IsDefault: false})
	if err != nil {
		t.Fatalf("create campus B: %v", err)
	}

	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -100) // older than 90 days

	// Batch insert 2 rows for Campus A (1 old, 1 recent) and 1 old row for Campus B.
	err = analyticsRepo.UpsertObservations(ctx, []domain.OccupancyObservation{
		{
			CampusID: campusA.ID, RoomCode: "AMPHI-A", BuildingCode: "BAT-A",
			ObservedAt: old, DayOfWeek: 1, SlotHour: 10, Status: domain.StatusOccupied,
		},
		{
			CampusID: campusA.ID, RoomCode: "AMPHI-A", BuildingCode: "BAT-A",
			ObservedAt: now, DayOfWeek: 1, SlotHour: 10, Status: domain.StatusAvailable,
		},
		{
			CampusID: campusB.ID, RoomCode: "AMPHI-B", BuildingCode: "BAT-B",
			ObservedAt: old, DayOfWeek: 1, SlotHour: 10, Status: domain.StatusOccupied,
		},
	})
	if err != nil {
		t.Fatalf("first UpsertObservations: %v", err)
	}

	// Re-upserting same (campusA, AMPHI-A, now) with updated status must update in place (not duplicate).
	err = analyticsRepo.UpsertObservations(ctx, []domain.OccupancyObservation{
		{
			CampusID: campusA.ID, RoomCode: "AMPHI-A", BuildingCode: "BAT-A",
			ObservedAt: now, DayOfWeek: 1, SlotHour: 10, Status: domain.StatusOccupied,
		},
	})
	if err != nil {
		t.Fatalf("idempotent UpsertObservations: %v", err)
	}

	countA, err := analyticsRepo.CountByCampus(ctx, campusA.ID)
	if err != nil {
		t.Fatalf("CountByCampus A: %v", err)
	}
	if countA != 2 {
		t.Fatalf("Campus A observation count = %d, want 2 (upsert must not duplicate)", countA)
	}

	// Prune Campus A observations older than 90 days -> deletes 1 row in Campus A, leaves Campus B untouched.
	cutoff := now.AddDate(0, 0, -90)
	deleted, err := analyticsRepo.PruneOlderThan(ctx, campusA.ID, cutoff)
	if err != nil {
		t.Fatalf("PruneOlderThan A: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}

	countAAfter, _ := analyticsRepo.CountByCampus(ctx, campusA.ID)
	countBAfter, _ := analyticsRepo.CountByCampus(ctx, campusB.ID)
	if countAAfter != 1 {
		t.Errorf("Campus A count after prune = %d, want 1", countAAfter)
	}
	if countBAfter != 1 {
		t.Errorf("Campus B count after Campus A prune = %d, want 1 (multi-campus isolation)", countBAfter)
	}
}
