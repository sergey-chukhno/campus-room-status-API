package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/analytics"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

type fakeAnalyticsReader struct {
	agg        domain.OccupancyAggregates
	predCounts domain.StatusCounts
}

func (f *fakeAnalyticsReader) QueryOccupancyStats(_ context.Context, _ domain.OccupancyQuery) (domain.OccupancyAggregates, error) {
	return f.agg, nil
}

func (f *fakeAnalyticsReader) QueryPredictionCounts(_ context.Context, _ domain.PredictionQuery) (domain.StatusCounts, error) {
	return f.predCounts, nil
}

func newTestAnalyticsRouter(reader analytics.AnalyticsReader, now time.Time) http.Handler {
	campus := domain.Campus{ID: "campus-1", Slug: "paris", Name: "Paris", Timezone: "Europe/Paris", IsDefault: true}
	svc := analytics.NewService(reader).WithClock(func() time.Time { return now })

	return NewRouter(RouterOptions{
		Version:          "test",
		CampusResolver:   staticCampusResolver{def: campus, campuses: map[string]domain.Campus{"paris": campus}},
		AnalyticsService: svc,
		NowFn:            func() time.Time { return now },
	})
}

func TestAnalyticsHandlers_OccupancyStats(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	reader := &fakeAnalyticsReader{
		agg: domain.OccupancyAggregates{
			Summary: domain.StatusCounts{Total: 8, Available: 3, Occupied: 4, Upcoming: 1},
			ByRoom: []domain.RoomOccupancyRow{
				{RoomCode: "AMPHI-A", BuildingCode: "BAT-A", Counts: domain.StatusCounts{Total: 8, Available: 3, Occupied: 4, Upcoming: 1}},
			},
			ByBuilding: []domain.BuildingOccupancyRow{
				{BuildingCode: "BAT-A", Counts: domain.StatusCounts{Total: 8, Available: 3, Occupied: 4, Upcoming: 1}},
			},
			ByHour: []domain.HourOccupancyRow{
				{SlotHour: 10, Counts: domain.StatusCounts{Total: 8, Available: 3, Occupied: 4, Upcoming: 1}},
			},
			ByDayOfWeek: []domain.WeekdayOccupancyRow{
				{DayOfWeek: 1, Counts: domain.StatusCounts{Total: 8, Available: 3, Occupied: 4, Upcoming: 1}},
			},
		},
	}

	router := newTestAnalyticsRouter(reader, now)

	// Valid date-only query with filters
	req := httptest.NewRequest(http.MethodGet, "/api/v1/analytics/occupancy?from=2026-12-01&to=2026-12-07&building=BAT-A&room=AMPHI-A", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /analytics/occupancy status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	var resp occupancyStatsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Campus != "paris" || resp.Summary.TotalObservations != 8 || resp.Summary.OccupancyRate != 0.5 {
		t.Errorf("unexpected summary response: %+v", resp)
	}
	if len(resp.ByRoom) != 1 || resp.ByRoom[0].RoomCode != "AMPHI-A" {
		t.Errorf("unexpected by_room: %+v", resp.ByRoom)
	}

	// Range > 90 days -> 400 INVALID_PARAMETERS
	reqTooWide := httptest.NewRequest(http.MethodGet, "/api/v1/analytics/occupancy?from=2026-01-01&to=2026-12-07", nil)
	recTooWide := httptest.NewRecorder()
	router.ServeHTTP(recTooWide, reqTooWide)
	if recTooWide.Code != http.StatusBadRequest {
		t.Fatalf("range >90d status = %d, want 400", recTooWide.Code)
	}

	// Invalid date format -> 400 INVALID_PARAMETERS
	reqBadDate := httptest.NewRequest(http.MethodGet, "/api/v1/analytics/occupancy?from=not-a-date", nil)
	recBadDate := httptest.NewRecorder()
	router.ServeHTTP(recBadDate, reqBadDate)
	if recBadDate.Code != http.StatusBadRequest {
		t.Fatalf("invalid from status = %d, want 400", recBadDate.Code)
	}
}

func TestAnalyticsHandlers_Predictions(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	reader := &fakeAnalyticsReader{
		predCounts: domain.StatusCounts{Total: 12, Available: 8, Upcoming: 1, Occupied: 3},
	}

	router := newTestAnalyticsRouter(reader, now)

	// Valid prediction query
	req := httptest.NewRequest(http.MethodGet, "/api/v1/analytics/predictions?room=AMPHI-A&day_of_week=2&hour=14&weeks=6", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /analytics/predictions status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	var resp predictionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.RoomCode != "AMPHI-A" || resp.DayName != "Tuesday" || resp.Hour != 14 || resp.Confidence != "high" {
		t.Errorf("unexpected prediction response: %+v", resp)
	}
	if resp.AvailabilityProbability == nil || *resp.AvailabilityProbability != 0.75 {
		t.Errorf("availability_probability = %v, want 0.75", resp.AvailabilityProbability)
	}

	// Missing required room -> 400
	reqNoRoom := httptest.NewRequest(http.MethodGet, "/api/v1/analytics/predictions?day_of_week=2&hour=14", nil)
	recNoRoom := httptest.NewRecorder()
	router.ServeHTTP(recNoRoom, reqNoRoom)
	if recNoRoom.Code != http.StatusBadRequest {
		t.Fatalf("missing room status = %d, want 400", recNoRoom.Code)
	}

	// Non-integer hour -> 400
	reqBadHour := httptest.NewRequest(http.MethodGet, "/api/v1/analytics/predictions?room=AMPHI-A&hour=abc", nil)
	recBadHour := httptest.NewRecorder()
	router.ServeHTTP(recBadHour, reqBadHour)
	if recBadHour.Code != http.StatusBadRequest {
		t.Fatalf("non-int hour status = %d, want 400", recBadHour.Code)
	}

	// Zero samples -> 200 with availability_probability == null
	zeroRouter := newTestAnalyticsRouter(&fakeAnalyticsReader{}, now)
	reqZero := httptest.NewRequest(http.MethodGet, "/api/v1/analytics/predictions?room=UNKNOWN-1", nil)
	recZero := httptest.NewRecorder()
	zeroRouter.ServeHTTP(recZero, reqZero)
	if recZero.Code != http.StatusOK {
		t.Fatalf("zero-sample prediction status = %d, want 200", recZero.Code)
	}
	var zeroResp predictionResponse
	if err := json.Unmarshal(recZero.Body.Bytes(), &zeroResp); err != nil {
		t.Fatalf("unmarshal zero response: %v", err)
	}
	if zeroResp.AvailabilityProbability != nil || zeroResp.Confidence != "low" {
		t.Errorf("expected nil probability & low confidence, got %+v", zeroResp)
	}
}
