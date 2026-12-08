package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/analytics"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/room"
)

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Timestamp string `json:"timestamp"`
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, message string, now time.Time) {
	writeJSON(w, status, errorEnvelope{
		Error: errorBody{
			Code:      code,
			Message:   message,
			Timestamp: now.UTC().Format(time.RFC3339),
		},
	})
}

func writeDomainError(w http.ResponseWriter, err error, now time.Time) {
	switch {
	case errors.Is(err, domain.ErrCampusNotFound):
		writeError(w, http.StatusNotFound, "CAMPUS_NOT_FOUND", "The requested campus does not exist", now)
	case errors.Is(err, domain.ErrRoomNotFound):
		writeError(w, http.StatusNotFound, "ROOM_NOT_FOUND", "The requested room does not exist", now)
	case errors.Is(err, domain.ErrBuildingNotFound):
		writeError(w, http.StatusNotFound, "BUILDING_NOT_FOUND", "The requested building does not exist", now)
	case errors.Is(err, domain.ErrWebhookNotFound):
		writeError(w, http.StatusNotFound, "WEBHOOK_NOT_FOUND", "The requested webhook subscription does not exist", now)
	case errors.Is(err, room.ErrInvalidFilter), errors.Is(err, domain.ErrInvalidPeriod), errors.Is(err, analytics.ErrInvalidQuery), errors.Is(err, domain.ErrInvalidWebhook):
		writeError(w, http.StatusBadRequest, "INVALID_PARAMETERS", err.Error(), now)
	case errors.Is(err, domain.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid or missing admin API key", now)
	case errors.Is(err, domain.ErrClosureOverlap):
		writeError(w, http.StatusConflict, "CLOSURE_OVERLAP", "An overlapping administrative closure already exists for this target", now)
	case errors.Is(err, domain.ErrCacheNotReady):
		writeError(w, http.StatusServiceUnavailable, "GOOGLE_SERVICE_UNAVAILABLE", "Room availability data is temporarily unavailable", now)
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected internal error occurred", now)
	}
}
