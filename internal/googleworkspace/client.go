package googleworkspace

import (
	"context"
	"fmt"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// MetadataResult contains dynamically discovered buildings and rooms for a campus.
type MetadataResult struct {
	Buildings []domain.Building
	Rooms     []domain.Room
}

// WorkspaceClient isolates all Google Workspace (Admin SDK + Calendar API) calls
// behind a clean domain-typed boundary.
type WorkspaceClient interface {
	FetchMetadata(ctx context.Context) (MetadataResult, error)
	FetchEventsForRooms(ctx context.Context, rooms []domain.Room, from, to time.Time) (map[string][]domain.Event, error)
	FetchRoomEvents(ctx context.Context, room domain.Room, from, to time.Time) ([]domain.Event, error)
}

// NewClient constructs the appropriate WorkspaceClient for wsCfg.ProviderMode:
//   - "fake": deterministic in-memory fixtures (offline dev & CI)
//   - "hybrid": fake room discovery mapped to real Google Calendar IDs + live Calendar API
//   - "google": live Google Admin SDK + live Google Calendar API
func NewClient(ctx context.Context, wsCfg domain.WorkspaceConfig, hybridCalendars map[string]string) (WorkspaceClient, error) {
	switch wsCfg.ProviderMode {
	case "", "fake":
		return NewFakeClient(), nil
	case "hybrid":
		googleClient, err := NewGoogleClient(ctx, wsCfg, false)
		if err != nil {
			return nil, fmt.Errorf("init hybrid google calendar client: %w", err)
		}
		return NewHybridClient(NewFakeClient(), googleClient, hybridCalendars), nil
	case "google":
		googleClient, err := NewGoogleClient(ctx, wsCfg, true)
		if err != nil {
			return nil, fmt.Errorf("init google workspace client: %w", err)
		}
		return googleClient, nil
	default:
		return nil, fmt.Errorf("unsupported google provider mode %q", wsCfg.ProviderMode)
	}
}
