package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/realtime"
)

// syncRecorder is a thread-safe httptest.ResponseRecorder for testing SSE streaming without TCP sockets.
type syncRecorder struct {
	mu       sync.Mutex
	code     int
	header   http.Header
	body     bytes.Buffer
	flushedN int
}

func newSyncRecorder() *syncRecorder {
	return &syncRecorder{
		code:   http.StatusOK,
		header: make(http.Header),
	}
}

func (s *syncRecorder) Header() http.Header { return s.header }

func (s *syncRecorder) WriteHeader(code int) {
	s.mu.Lock()
	s.code = code
	s.mu.Unlock()
}

func (s *syncRecorder) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.body.Write(p)
}

func (s *syncRecorder) Flush() {
	s.mu.Lock()
	s.flushedN++
	s.mu.Unlock()
}

func (s *syncRecorder) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.body.String()
}

func TestSSEStream_ConnectedEventHeartbeatAndDisconnect(t *testing.T) {
	now := time.Date(2026, 12, 8, 8, 0, 0, 0, time.UTC)
	campus := domain.Campus{ID: "c-1", Slug: "paris", Name: "Paris", Timezone: "Europe/Paris", IsDefault: true}
	broker := realtime.NewBroker()

	router := NewRouter(RouterOptions{
		Version:              "test",
		CampusResolver:       staticCampusResolver{def: campus, campuses: map[string]domain.Campus{"paris": campus}},
		EventBroker:          broker,
		SSEHeartbeatInterval: 40 * time.Millisecond,
		NowFn:                func() time.Time { return now },
	})

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/events/stream?building=BAT-A", nil).WithContext(ctx)
	rec := newSyncRecorder()

	done := make(chan struct{})
	go func() {
		router.ServeHTTP(rec, req)
		close(done)
	}()

	// Wait until subscriber is registered
	deadline := time.Now().Add(time.Second)
	for broker.SubscriberCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if broker.SubscriberCount() != 1 {
		t.Fatalf("expected 1 active SSE subscriber, got %d", broker.SubscriberCount())
	}

	// Publish one matching event (BAT-A) and one non-matching event (BAT-B)
	broker.Publish(realtime.Event{
		Type:         realtime.EventRoomStatusChanged,
		CampusID:     "c-1",
		CampusSlug:   "paris",
		BuildingCode: "BAT-A",
		RoomCode:     "AMPHI-A",
		Data: realtime.RoomStatusChangedData{
			RoomCode:       "AMPHI-A",
			BuildingCode:   "BAT-A",
			PreviousStatus: domain.StatusAvailable,
			CurrentStatus:  domain.StatusOccupied,
		},
	})
	broker.Publish(realtime.Event{
		Type:         realtime.EventRoomStatusChanged,
		CampusID:     "c-1",
		CampusSlug:   "paris",
		BuildingCode: "BAT-B",
		RoomCode:     "TD-02",
	})

	// Wait for at least one heartbeat tick
	time.Sleep(80 * time.Millisecond)

	// Cancel client context and verify clean handler exit + unsubscribe
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("SSE handler did not exit after client disconnect")
	}

	if broker.SubscriberCount() != 0 {
		t.Errorf("expected 0 subscribers after disconnect, got %d", broker.SubscriberCount())
	}

	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}

	out := rec.String()
	if !strings.Contains(out, "event: connected") {
		t.Errorf("SSE output missing initial connected event: %s", out)
	}
	if !strings.Contains(out, "event: room.status_changed") || !strings.Contains(out, "AMPHI-A") {
		t.Errorf("SSE output missing matching AMPHI-A event: %s", out)
	}
	if strings.Contains(out, "TD-02") {
		t.Errorf("SSE output leaked filtered-out BAT-B room TD-02: %s", out)
	}
	if !strings.Contains(out, ": heartbeat ") {
		t.Errorf("SSE output missing keepalive heartbeat: %s", out)
	}

	// Unconfigured EventBroker returns 503 SERVICE_UNAVAILABLE cleanly
	nilRouter := NewRouter(RouterOptions{
		Version:        "test",
		CampusResolver: staticCampusResolver{def: campus, campuses: map[string]domain.Campus{"paris": campus}},
		NowFn:          func() time.Time { return now },
	})
	rec503 := httptest.NewRecorder()
	nilRouter.ServeHTTP(rec503, httptest.NewRequest(http.MethodGet, "/api/v1/events/stream", nil))
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil broker status = %d, want 503", rec503.Code)
	}
}
