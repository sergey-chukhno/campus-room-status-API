package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/realtime"
)

const defaultSSEHeartbeat = 25 * time.Second

func (h *handlers) streamEvents(w http.ResponseWriter, r *http.Request) {
	if h.events == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Real-time event stream is not configured", h.nowFn())
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "Streaming is not supported by this connection", h.nowFn())
		return
	}

	// Clear the server-wide WriteTimeout (30s) for this long-lived SSE stream
	// while keeping the 30s protection active for normal REST endpoints.
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	campus, _ := campusFromContext(r.Context())
	q := r.URL.Query()
	filter := realtime.Filter{
		CampusID:     campus.ID,
		BuildingCode: strings.TrimSpace(q.Get("building")),
		RoomCode:     strings.TrimSpace(q.Get("room")),
	}

	ch, unsub := h.events.Subscribe(filter)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Send initial connected frame so clients immediately confirm stream readiness.
	connectedPayload, _ := json.Marshal(map[string]string{
		"campus":    campus.Slug,
		"timestamp": h.nowFn().UTC().Format(time.RFC3339),
	})
	_, _ = fmt.Fprintf(w, "event: connected\ndata: %s\n\n", connectedPayload)
	flusher.Flush()

	heartbeat := h.sseHeartbeat
	if heartbeat <= 0 {
		heartbeat = defaultSSEHeartbeat
	}
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprintf(w, ": heartbeat %s\n\n", h.nowFn().UTC().Format(time.RFC3339))
			flusher.Flush()
		case evt, open := <-ch:
			if !open {
				return
			}
			payload, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", evt.ID, evt.Type, payload)
			flusher.Flush()
		}
	}
}
