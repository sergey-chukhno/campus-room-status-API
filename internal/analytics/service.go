package analytics

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

const (
	MaxRangeDays           = 90
	DefaultRangeDays       = 7
	DefaultPredictionWeeks = 6
	MinPredictionWeeks     = 1
	MaxPredictionWeeks     = 12
)

// ErrInvalidQuery indicates a caller-supplied analytics filter or range is invalid.
var ErrInvalidQuery = errors.New("invalid analytics query")

// AnalyticsReader defines the read-only storage operations required by Service.
type AnalyticsReader interface {
	QueryOccupancyStats(ctx context.Context, query domain.OccupancyQuery) (domain.OccupancyAggregates, error)
	QueryPredictionCounts(ctx context.Context, query domain.PredictionQuery) (domain.StatusCounts, error)
}

// OccupancyRequest holds optional user-supplied parameters for occupancy statistics.
type OccupancyRequest struct {
	From         *time.Time
	To           *time.Time
	BuildingCode string
	RoomCode     string
}

// OccupancySummary holds overall observation counts and occupancy rate.
type OccupancySummary struct {
	TotalObservations int
	AvailableCount    int
	OccupiedCount     int
	UpcomingCount     int
	MaintenanceCount  int
	OccupancyRate     float64
}

// RoomOccupancyStat holds occupancy statistics for a single room.
type RoomOccupancyStat struct {
	RoomCode     string
	BuildingCode string
	OccupancySummary
}

// BuildingOccupancyStat holds occupancy statistics for a single building.
type BuildingOccupancyStat struct {
	BuildingCode string
	OccupancySummary
}

// HourOccupancyStat holds occupancy statistics for a campus-local hour (0-23).
type HourOccupancyStat struct {
	SlotHour int
	OccupancySummary
}

// WeekdayOccupancyStat holds occupancy statistics for a campus-local weekday (0=Sunday..6=Saturday).
type WeekdayOccupancyStat struct {
	DayOfWeek int
	DayName   string
	OccupancySummary
}

// OccupancyReport is the complete structured result of GetOccupancyStats.
type OccupancyReport struct {
	From         time.Time
	To           time.Time
	BuildingCode string
	RoomCode     string
	Summary      OccupancySummary
	ByRoom       []RoomOccupancyStat
	ByBuilding   []BuildingOccupancyStat
	ByHour       []HourOccupancyStat
	ByDayOfWeek  []WeekdayOccupancyStat
}

// PredictionRequest holds parameters for explainable availability prediction.
type PredictionRequest struct {
	RoomCode  string
	DayOfWeek *int
	Hour      *int
	Weeks     *int
}

// PredictionResult is the transparent, sample-counted availability estimate.
type PredictionResult struct {
	RoomCode                string
	DayOfWeek               int
	DayName                 string
	Hour                    int
	WeeksAnalyzed           int
	SampleCount             int
	FreeCount               int
	Counts                  domain.StatusCounts
	AvailabilityProbability *float64
	Confidence              string
	Explanation             string
}

// Service computes occupancy statistics and explainable availability predictions.
type Service struct {
	reader AnalyticsReader
	nowFn  func() time.Time
}

// NewService creates an analytics Service backed by reader.
func NewService(reader AnalyticsReader) *Service {
	return &Service{
		reader: reader,
		nowFn:  func() time.Time { return time.Now().UTC() },
	}
}

// WithClock overrides the clock for deterministic tests.
func (s *Service) WithClock(nowFn func() time.Time) *Service {
	if nowFn != nil {
		s.nowFn = nowFn
	}
	return s
}

