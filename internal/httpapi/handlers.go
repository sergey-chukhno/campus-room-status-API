package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/sergey-chukhno/campus-room-status-API/internal/analytics"
	"github.com/sergey-chukhno/campus-room-status-API/internal/closure"
	"github.com/sergey-chukhno/campus-room-status-API/internal/realtime"
	"github.com/sergey-chukhno/campus-room-status-API/internal/room"
	"github.com/sergey-chukhno/campus-room-status-API/internal/webhook"
)

type handlers struct {
	rooms        *room.Service
	closures     *closure.Service
	analytics    *analytics.Service
	events       *realtime.Broker
	webhooks     *webhook.Service
	sseHeartbeat time.Duration
	overrides    OverrideStore
	refresher    MetadataRefresher
	version      string
	nowFn        func() time.Time
}

func (h *handlers) listBuildings(w http.ResponseWriter, r *http.Request) {
	campus, _ := campusFromContext(r.Context())
	buildings, err := h.rooms.ListBuildings(r.Context(), campus)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	dtos := make([]buildingDTO, 0, len(buildings))
	for _, b := range buildings {
		dtos = append(dtos, toBuildingDTO(b))
	}

	writeJSON(w, http.StatusOK, buildingsResponse{
		Timestamp: h.nowFn().UTC().Format(time.RFC3339),
		Buildings: dtos,
	})
}

func (h *handlers) listRooms(w http.ResponseWriter, r *http.Request) {
	campus, _ := campusFromContext(r.Context())
	q := r.URL.Query()

	filter := room.ListFilter{
		Building: strings.TrimSpace(q.Get("building")),
		Type:     strings.TrimSpace(q.Get("type")),
		Status:   strings.TrimSpace(q.Get("status")),
		Sort:     strings.TrimSpace(q.Get("sort")),
		Order:    strings.TrimSpace(q.Get("order")),
	}

	appliedFilters := make(map[string]any)
	if filter.Building != "" {
		appliedFilters["building"] = filter.Building
	}
	if filter.Type != "" {
		appliedFilters["type"] = filter.Type
	}
	if filter.Status != "" {
		appliedFilters["status"] = filter.Status
	}
	if rawMin := strings.TrimSpace(q.Get("capacity_min")); rawMin != "" {
		v, err := strconv.Atoi(rawMin)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "capacity_min must be a valid integer", h.nowFn())
			return
		}
		filter.CapacityMin = &v
		appliedFilters["capacity_min"] = v
	}
	if rawMax := strings.TrimSpace(q.Get("capacity_max")); rawMax != "" {
		v, err := strconv.Atoi(rawMax)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "capacity_max must be a valid integer", h.nowFn())
			return
		}
		filter.CapacityMax = &v
		appliedFilters["capacity_max"] = v
	}
	if filter.Sort != "" {
		appliedFilters["sort"] = filter.Sort
	}
	if filter.Order != "" {
		appliedFilters["order"] = filter.Order
	}

	items, err := h.rooms.ListRooms(r.Context(), campus, filter)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	roomDTOs := make([]roomSummaryDTO, 0, len(items))
	for _, item := range items {
		roomDTOs = append(roomDTOs, toRoomSummaryDTO(item))
	}

	writeJSON(w, http.StatusOK, roomsListResponse{
		Timestamp: h.nowFn().UTC().Format(time.RFC3339),
		Filters:   appliedFilters,
		Count:     len(roomDTOs),
		Rooms:     roomDTOs,
	})
}

func (h *handlers) getRoom(w http.ResponseWriter, r *http.Request) {
	campus, _ := campusFromContext(r.Context())
	code := strings.TrimSpace(chi.URLParam(r, "code"))
	if code == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "room code is required", h.nowFn())
		return
	}

	item, err := h.rooms.GetRoom(r.Context(), campus, code)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	writeJSON(w, http.StatusOK, roomDetailResponse{
		Timestamp: h.nowFn().UTC().Format(time.RFC3339),
		Room:      toRoomDetailDTO(item),
	})
}

func (h *handlers) getRoomSchedule(w http.ResponseWriter, r *http.Request) {
	campus, _ := campusFromContext(r.Context())
	code := strings.TrimSpace(chi.URLParam(r, "code"))
	startDate := strings.TrimSpace(r.URL.Query().Get("start"))
	endDate := strings.TrimSpace(r.URL.Query().Get("end"))

	if code == "" || startDate == "" || endDate == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "code, start, and end query parameters are required", h.nowFn())
		return
	}

	rm, events, err := h.rooms.GetRoomSchedule(r.Context(), campus, code, startDate, endDate)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	eventDTOs := make([]eventDTO, 0, len(events))
	for _, ev := range events {
		eventDTOs = append(eventDTOs, toEventDTO(ev))
	}

	writeJSON(w, http.StatusOK, roomScheduleResponse{
		RoomCode: rm.Code,
		Period: schedulePeriodDTO{
			Start: startDate,
			End:   endDate,
		},
		Events: eventDTOs,
	})
}

func (h *handlers) health(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	campus, _ := campusFromContext(r.Context())
	health := h.rooms.Health(r.Context(), campus, h.version, time.Since(start).Milliseconds())

	status := http.StatusOK
	if health.Status == "unhealthy" {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, toHealthResponse(health))
}

func notFoundHandler(nowFn func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", fmt.Sprintf("Endpoint %s %s does not exist", r.Method, r.URL.Path), nowFn())
	}
}

func methodNotAllowedHandler(nowFn func() time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", fmt.Sprintf("Method %s is not allowed on %s", r.Method, r.URL.Path), nowFn())
	}
}
