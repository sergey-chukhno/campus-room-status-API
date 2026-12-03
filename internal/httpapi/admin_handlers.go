package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/sergey-chukhno/campus-room-status-API/internal/closure"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/room"
)

// OverrideStore defines persistence operations for optional admin metadata overrides.
type OverrideStore interface {
	Upsert(ctx context.Context, o domain.MetadataOverride) (domain.MetadataOverride, error)
	ListByCampus(ctx context.Context, campusID string) ([]domain.MetadataOverride, error)
	Delete(ctx context.Context, campusID, id string) error
}

// MetadataRefresher triggers an asynchronous metadata refresh for a campus after override mutations.
type MetadataRefresher interface {
	TriggerMetadataRefresh(campusID string)
}

type availableRoomDTO struct {
	Code     string         `json:"code"`
	Name     string         `json:"name"`
	Building buildingRefDTO `json:"building"`
	Floor    string         `json:"floor"`
	Capacity int            `json:"capacity"`
	Type     string         `json:"type"`
}

type findAvailableResponse struct {
	Timestamp string             `json:"timestamp"`
	Period    schedulePeriodDTO  `json:"period"`
	Count     int                `json:"count"`
	Rooms     []availableRoomDTO `json:"rooms"`
}

type alternativeDTO struct {
	Room         availableRoomDTO `json:"room"`
	Score        int              `json:"score"`
	MatchReasons []string         `json:"match_reasons"`
}

type alternativesResponse struct {
	Timestamp    string           `json:"timestamp"`
	TargetRoom   string           `json:"target_room"`
	Count        int              `json:"count"`
	Alternatives []alternativeDTO `json:"alternatives"`
}

type createClosureRequest struct {
	ScopeType  string `json:"scope_type"`
	TargetCode string `json:"target_code"`
	StartsAt   string `json:"starts_at"`
	EndsAt     string `json:"ends_at"`
	Reason     string `json:"reason"`
	CreatedBy  string `json:"created_by"`
}