// GetOccupancyStats validates the time window (max 90 days), runs SQL aggregations,
// computes rounded occupancy rates, and sorts breakdowns deterministically.
func (s *Service) GetOccupancyStats(ctx context.Context, campus domain.Campus, req OccupancyRequest) (OccupancyReport, error) {
	now := s.nowFn().UTC()

	var from, to time.Time
	switch {
	case req.From == nil && req.To == nil:
		to = now
		from = to.AddDate(0, 0, -DefaultRangeDays)
	case req.From != nil && req.To == nil:
		from = req.From.UTC()
		to = now
	case req.From == nil && req.To != nil:
		to = req.To.UTC()
		from = to.AddDate(0, 0, -DefaultRangeDays)
	default:
		from = req.From.UTC()
		to = req.To.UTC()
	}

	if !from.Before(to) {
		return OccupancyReport{}, fmt.Errorf("%w: 'from' must be strictly before 'to'", ErrInvalidQuery)
	}
	maxWindow := time.Duration(MaxRangeDays) * 24 * time.Hour
	if to.Sub(from) > maxWindow {
		return OccupancyReport{}, fmt.Errorf("%w: date range cannot exceed %d days", ErrInvalidQuery, MaxRangeDays)
	}

	building := strings.TrimSpace(req.BuildingCode)
	roomCode := strings.TrimSpace(req.RoomCode)

	agg, err := s.reader.QueryOccupancyStats(ctx, domain.OccupancyQuery{
		CampusID:     campus.ID,
		From:         from,
		To:           to,
		BuildingCode: building,
		RoomCode:     roomCode,
	})
	if err != nil {
		return OccupancyReport{}, err
	}

	byRoom := make([]RoomOccupancyStat, 0, len(agg.ByRoom))
	for _, r := range agg.ByRoom {
		byRoom = append(byRoom, RoomOccupancyStat{
			RoomCode:         r.RoomCode,
			BuildingCode:     r.BuildingCode,
			OccupancySummary: buildSummary(r.Counts),
		})
	}
	sort.Slice(byRoom, func(i, j int) bool {
		if byRoom[i].OccupancyRate != byRoom[j].OccupancyRate {
			return byRoom[i].OccupancyRate > byRoom[j].OccupancyRate
		}
		return byRoom[i].RoomCode < byRoom[j].RoomCode
	})

	byBuilding := make([]BuildingOccupancyStat, 0, len(agg.ByBuilding))
	for _, b := range agg.ByBuilding {
		byBuilding = append(byBuilding, BuildingOccupancyStat{
			BuildingCode:     b.BuildingCode,
			OccupancySummary: buildSummary(b.Counts),
		})
	}
	sort.Slice(byBuilding, func(i, j int) bool {
		if byBuilding[i].OccupancyRate != byBuilding[j].OccupancyRate {
			return byBuilding[i].OccupancyRate > byBuilding[j].OccupancyRate
		}
		return byBuilding[i].BuildingCode < byBuilding[j].BuildingCode
	})

	byHour := make([]HourOccupancyStat, 0, len(agg.ByHour))
	for _, h := range agg.ByHour {
		byHour = append(byHour, HourOccupancyStat{
			SlotHour:         h.SlotHour,
			OccupancySummary: buildSummary(h.Counts),
		})
	}
	sort.Slice(byHour, func(i, j int) bool {
		return byHour[i].SlotHour < byHour[j].SlotHour
	})

	byWeekday := make([]WeekdayOccupancyStat, 0, len(agg.ByDayOfWeek))
	for _, d := range agg.ByDayOfWeek {
		byWeekday = append(byWeekday, WeekdayOccupancyStat{
			DayOfWeek:        d.DayOfWeek,
			DayName:          weekdayName(d.DayOfWeek),
			OccupancySummary: buildSummary(d.Counts),
		})
	}
	sort.Slice(byWeekday, func(i, j int) bool {
		return byWeekday[i].DayOfWeek < byWeekday[j].DayOfWeek
	})

	return OccupancyReport{
		From:         from,
		To:           to,
		BuildingCode: building,
		RoomCode:     roomCode,
		Summary:      buildSummary(agg.Summary),
		ByRoom:       byRoom,
		ByBuilding:   byBuilding,
		ByHour:       byHour,
		ByDayOfWeek:  byWeekday,
	}, nil
}

