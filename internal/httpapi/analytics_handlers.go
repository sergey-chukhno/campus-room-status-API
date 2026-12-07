package httpapi

import (
	"bytes"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/analytics"
)

type occupancySummaryDTO struct {
	TotalObservations int     `json:"total_observations"`
	AvailableCount    int     `json:"available_count"`
	OccupiedCount     int     `json:"occupied_count"`
	UpcomingCount     int     `json:"upcoming_count"`
	MaintenanceCount  int     `json:"maintenance_count"`
	OccupancyRate     float64 `json:"occupancy_rate"`
}

type roomOccupancyDTO struct {
	RoomCode     string `json:"room_code"`
	BuildingCode string `json:"building_code"`
	occupancySummaryDTO
}

type buildingOccupancyDTO struct {
	BuildingCode string `json:"building_code"`
	occupancySummaryDTO
}

type hourOccupancyDTO struct {
	SlotHour int `json:"slot_hour"`
	occupancySummaryDTO
}

type weekdayOccupancyDTO struct {
	DayOfWeek int    `json:"day_of_week"`
	DayName   string `json:"day_name"`
	occupancySummaryDTO
}

type occupancyStatsResponse struct {
	Timestamp   string                 `json:"timestamp"`
	Campus      string                 `json:"campus"`
	From        string                 `json:"from"`
	To          string                 `json:"to"`
	Filters     map[string]any         `json:"filters"`
	Summary     occupancySummaryDTO    `json:"summary"`
	ByRoom      []roomOccupancyDTO     `json:"by_room"`
	ByBuilding  []buildingOccupancyDTO `json:"by_building"`
	ByHour      []hourOccupancyDTO     `json:"by_hour"`
	ByDayOfWeek []weekdayOccupancyDTO  `json:"by_day_of_week"`
}

type predictionCountsDTO struct {
	Available   int `json:"available"`
	Occupied    int `json:"occupied"`
	Upcoming    int `json:"upcoming"`
	Maintenance int `json:"maintenance"`
}

type predictionResponse struct {
	Timestamp               string              `json:"timestamp"`
	Campus                  string              `json:"campus"`
	RoomCode                string              `json:"room_code"`
	DayOfWeek               int                 `json:"day_of_week"`
	DayName                 string              `json:"day_name"`
	Hour                    int                 `json:"hour"`
	WeeksAnalyzed           int                 `json:"weeks_analyzed"`
	SampleCount             int                 `json:"sample_count"`
	FreeCount               int                 `json:"free_count"`
	Counts                  predictionCountsDTO `json:"counts"`
	AvailabilityProbability *float64            `json:"availability_probability"`
	Confidence              string              `json:"confidence"`
	Explanation             string              `json:"explanation"`
}

func (h *handlers) getOccupancyStats(w http.ResponseWriter, r *http.Request) {
	if h.analytics == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Analytics service is not configured", h.nowFn())
		return
	}

	campus, _ := campusFromContext(r.Context())
	loc := loadCampusLocation(campus.Timezone)
	q := r.URL.Query()

	req := analytics.OccupancyRequest{
		BuildingCode: strings.TrimSpace(q.Get("building")),
		RoomCode:     strings.TrimSpace(q.Get("room")),
	}

	if rawFrom := strings.TrimSpace(q.Get("from")); rawFrom != "" {
		t, err := parseAnalyticsTime(rawFrom, loc, false)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "from must be YYYY-MM-DD or RFC3339", h.nowFn())
			return
		}
		req.From = &t
	}
	if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
		t, err := parseAnalyticsTime(rawTo, loc, true)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "to must be YYYY-MM-DD or RFC3339", h.nowFn())
			return
		}
		req.To = &t
	}

	report, err := h.analytics.GetOccupancyStats(r.Context(), campus, req)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	appliedFilters := make(map[string]any)
	if report.BuildingCode != "" {
		appliedFilters["building"] = report.BuildingCode
	}
	if report.RoomCode != "" {
		appliedFilters["room"] = report.RoomCode
	}

	byRoom := make([]roomOccupancyDTO, 0, len(report.ByRoom))
	for _, rm := range report.ByRoom {
		byRoom = append(byRoom, roomOccupancyDTO{
			RoomCode:            rm.RoomCode,
			BuildingCode:        rm.BuildingCode,
			occupancySummaryDTO: toSummaryDTO(rm.OccupancySummary),
		})
	}

	byBuilding := make([]buildingOccupancyDTO, 0, len(report.ByBuilding))
	for _, b := range report.ByBuilding {
		byBuilding = append(byBuilding, buildingOccupancyDTO{
			BuildingCode:        b.BuildingCode,
			occupancySummaryDTO: toSummaryDTO(b.OccupancySummary),
		})
	}

	byHour := make([]hourOccupancyDTO, 0, len(report.ByHour))
	for _, hr := range report.ByHour {
		byHour = append(byHour, hourOccupancyDTO{
			SlotHour:            hr.SlotHour,
			occupancySummaryDTO: toSummaryDTO(hr.OccupancySummary),
		})
	}

	byWeekday := make([]weekdayOccupancyDTO, 0, len(report.ByDayOfWeek))
	for _, wd := range report.ByDayOfWeek {
		byWeekday = append(byWeekday, weekdayOccupancyDTO{
			DayOfWeek:           wd.DayOfWeek,
			DayName:             wd.DayName,
			occupancySummaryDTO: toSummaryDTO(wd.OccupancySummary),
		})
	}

	writeJSON(w, http.StatusOK, occupancyStatsResponse{
		Timestamp:   h.nowFn().UTC().Format(time.RFC3339),
		Campus:      campus.Slug,
		From:        report.From.UTC().Format(time.RFC3339),
		To:          report.To.UTC().Format(time.RFC3339),
		Filters:     appliedFilters,
		Summary:     toSummaryDTO(report.Summary),
		ByRoom:      byRoom,
		ByBuilding:  byBuilding,
		ByHour:      byHour,
		ByDayOfWeek: byWeekday,
	})
}

