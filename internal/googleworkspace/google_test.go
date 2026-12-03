package googleworkspace

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/option"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newMockGoogleClient(t *testing.T, handler http.HandlerFunc) *GoogleClient {
	t.Helper()
	httpClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			handler(rec, req)
			return rec.Result(), nil
		}),
	}

	client, err := newGoogleClientWithOptions(
		context.Background(),
		"my_customer",
		true,
		option.WithEndpoint("https://mock.googleapis.local"),
		option.WithHTTPClient(httpClient),
		option.WithoutAuthentication(),
	)
	if err != nil {
		t.Fatalf("new mock google client: %v", err)
	}
	client.retryBackoff = 5 * time.Millisecond
	return client
}

func TestGoogleClient_FetchMetadata_Pagination(t *testing.T) {
	client := newMockGoogleClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		pageToken := r.URL.Query().Get("pageToken")

		switch {
		case strings.Contains(r.URL.Path, "/resources/buildings"):
			if pageToken == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"nextPageToken": "b-page-2",
					"buildings": []map[string]any{
						{"buildingId": "BAT-A", "buildingName": "Bâtiment A", "floorNames": []string{"RDC", "1"}},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"buildings": []map[string]any{
					{"buildingId": "BAT-B", "buildingName": "Bâtiment B", "floorNames": []string{"RDC"}},
				},
			})
		case strings.Contains(r.URL.Path, "/resources/calendars"):
			if pageToken == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"nextPageToken": "r-page-2",
					"items": []map[string]any{
						{
							"resourceId":    "AMPHI-A",
							"resourceName":  "Amphithéâtre A",
							"resourceEmail": "amphi-a@school.edu",
							"buildingId":    "BAT-A",
							"floorName":     "1",
							"capacity":      150,
							"resourceType":  "Cours magistral",
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"resourceId":       "99887766",
						"resourceName":     "Salle B1",
						"resourceEmail":    "salle-b1@school.edu",
						"buildingId":       "BAT-B",
						"floorName":        "RDC",
						"capacity":         25,
						"resourceCategory": "CONFERENCE_ROOM",
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	})

	meta, err := client.FetchMetadata(context.Background())
	if err != nil {
		t.Fatalf("FetchMetadata: %v", err)
	}
	if len(meta.Buildings) != 2 {
		t.Fatalf("got %d buildings, want 2", len(meta.Buildings))
	}
	if len(meta.Rooms) != 2 {
		t.Fatalf("got %d rooms, want 2", len(meta.Rooms))
	}
	if meta.Rooms[0].Code != "AMPHI-A" || meta.Rooms[1].Code != "SALLE-B1" {
		t.Errorf("unexpected room codes: %q, %q", meta.Rooms[0].Code, meta.Rooms[1].Code)
	}
}

func TestGoogleClient_FetchEventsForRooms_RetryAndBoundedConcurrency(t *testing.T) {
	var inFlight atomic.Int32
	var maxSeen atomic.Int32
	var retryHits atomic.Int32

	client := newMockGoogleClient(t, func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxSeen.Load()
			if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer inFlight.Add(-1)

		// Verify partial-response fields projection is sent.
		if !strings.Contains(r.URL.Query().Get("fields"), "organizer(displayName)") {
			t.Errorf("missing fields projection: %s", r.URL.RawQuery)
		}

		// Simulate transient 429 on first request to prove retry succeeds.
		if retryHits.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"message":"rate limit"}}`))
			return
		}

		time.Sleep(15 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				{
					"id":      "ev-1",
					"summary": "Cours Architecture",
					"status":  "confirmed",
					"start":   map[string]string{"dateTime": "2025-01-23T14:00:00Z"},
					"end":     map[string]string{"dateTime": "2025-01-23T16:00:00Z"},
					"organizer": map[string]string{
						"displayName": "M. Dupont",
					},
				},
			},
		})
	})

	rooms := make([]domain.Room, 12)
	for i := range rooms {
		rooms[i] = domain.Room{
			Code:          "ROOM-" + string(rune('A'+i)),
			ResourceEmail: "room-" + string(rune('a'+i)) + "@school.edu",
		}
	}

	from := time.Date(2025, 1, 23, 0, 0, 0, 0, time.UTC)
	to := from.Add(24 * time.Hour)

	events, err := client.FetchEventsForRooms(context.Background(), rooms, from, to)
	if err != nil {
		t.Fatalf("FetchEventsForRooms: %v", err)
	}
	if len(events) != len(rooms) {
		t.Fatalf("got events for %d rooms, want %d", len(events), len(rooms))
	}
	if got := maxSeen.Load(); got > maxConcurrentCalendarCalls {
		t.Errorf("max concurrent calls = %d, exceeded limit %d", got, maxConcurrentCalendarCalls)
	}
}

func TestGoogleClient_FetchRoomEvents_NoRetryOn404(t *testing.T) {
	var attempts atomic.Int32
	client := newMockGoogleClient(t, func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":404,"message":"not found"}}`))
	})

	_, err := client.FetchRoomEvents(
		context.Background(),
		domain.Room{Code: "MISSING", ResourceEmail: "missing@school.edu"},
		time.Now().UTC(),
		time.Now().UTC().Add(time.Hour),
	)
	if err == nil {
		t.Fatal("expected 404 error, got nil")
	}
	if attempts.Load() != 1 {
		t.Errorf("attempts = %d, want 1 (404 must not be retried)", attempts.Load())
	}
}

func TestHybridClient_MapsOnlyConfiguredRealCalendars(t *testing.T) {
	var queriedCalendars []string
	mockGoogle := newMockGoogleClient(t, func(w http.ResponseWriter, r *http.Request) {
		queriedCalendars = append(queriedCalendars, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				{
					"id":      "live-ev-1",
					"summary": "Live Test Event",
					"status":  "confirmed",
					"start":   map[string]string{"dateTime": "2025-01-23T10:00:00Z"},
					"end":     map[string]string{"dateTime": "2025-01-23T11:00:00Z"},
				},
			},
		})
	})

	hybrid := NewHybridClient(NewFakeClient(), mockGoogle, map[string]string{
		"AMPHI-A": "real-cal-id@group.calendar.google.com",
	})

	meta, err := hybrid.FetchMetadata(context.Background())
	if err != nil {
		t.Fatalf("FetchMetadata: %v", err)
	}
	if meta.Rooms[0].ResourceEmail != "real-cal-id@group.calendar.google.com" {
		t.Errorf("AMPHI-A ResourceEmail = %q, want mapped real calendar ID", meta.Rooms[0].ResourceEmail)
	}

	from := time.Date(2025, 1, 23, 0, 0, 0, 0, time.UTC)
	events, err := hybrid.FetchEventsForRooms(context.Background(), meta.Rooms, from, from.Add(24*time.Hour))
	if err != nil {
		t.Fatalf("FetchEventsForRooms: %v", err)
	}
	if len(queriedCalendars) != 1 {
		t.Fatalf("queried %d calendars, want 1 (unmapped fake rooms must not cause 404s)", len(queriedCalendars))
	}
	if len(events["AMPHI-A"]) != 1 || events["AMPHI-A"][0].ID != "live-ev-1" {
		t.Errorf("unexpected AMPHI-A events: %#v", events["AMPHI-A"])
	}
	if len(events["LAB-INFO-1"]) != 0 {
		t.Errorf("expected empty slice for unmapped LAB-INFO-1, got %d", len(events["LAB-INFO-1"]))
	}
}