type closureDTO struct {
	ID         string `json:"id"`
	ScopeType  string `json:"scope_type"`
	TargetCode string `json:"target_code"`
	StartsAt   string `json:"starts_at"`
	EndsAt     string `json:"ends_at"`
	Reason     string `json:"reason"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  string `json:"created_at"`
}

type closuresListResponse struct {
	Timestamp string       `json:"timestamp"`
	Count     int          `json:"count"`
	Closures  []closureDTO `json:"closures"`
}

type upsertOverrideRequest struct {
	EntityType           string   `json:"entity_type"`
	ExternalKey          string   `json:"external_key"`
	CodeOverride         *string  `json:"code_override"`
	NameOverride         *string  `json:"name_override"`
	AddressOverride      *string  `json:"address_override"`
	FloorsOverride       []string `json:"floors_override"`
	BuildingCodeOverride *string  `json:"building_code_override"`
	FloorOverride        *string  `json:"floor_override"`
	TypeOverride         *string  `json:"type_override"`
}

type overrideDTO struct {
	ID                   string   `json:"id"`
	EntityType           string   `json:"entity_type"`
	ExternalKey          string   `json:"external_key"`
	CodeOverride         *string  `json:"code_override,omitempty"`
	NameOverride         *string  `json:"name_override,omitempty"`
	AddressOverride      *string  `json:"address_override,omitempty"`
	FloorsOverride       []string `json:"floors_override,omitempty"`
	BuildingCodeOverride *string  `json:"building_code_override,omitempty"`
	FloorOverride        *string  `json:"floor_override,omitempty"`
	TypeOverride         *string  `json:"type_override,omitempty"`
	UpdatedAt            string   `json:"updated_at"`
}

type overridesListResponse struct {
	Timestamp string        `json:"timestamp"`
	Count     int           `json:"count"`
	Overrides []overrideDTO `json:"overrides"`
}

func (h *handlers) findAvailableRooms(w http.ResponseWriter, r *http.Request) {
	campus, _ := campusFromContext(r.Context())
	q := r.URL.Query()

	req := room.SearchRequest{
		Date:     strings.TrimSpace(q.Get("date")),
		Start:    strings.TrimSpace(q.Get("start")),
		Duration: strings.TrimSpace(q.Get("duration")),
		Type:     strings.TrimSpace(q.Get("type")),
		Building: strings.TrimSpace(q.Get("building")),
	}
	if rawMin := strings.TrimSpace(q.Get("capacity_min")); rawMin != "" {
		v, err := strconv.Atoi(rawMin)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "capacity_min must be a valid integer", h.nowFn())
			return
		}
		req.CapacityMin = &v
	}

	rooms, from, to, err := h.rooms.FindAvailable(r.Context(), campus, req)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	dtos := make([]availableRoomDTO, 0, len(rooms))
	for _, rm := range rooms {
		dtos = append(dtos, toAvailableRoomDTO(rm))
	}

	writeJSON(w, http.StatusOK, findAvailableResponse{
		Timestamp: h.nowFn().UTC().Format(time.RFC3339),
		Period: schedulePeriodDTO{
			Start: from.UTC().Format(time.RFC3339),
			End:   to.UTC().Format(time.RFC3339),
		},
		Count: len(dtos),
		Rooms: dtos,
	})
}

func (h *handlers) suggestAlternatives(w http.ResponseWriter, r *http.Request) {
	campus, _ := campusFromContext(r.Context())
	code := strings.TrimSpace(chi.URLParam(r, "code"))
	if code == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "room code is required", h.nowFn())
		return
	}

	limit := 5
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		v, err := strconv.Atoi(rawLimit)
		if err != nil || v < 1 {
			writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "limit must be a positive integer", h.nowFn())
			return
		}
		limit = v
	}

	target, suggestions, err := h.rooms.SuggestAlternatives(r.Context(), campus, code, limit)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	alts := make([]alternativeDTO, 0, len(suggestions))
	for _, s := range suggestions {
		alts = append(alts, alternativeDTO{
			Room:         toAvailableRoomDTO(s.Room),
			Score:        s.Score,
			MatchReasons: s.MatchReasons,
		})
	}

	writeJSON(w, http.StatusOK, alternativesResponse{
		Timestamp:    h.nowFn().UTC().Format(time.RFC3339),
		TargetRoom:   target.Code,
		Count:        len(alts),
		Alternatives: alts,
	})
}

func (h *handlers) createClosure(w http.ResponseWriter, r *http.Request) {
	if h.closures == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Closure management is not configured", h.nowFn())
		return
	}
	campus, _ := campusFromContext(r.Context())

	var req createClosureRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Request body must be valid JSON", h.nowFn())
		return
	}

	startsAt, err := time.Parse(time.RFC3339, strings.TrimSpace(req.StartsAt))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "starts_at must be a valid RFC3339 timestamp", h.nowFn())
		return
	}
	endsAt, err := time.Parse(time.RFC3339, strings.TrimSpace(req.EndsAt))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "ends_at must be a valid RFC3339 timestamp", h.nowFn())
		return
	}

	created, err := h.closures.Create(r.Context(), campus.ID, closure.CreateInput{
		ScopeType:  domain.ClosureScope(req.ScopeType),
		TargetCode: req.TargetCode,
		StartsAt:   startsAt,
		EndsAt:     endsAt,
		Reason:     req.Reason,
		CreatedBy:  req.CreatedBy,
	})
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	writeJSON(w, http.StatusCreated, toClosureDTO(created))
}

func (h *handlers) listClosures(w http.ResponseWriter, r *http.Request) {
	if h.closures == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Closure management is not configured", h.nowFn())
		return
	}
	campus, _ := campusFromContext(r.Context())

	items, err := h.closures.List(r.Context(), campus.ID)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	dtos := make([]closureDTO, 0, len(items))
	for _, c := range items {
		dtos = append(dtos, toClosureDTO(c))
	}

	writeJSON(w, http.StatusOK, closuresListResponse{
		Timestamp: h.nowFn().UTC().Format(time.RFC3339),
		Count:     len(dtos),
		Closures:  dtos,
	})
}

func (h *handlers) deleteClosure(w http.ResponseWriter, r *http.Request) {
	if h.closures == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Closure management is not configured", h.nowFn())
		return
	}
	campus, _ := campusFromContext(r.Context())
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "closure id is required", h.nowFn())
		return
	}

	if err := h.closures.Delete(r.Context(), campus.ID, id); err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) upsertOverride(w http.ResponseWriter, r *http.Request) {
	if h.overrides == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Metadata override management is not configured", h.nowFn())
		return
	}
	campus, _ := campusFromContext(r.Context())

	var req upsertOverrideRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_JSON", "Request body must be valid JSON", h.nowFn())
		return
	}

	entityType := domain.OverrideEntityType(strings.ToLower(strings.TrimSpace(req.EntityType)))
	if entityType != domain.OverrideEntityBuilding && entityType != domain.OverrideEntityRoom {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "entity_type must be building or room", h.nowFn())
		return
	}
	extKey := strings.TrimSpace(req.ExternalKey)
	if extKey == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "external_key is required", h.nowFn())
		return
	}

	saved, err := h.overrides.Upsert(r.Context(), domain.MetadataOverride{
		CampusID:             campus.ID,
		EntityType:           entityType,
		ExternalKey:          extKey,
		CodeOverride:         req.CodeOverride,
		NameOverride:         req.NameOverride,
		AddressOverride:      req.AddressOverride,
		FloorsOverride:       req.FloorsOverride,
		BuildingCodeOverride: req.BuildingCodeOverride,
		FloorOverride:        req.FloorOverride,
		TypeOverride:         req.TypeOverride,
	})
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	if h.refresher != nil {
		h.refresher.TriggerMetadataRefresh(campus.ID)
	}
	writeJSON(w, http.StatusOK, toOverrideDTO(saved))
}

func (h *handlers) listOverrides(w http.ResponseWriter, r *http.Request) {
	if h.overrides == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Metadata override management is not configured", h.nowFn())
		return
	}
	campus, _ := campusFromContext(r.Context())

	items, err := h.overrides.ListByCampus(r.Context(), campus.ID)
	if err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	dtos := make([]overrideDTO, 0, len(items))
	for _, o := range items {
		dtos = append(dtos, toOverrideDTO(o))
	}

	writeJSON(w, http.StatusOK, overridesListResponse{
		Timestamp: h.nowFn().UTC().Format(time.RFC3339),
		Count:     len(dtos),
		Overrides: dtos,
	})
}

func (h *handlers) deleteOverride(w http.ResponseWriter, r *http.Request) {
	if h.overrides == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Metadata override management is not configured", h.nowFn())
		return
	}
	campus, _ := campusFromContext(r.Context())
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", "override id is required", h.nowFn())
		return
	}

	if err := h.overrides.Delete(r.Context(), campus.ID, id); err != nil {
		writeDomainError(w, err, h.nowFn())
		return
	}

	if h.refresher != nil {
		h.refresher.TriggerMetadataRefresh(campus.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}

func toAvailableRoomDTO(r domain.Room) availableRoomDTO {
	return availableRoomDTO{
		Code: r.Code,
		Name: r.Name,
		Building: buildingRefDTO{
			ID:   r.Building.ID,
			Name: r.Building.Name,
		},
		Floor:    r.Floor,
		Capacity: r.Capacity,
		Type:     r.Type,
	}
}

func toClosureDTO(c domain.Closure) closureDTO {
	return closureDTO{
		ID:         c.ID,
		ScopeType:  string(c.ScopeType),
		TargetCode: c.TargetCode,
		StartsAt:   c.StartsAt.UTC().Format(time.RFC3339),
		EndsAt:     c.EndsAt.UTC().Format(time.RFC3339),
		Reason:     c.Reason,
		CreatedBy:  c.CreatedBy,
		CreatedAt:  c.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func toOverrideDTO(o domain.MetadataOverride) overrideDTO {
	return overrideDTO{
		ID:                   o.ID,
		EntityType:           string(o.EntityType),
		ExternalKey:          o.ExternalKey,
		CodeOverride:         o.CodeOverride,
		NameOverride:         o.NameOverride,
		AddressOverride:      o.AddressOverride,
		FloorsOverride:       o.FloorsOverride,
		BuildingCodeOverride: o.BuildingCodeOverride,
		FloorOverride:        o.FloorOverride,
		TypeOverride:         o.TypeOverride,
		UpdatedAt:            o.UpdatedAt.UTC().Format(time.RFC3339),
	}
}
