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

func TestAnalyticsRepository_QueryOccupancyStatsAndPredictions(t *testing.T) {
	pool, _ := setupTestDB(t)
	campusRepo := NewCampusRepository(pool)
	analyticsRepo := NewAnalyticsRepository(pool)
	ctx := context.Background()

	campusA, err := campusRepo.Create(ctx, domain.Campus{Slug: "stats-a", Name: "Stats A", IsDefault: true})
	if err != nil {
		t.Fatalf("create campus A: %v", err)
	}
	campusB, err := campusRepo.Create(ctx, domain.Campus{Slug: "stats-b", Name: "Stats B", IsDefault: false})
	if err != nil {
		t.Fatalf("create campus B: %v", err)
	}

	// Monday 2026-12-07 and Tuesday 2026-12-08
	mon09 := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	mon10 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	tue10 := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	oldMon10 := mon10.AddDate(0, 0, -56) // 8 weeks earlier (outside 6-week window)

	seed := []domain.OccupancyObservation{
		// Campus A - BAT-A / AMPHI-A
		{CampusID: campusA.ID, RoomCode: "AMPHI-A", BuildingCode: "BAT-A", ObservedAt: mon09, DayOfWeek: 1, SlotHour: 9, Status: domain.StatusOccupied},
		{CampusID: campusA.ID, RoomCode: "AMPHI-A", BuildingCode: "BAT-A", ObservedAt: mon10, DayOfWeek: 1, SlotHour: 10, Status: domain.StatusAvailable},
		{CampusID: campusA.ID, RoomCode: "AMPHI-A", BuildingCode: "BAT-A", ObservedAt: tue10, DayOfWeek: 2, SlotHour: 10, Status: domain.StatusUpcoming},
		// Campus A - BAT-B / LAB-1
		{CampusID: campusA.ID, RoomCode: "LAB-1", BuildingCode: "BAT-B", ObservedAt: mon10, DayOfWeek: 1, SlotHour: 10, Status: domain.StatusMaintenance},
		// Campus A - older observation outside 6-week prediction window
		{CampusID: campusA.ID, RoomCode: "AMPHI-A", BuildingCode: "BAT-A", ObservedAt: oldMon10, DayOfWeek: 1, SlotHour: 10, Status: domain.StatusOccupied},
		// Campus B - must never leak into Campus A queries
		{CampusID: campusB.ID, RoomCode: "AMPHI-A", BuildingCode: "BAT-A", ObservedAt: mon10, DayOfWeek: 1, SlotHour: 10, Status: domain.StatusOccupied},
	}
	if err := analyticsRepo.UpsertObservations(ctx, seed); err != nil {
		t.Fatalf("seed observations: %v", err)
	}

	// 1. Full window query for Campus A (Dec 7 - Dec 9)
	agg, err := analyticsRepo.QueryOccupancyStats(ctx, domain.OccupancyQuery{
		CampusID: campusA.ID,
		From:     time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		To:       time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("QueryOccupancyStats: %v", err)
	}
	if agg.Summary.Total != 4 || agg.Summary.Occupied != 1 || agg.Summary.Available != 1 || agg.Summary.Upcoming != 1 || agg.Summary.Maintenance != 1 {
		t.Fatalf("unexpected summary: %+v", agg.Summary)
	}
	if len(agg.ByRoom) != 2 {
		t.Errorf("ByRoom len = %d, want 2", len(agg.ByRoom))
	}
	if len(agg.ByBuilding) != 2 {
		t.Errorf("ByBuilding len = %d, want 2", len(agg.ByBuilding))
	}
	if len(agg.ByHour) != 2 {
		t.Errorf("ByHour len = %d, want 2 (hours 9 and 10)", len(agg.ByHour))
	}
	if len(agg.ByDayOfWeek) != 2 {
		t.Errorf("ByDayOfWeek len = %d, want 2 (Mon and Tue)", len(agg.ByDayOfWeek))
	}

	// 2. Building + Room filter
	filtered, err := analyticsRepo.QueryOccupancyStats(ctx, domain.OccupancyQuery{
		CampusID:     campusA.ID,
		From:         time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC),
		To:           time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
		BuildingCode: "BAT-A",
		RoomCode:     "AMPHI-A",
	})
	if err != nil {
		t.Fatalf("QueryOccupancyStats filtered: %v", err)
	}
	if filtered.Summary.Total != 3 || len(filtered.ByRoom) != 1 || filtered.ByRoom[0].RoomCode != "AMPHI-A" {
		t.Fatalf("unexpected filtered stats: %+v", filtered)
	}

	// 3. Empty window returns zero summary and empty slices
	empty, err := analyticsRepo.QueryOccupancyStats(ctx, domain.OccupancyQuery{
		CampusID: campusA.ID,
		From:     time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC),
		To:       time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("QueryOccupancyStats empty: %v", err)
	}
	if empty.Summary.Total != 0 || len(empty.ByRoom) != 0 {
		t.Fatalf("expected empty stats, got %+v", empty)
	}

	// 4. Prediction counts for Campus A AMPHI-A Monday 10:00 over last 6 weeks (excludes oldMon10 and Campus B)
	predCounts, err := analyticsRepo.QueryPredictionCounts(ctx, domain.PredictionQuery{
		CampusID:  campusA.ID,
		RoomCode:  "AMPHI-A",
		DayOfWeek: 1,
		SlotHour:  10,
		Since:     mon10.AddDate(0, 0, -42),
		Until:     mon10.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("QueryPredictionCounts: %v", err)
	}
	if predCounts.Total != 1 || predCounts.Available != 1 {
		t.Fatalf("unexpected prediction counts: %+v (want total=1, available=1)", predCounts)
	}
}