// PredictAvailability computes a transparent historical free-rate probability for
// a given room, weekday, and hour over the last N weeks, with honest confidence tiers.
func (s *Service) PredictAvailability(ctx context.Context, campus domain.Campus, req PredictionRequest) (PredictionResult, error) {
	roomCode := strings.TrimSpace(req.RoomCode)
	if roomCode == "" {
		return PredictionResult{}, fmt.Errorf("%w: 'room' is required", ErrInvalidQuery)
	}

	nowUTC := s.nowFn().UTC()
	loc := loadLocation(campus.Timezone)
	nowLocal := nowUTC.In(loc)

	dow := int(nowLocal.Weekday())
	if req.DayOfWeek != nil {
		if *req.DayOfWeek < 0 || *req.DayOfWeek > 6 {
			return PredictionResult{}, fmt.Errorf("%w: 'day_of_week' must be between 0 (Sunday) and 6 (Saturday)", ErrInvalidQuery)
		}
		dow = *req.DayOfWeek
	}

	hour := nowLocal.Hour()
	if req.Hour != nil {
		if *req.Hour < 0 || *req.Hour > 23 {
			return PredictionResult{}, fmt.Errorf("%w: 'hour' must be between 0 and 23", ErrInvalidQuery)
		}
		hour = *req.Hour
	}

	weeks := DefaultPredictionWeeks
	if req.Weeks != nil {
		if *req.Weeks < MinPredictionWeeks || *req.Weeks > MaxPredictionWeeks {
			return PredictionResult{}, fmt.Errorf("%w: 'weeks' must be between %d and %d", ErrInvalidQuery, MinPredictionWeeks, MaxPredictionWeeks)
		}
		weeks = *req.Weeks
	}

	since := nowUTC.AddDate(0, 0, -weeks*7)
	counts, err := s.reader.QueryPredictionCounts(ctx, domain.PredictionQuery{
		CampusID:  campus.ID,
		RoomCode:  roomCode,
		DayOfWeek: dow,
		SlotHour:  hour,
		Since:     since,
		Until:     nowUTC,
	})
	if err != nil {
		return PredictionResult{}, err
	}

	freeCount := counts.Available + counts.Upcoming
	dayName := weekdayName(dow)
	confidence := confidenceForSamples(counts.Total)

	var prob *float64
	var explanation string
	if counts.Total == 0 {
		explanation = fmt.Sprintf(
			"No historical observations recorded yet for room %s on %ss at %02d:00 in the last %d weeks.",
			roomCode, dayName, hour, weeks,
		)
	} else {
		p := round4(float64(freeCount) / float64(counts.Total))
		prob = &p
		pct := int(math.Round(p * 100))
		explanation = fmt.Sprintf(
			"Based on %d observations of room %s on %ss at %02d:00 over the last %d weeks: free %d%% of the time (%d/%d). Confidence is %s (%s).",
			counts.Total, roomCode, dayName, hour, weeks, pct, freeCount, counts.Total, confidence, confidenceBand(confidence),
		)
	}

	return PredictionResult{
		RoomCode:                roomCode,
		DayOfWeek:               dow,
		DayName:                 dayName,
		Hour:                    hour,
		WeeksAnalyzed:           weeks,
		SampleCount:             counts.Total,
		FreeCount:               freeCount,
		Counts:                  counts,
		AvailabilityProbability: prob,
		Confidence:              confidence,
		Explanation:             explanation,
	}, nil
}

func buildSummary(c domain.StatusCounts) OccupancySummary {
	var rate float64
	if c.Total > 0 {
		rate = round4(float64(c.Occupied) / float64(c.Total))
	}
	return OccupancySummary{
		TotalObservations: c.Total,
		AvailableCount:    c.Available,
		OccupiedCount:     c.Occupied,
		UpcomingCount:     c.Upcoming,
		MaintenanceCount:  c.Maintenance,
		OccupancyRate:     rate,
	}
}

func confidenceForSamples(n int) string {
	switch {
	case n >= 12:
		return "high"
	case n >= 4:
		return "medium"
	default:
		return "low"
	}
}

func confidenceBand(c string) string {
	switch c {
	case "high":
		return ">= 12 samples"
	case "medium":
		return "4-11 samples"
	default:
		return "< 4 samples"
	}
}

func weekdayName(dow int) string {
	if dow < 0 || dow > 6 {
		return "Unknown"
	}
	return time.Weekday(dow).String()
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