func (h *handlers) getAvailabilityPrediction(w http.ResponseWriter, r *http.Request) {
	if h.analytics == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Analytics service is not configured", h.nowFn())
		return
	}

	campus, _ := campusFromContext(r.Context())
	q := r.URL.Query()

	req := analytics.PredictionRequest{
		RoomCode: strings.TrimSpace(q.Get("room")),
	}
	if rawDow := strings.TrimSpace(q.Get("day_of_week")); rawDow != "" {
		v, err := strconv.Atoi(rawDow)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "day_of_week must be an integer between 0 and 6", h.nowFn())
			return
		}
		req.DayOfWeek = &v
	}
	if rawHour := strings.TrimSpace(q.Get("hour")); rawHour != "" {
		v, err := strconv.Atoi(rawHour)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "hour must be an integer between 0 and 23", h.nowFn())
			return
		}
		req.Hour = &v
	}
	if rawWeeks := strings.TrimSpace(q.Get("weeks")); rawWeeks != "" {
		v, err := strconv.Atoi(rawWeeks)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "weeks must be an integer between 1 and 12", h.nowFn())
			return
		}
		req.Weeks = &v
	}

	res, err := h.analytics.PredictAvailability(r.Context(), campus, req)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	writeJSON(w, http.StatusOK, predictionResponse{
		Timestamp:     h.nowFn().UTC().Format(time.RFC3339),
		Campus:        campus.Slug,
		RoomCode:      res.RoomCode,
		DayOfWeek:     res.DayOfWeek,
		DayName:       res.DayName,
		Hour:          res.Hour,
		WeeksAnalyzed: res.WeeksAnalyzed,
		SampleCount:   res.SampleCount,
		FreeCount:     res.FreeCount,
		Counts: predictionCountsDTO{
			Available:   res.Counts.Available,
			Occupied:    res.Counts.Occupied,
			Upcoming:    res.Counts.Upcoming,
			Maintenance: res.Counts.Maintenance,
		},
		AvailabilityProbability: res.AvailabilityProbability,
		Confidence:              res.Confidence,
		Explanation:             res.Explanation,
	})
}

func (h *handlers) exportOccupancyReport(w http.ResponseWriter, r *http.Request) {
	if h.analytics == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Analytics service is not configured", h.nowFn())
		return
	}

	campus, _ := campusFromContext(r.Context())
	loc := loadCampusLocation(campus.Timezone)
	q := r.URL.Query()

	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "pdf" {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "format must be 'csv' or 'pdf'", h.nowFn())
		return
	}

	req := analytics.OccupancyRequest{
		BuildingCode: strings.TrimSpace(q.Get("building")),
		RoomCode:     strings.TrimSpace(q.Get("room")),
	}
	if rawFrom := strings.TrimSpace(q.Get("from")); rawFrom != "" {
		t, err := parseAnalyticsTime(rawFrom, loc, false)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "from must be YYYY-MM-DD or RFC3339", h.nowFn())
			return
		}
		req.From = &t
	}
	if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
		t, err := parseAnalyticsTime(rawTo, loc, true)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "to must be YYYY-MM-DD or RFC3339", h.nowFn())
			return
		}
		req.To = &t
	}

	report, err := h.analytics.GetOccupancyStats(r.Context(), campus, req)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	var buf bytes.Buffer
	var contentType string
	switch format {
	case "csv":
		if err := analytics.RenderCSV(&buf, campus, report); err != nil {
			writeDomainError(w, err, h.nowFn())
			return
		}
		contentType = "text/csv; charset=utf-8"
	case "pdf":
		if err := analytics.RenderPDF(&buf, campus, report); err != nil {
			writeDomainError(w, err, h.nowFn())
			return
		}
		contentType = "application/pdf"
	}

	filename := fmt.Sprintf(
		"occupancy-report-%s-%s-to-%s.%s",
		campus.Slug,
		report.From.UTC().Format("2006-01-02"),
		report.To.UTC().Format("2006-01-02"),
		format,
	)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func toSummaryDTO(s analytics.OccupancySummary) occupancySummaryDTO {
	return occupancySummaryDTO{
		TotalObservations: s.TotalObservations,
		AvailableCount:    s.AvailableCount,
		OccupiedCount:     s.OccupiedCount,
		UpcomingCount:     s.UpcomingCount,
		MaintenanceCount:  s.MaintenanceCount,
		OccupancyRate:     s.OccupancyRate,
	}
}

// parseAnalyticsTime parses RFC3339 or YYYY-MM-DD in loc.
// When endOfDay is true and input is date-only, it advances by 1 day so the end date is inclusive.
func parseAnalyticsTime(raw string, loc *time.Location, endOfDay bool) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	d, err := time.ParseInLocation("2006-01-02", raw, loc)
	if err != nil {
		return time.Time{}, err
	}
	if endOfDay {
		d = d.AddDate(0, 0, 1)
	}
	return d.UTC(), nil
}

func loadCampusLocation(tz string) *time.Location {
	if tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}
