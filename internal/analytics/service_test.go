package analytics

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

type stubReader struct {
	lastOccQuery  domain.OccupancyQuery
	lastPredQuery domain.PredictionQuery
	agg           domain.OccupancyAggregates
	predCounts    domain.StatusCounts
	err           error
}

func (s *stubReader) QueryOccupancyStats(_ context.Context, q domain.OccupancyQuery) (domain.OccupancyAggregates, error) {
	s.lastOccQuery = q
	return s.agg, s.err
}

func (s *stubReader) QueryPredictionCounts(_ context.Context, q domain.PredictionQuery) (domain.StatusCounts, error) {
	s.lastPredQuery = q
	return s.predCounts, s.err
}

func TestService_GetOccupancyStats_ValidationAndSorting(t *testing.T) {
	fixedNow := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	campus := domain.Campus{ID: "c-1", Slug: "paris", Timezone: "Europe/Paris"}

	reader := &stubReader{
		agg: domain.OccupancyAggregates{
			Summary: domain.StatusCounts{Total: 10, Available: 4, Occupied: 5, Upcoming: 1},
			ByRoom: []domain.RoomOccupancyRow{
				{RoomCode: "TD-01", BuildingCode: "BAT-A", Counts: domain.StatusCounts{Total: 4, Occupied: 1, Available: 3}},
				{RoomCode: "AMPHI-A", BuildingCode: "BAT-A", Counts: domain.StatusCounts{Total: 6, Occupied: 4, Available: 1, Upcoming: 1}},
			},
			ByBuilding: []domain.BuildingOccupancyRow{
				{BuildingCode: "BAT-B", Counts: domain.StatusCounts{Total: 4, Occupied: 1}},
				{BuildingCode: "BAT-A", Counts: domain.StatusCounts{Total: 6, Occupied: 4}},
			},
			ByHour: []domain.HourOccupancyRow{
				{SlotHour: 14, Counts: domain.StatusCounts{Total: 5, Occupied: 4}},
				{SlotHour: 9, Counts: domain.StatusCounts{Total: 5, Occupied: 1}},
			},
			ByDayOfWeek: []domain.WeekdayOccupancyRow{
				{DayOfWeek: 3, Counts: domain.StatusCounts{Total: 5, Occupied: 3}},
				{DayOfWeek: 1, Counts: domain.StatusCounts{Total: 5, Occupied: 2}},
			},
		},
	}

	svc := NewService(reader).WithClock(func() time.Time { return fixedNow })

	// Default 7-day range
	report, err := svc.GetOccupancyStats(context.Background(), campus, OccupancyRequest{})
	if err != nil {
		t.Fatalf("GetOccupancyStats default: %v", err)
	}
	if !report.To.Equal(fixedNow) || !report.From.Equal(fixedNow.AddDate(0, 0, -7)) {
		t.Fatalf("unexpected default range: %v -> %v", report.From, report.To)
	}
	if report.Summary.OccupancyRate != 0.5 {
		t.Errorf("Summary.OccupancyRate = %v, want 0.5", report.Summary.OccupancyRate)
	}
	// Sorted by occupancy_rate DESC
	if report.ByRoom[0].RoomCode != "AMPHI-A" || report.ByRoom[1].RoomCode != "TD-01" {
		t.Errorf("ByRoom order wrong: %+v", report.ByRoom)
	}
	if report.ByBuilding[0].BuildingCode != "BAT-A" {
		t.Errorf("ByBuilding order wrong: %+v", report.ByBuilding)
	}
	// Sorted by hour ASC and weekday ASC
	if report.ByHour[0].SlotHour != 9 || report.ByHour[1].SlotHour != 14 {
		t.Errorf("ByHour order wrong: %+v", report.ByHour)
	}
	if report.ByDayOfWeek[0].DayOfWeek != 1 || report.ByDayOfWeek[0].DayName != "Monday" {
		t.Errorf("ByDayOfWeek order/name wrong: %+v", report.ByDayOfWeek)
	}

	// Range > 90 days must be rejected
	tooOld := fixedNow.AddDate(0, 0, -91)
	_, err = svc.GetOccupancyStats(context.Background(), campus, OccupancyRequest{From: &tooOld, To: &fixedNow})
	if !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("expected ErrInvalidQuery for >90d range, got %v", err)
	}

	// from >= to must be rejected
	_, err = svc.GetOccupancyStats(context.Background(), campus, OccupancyRequest{From: &fixedNow, To: &fixedNow})
	if !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("expected ErrInvalidQuery for from==to, got %v", err)
	}
}

