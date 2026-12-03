//go:build integration_google

package googleworkspace

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// TestLiveGoogleCalendarSmoke runs only when explicitly invoked with:
//
//	GOOGLE_APPLICATION_CREDENTIALS=/path/to/sa.json \
//	GOOGLE_TEST_CALENDAR_ID=your-shared-cal@group.calendar.google.com \
//	go test -tags=integration_google -v ./internal/googleworkspace -run TestLiveGoogleCalendarSmoke
func TestLiveGoogleCalendarSmoke(t *testing.T) {
	credPath := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")
	calID := os.Getenv("GOOGLE_TEST_CALENDAR_ID")
	if credPath == "" || calID == "" {
		t.Skip("set GOOGLE_APPLICATION_CREDENTIALS and GOOGLE_TEST_CALENDAR_ID to run live Google Calendar smoke test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	client, err := NewGoogleClient(ctx, domain.WorkspaceConfig{
		CredentialsRef: credPath,
	}, false)
	if err != nil {
		t.Fatalf("NewGoogleClient: %v", err)
	}

	now := time.Now().UTC()
	events, err := client.FetchRoomEvents(
		ctx,
		domain.Room{Code: "SMOKE-ROOM", ResourceEmail: calID},
		now.Add(-24*time.Hour),
		now.Add(7*24*time.Hour),
	)
	if err != nil {
		t.Fatalf("FetchRoomEvents: %v", err)
	}
	// Never log event titles or organizer PII.
	t.Logf("live Google Calendar smoke test succeeded: fetched %d events", len(events))
}