func TestService_PredictAvailability_ConfidenceTiersAndDefaults(t *testing.T) {
	// Monday 2026-12-07 13:30 UTC == 14:30 Europe/Paris (CET = UTC+1)
	fixedNow := time.Date(2026, 12, 7, 13, 30, 0, 0, time.UTC)
	campus := domain.Campus{ID: "c-1", Slug: "paris", Timezone: "Europe/Paris"}

	tests := []struct {
		name           string
		counts         domain.StatusCounts
		wantProbNil    bool
		wantProb       float64
		wantConfidence string
	}{
		{
			name:           "zero samples",
			counts:         domain.StatusCounts{},
			wantProbNil:    true,
			wantConfidence: "low",
		},
		{
			name:           "low confidence (<4 samples)",
			counts:         domain.StatusCounts{Total: 3, Available: 2, Occupied: 1},
			wantProb:       0.6667,
			wantConfidence: "low",
		},
		{
			name:           "medium confidence (4-11 samples, upcoming counts as free)",
			counts:         domain.StatusCounts{Total: 6, Available: 4, Upcoming: 1, Occupied: 1},
			wantProb:       0.8333,
			wantConfidence: "medium",
		},
		{
			name:           "high confidence (>=12 samples)",
			counts:         domain.StatusCounts{Total: 12, Available: 9, Occupied: 2, Maintenance: 1},
			wantProb:       0.75,
			wantConfidence: "high",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reader := &stubReader{predCounts: tc.counts}
			svc := NewService(reader).WithClock(func() time.Time { return fixedNow })

			res, err := svc.PredictAvailability(context.Background(), campus, PredictionRequest{RoomCode: "AMPHI-A"})
			if err != nil {
				t.Fatalf("PredictAvailability: %v", err)
			}
			// Defaults to campus-local weekday (Monday=1) and hour (14)
			if res.DayOfWeek != 1 || res.Hour != 14 || res.WeeksAnalyzed != 6 {
				t.Errorf("unexpected defaults: dow=%d hour=%d weeks=%d", res.DayOfWeek, res.Hour, res.WeeksAnalyzed)
			}
			if res.Confidence != tc.wantConfidence {
				t.Errorf("confidence = %q, want %q", res.Confidence, tc.wantConfidence)
			}
			if tc.wantProbNil {
				if res.AvailabilityProbability != nil {
					t.Errorf("expected nil probability for 0 samples, got %v", *res.AvailabilityProbability)
				}
				if !strings.Contains(res.Explanation, "No historical observations") {
					t.Errorf("unexpected zero-sample explanation: %q", res.Explanation)
				}
			} else {
				if res.AvailabilityProbability == nil || *res.AvailabilityProbability != tc.wantProb {
					t.Errorf("probability = %v, want %v", res.AvailabilityProbability, tc.wantProb)
				}
				if !strings.Contains(res.Explanation, "AMPHI-A") {
					t.Errorf("explanation should mention room code: %q", res.Explanation)
				}
			}
		})
	}

	// Validation checks
	svc := NewService(&stubReader{}).WithClock(func() time.Time { return fixedNow })
	if _, err := svc.PredictAvailability(context.Background(), campus, PredictionRequest{}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("expected ErrInvalidQuery when room missing, got %v", err)
	}
	badDow := 7
	if _, err := svc.PredictAvailability(context.Background(), campus, PredictionRequest{RoomCode: "A101", DayOfWeek: &badDow}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("expected ErrInvalidQuery for day_of_week=7, got %v", err)
	}
	badHour := 24
	if _, err := svc.PredictAvailability(context.Background(), campus, PredictionRequest{RoomCode: "A101", Hour: &badHour}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("expected ErrInvalidQuery for hour=24, got %v", err)
	}
	badWeeks := 13
	if _, err := svc.PredictAvailability(context.Background(), campus, PredictionRequest{RoomCode: "A101", Weeks: &badWeeks}); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("expected ErrInvalidQuery for weeks=13, got %v", err)
	}
}
