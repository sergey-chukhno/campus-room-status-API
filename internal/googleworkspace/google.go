package googleworkspace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2/google"
	"golang.org/x/sync/errgroup"
	admin "google.golang.org/api/admin/directory/v1"
	calendar "google.golang.org/api/calendar/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

const (
	maxConcurrentCalendarCalls = 5
	defaultRequestTimeout      = 10 * time.Second
	defaultMaxRetryAttempts    = 3
	defaultRetryBaseBackoff    = 250 * time.Millisecond
	calendarEventFields        = "items(id,summary,start,end,organizer(displayName),status),nextPageToken"
)

// GoogleClient implements WorkspaceClient against the real Google Admin SDK
// Directory API v1 and Google Calendar API v3.
type GoogleClient struct {
	adminSvc       *admin.Service
	calendarSvc    *calendar.Service
	customerID     string
	maxWorkers     int
	requestTimeout time.Duration
	maxRetries     int
	retryBackoff   time.Duration
}

// NewGoogleClient constructs a GoogleClient authenticated with a Service Account JSON key.
// When enableAdminSDK is false (e.g. hybrid mode), only Calendar API is initialized.
func NewGoogleClient(ctx context.Context, wsCfg domain.WorkspaceConfig, enableAdminSDK bool) (*GoogleClient, error) {
	credPath := resolveCredentialsPath(wsCfg.CredentialsRef)
	if credPath == "" {
		return nil, errors.New("google credentials_ref is empty")
	}

	rawJSON, err := os.ReadFile(filepath.Clean(credPath)) // #nosec G304 -- operator-configured GOOGLE_APPLICATION_CREDENTIALS path, never user HTTP input
	if err != nil {
		return nil, fmt.Errorf("read google service account credentials file: %w", err)
	}

	scopes := []string{calendar.CalendarReadonlyScope}
	if enableAdminSDK {
		scopes = append(scopes, admin.AdminDirectoryResourceCalendarReadonlyScope)
	}

	jwtCfg, err := google.JWTConfigFromJSON(rawJSON, scopes...)
	if err != nil {
		return nil, fmt.Errorf("parse google service account json: %w", err)
	}
	if subject := strings.TrimSpace(wsCfg.DelegatedAdminEmail); subject != "" {
		jwtCfg.Subject = subject
	}

	httpClient := jwtCfg.Client(ctx)
	httpClient.Timeout = defaultRequestTimeout

	return newGoogleClientWithOptions(ctx, wsCfg.CustomerID, enableAdminSDK, option.WithHTTPClient(httpClient))
}

func newGoogleClientWithOptions(ctx context.Context, customerID string, enableAdminSDK bool, opts ...option.ClientOption) (*GoogleClient, error) {
	if strings.TrimSpace(customerID) == "" {
		customerID = "my_customer"
	}

	calSvc, err := calendar.NewService(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create google calendar service: %w", err)
	}

	var adminSvc *admin.Service
	if enableAdminSDK {
		adminSvc, err = admin.NewService(ctx, opts...)
		if err != nil {
			return nil, fmt.Errorf("create google admin directory service: %w", err)
		}
	}

	return &GoogleClient{
		adminSvc:       adminSvc,
		calendarSvc:    calSvc,
		customerID:     customerID,
		maxWorkers:     maxConcurrentCalendarCalls,
		requestTimeout: defaultRequestTimeout,
		maxRetries:     defaultMaxRetryAttempts,
		retryBackoff:   defaultRetryBaseBackoff,
	}, nil
}

// FetchMetadata dynamically discovers buildings and room resources via Google Admin SDK
// with full pagination across nextPageToken.
func (g *GoogleClient) FetchMetadata(ctx context.Context) (MetadataResult, error) {
	if g.adminSvc == nil {
		return MetadataResult{}, errors.New("google admin sdk is not enabled on this client")
	}

	buildings, err := g.listBuildings(ctx)
	if err != nil {
		return MetadataResult{}, fmt.Errorf("fetch google buildings: %w", err)
	}

	buildingNames := make(map[string]string, len(buildings))
	for _, b := range buildings {
		buildingNames[b.ID] = b.Name
	}

	rooms, err := g.listRooms(ctx, buildingNames)
	if err != nil {
		return MetadataResult{}, fmt.Errorf("fetch google room resources: %w", err)
	}

	return MetadataResult{
		Buildings: buildings,
		Rooms:     rooms,
	}, nil
}

// FetchEventsForRooms fetches calendar events for all rooms using a bounded worker pool
// of at most 5 concurrent goroutines. Returns an error if any room fails so callers never
// overwrite valid cache snapshots with partial data.
func (g *GoogleClient) FetchEventsForRooms(ctx context.Context, rooms []domain.Room, from, to time.Time) (map[string][]domain.Event, error) {
	eg, egCtx := errgroup.WithContext(ctx)
	eg.SetLimit(g.maxWorkers)

	var mu sync.Mutex
	eventsByRoom := make(map[string][]domain.Event, len(rooms))

	for _, room := range rooms {
		room := room
		eg.Go(func() error {
			events, err := g.FetchRoomEvents(egCtx, room, from, to)
			if err != nil {
				return fmt.Errorf("fetch events for room %s: %w", room.Code, err)
			}
			mu.Lock()
			eventsByRoom[room.Code] = events
			mu.Unlock()
			return nil
		})
	}

	if err := eg.Wait(); err != nil {
		return nil, err
	}
	return eventsByRoom, nil
}

// FetchRoomEvents fetches all single-instance events for one room calendar in [from, to).
func (g *GoogleClient) FetchRoomEvents(ctx context.Context, room domain.Room, from, to time.Time) ([]domain.Event, error) {
	if strings.TrimSpace(room.ResourceEmail) == "" {
		return nil, fmt.Errorf("room %s has empty resource_email", room.Code)
	}

	events := make([]domain.Event, 0)
	pageToken := ""

	for {
		var resp *calendar.Events
		err := g.withRetry(ctx, func(reqCtx context.Context) error {
			call := g.calendarSvc.Events.List(room.ResourceEmail).
				Context(reqCtx).
				SingleEvents(true).
				OrderBy("startTime").
				TimeMin(from.UTC().Format(time.RFC3339)).
				TimeMax(to.UTC().Format(time.RFC3339)).
				Fields(googleapi.Field(calendarEventFields))
			if pageToken != "" {
				call = call.PageToken(pageToken)
			}
			var callErr error
			resp, callErr = call.Do()
			return callErr
		})
		if err != nil {
			return nil, err
		}

		for _, item := range resp.Items {
			if mapped, ok := MapCalendarEvent(item); ok {
				events = append(events, mapped)
			}
		}

		if resp.NextPageToken == "" {
			break
		}
		pageToken = resp.NextPageToken
	}

	return events, nil
}

func (g *GoogleClient) listBuildings(ctx context.Context) ([]domain.Building, error) {
	buildings := make([]domain.Building, 0)
	pageToken := ""

	for {
		var resp *admin.Buildings
		err := g.withRetry(ctx, func(reqCtx context.Context) error {
			call := g.adminSvc.Resources.Buildings.List(g.customerID).Context(reqCtx)
			if pageToken != "" {
				call = call.PageToken(pageToken)
			}
			var callErr error
			resp, callErr = call.Do()
			return callErr
		})
		if err != nil {
			return nil, err
		}

		for _, item := range resp.Buildings {
			buildings = append(buildings, MapBuilding(item))
		}

		if resp.NextPageToken == "" {
			break
		}
		pageToken = resp.NextPageToken
	}

	return buildings, nil
}

func (g *GoogleClient) listRooms(ctx context.Context, buildingNames map[string]string) ([]domain.Room, error) {
	rooms := make([]domain.Room, 0)
	pageToken := ""

	for {
		var resp *admin.CalendarResources
		err := g.withRetry(ctx, func(reqCtx context.Context) error {
			call := g.adminSvc.Resources.Calendars.List(g.customerID).Context(reqCtx)
			if pageToken != "" {
				call = call.PageToken(pageToken)
			}
			var callErr error
			resp, callErr = call.Do()
			return callErr
		})
		if err != nil {
			return nil, err
		}

		for _, item := range resp.Items {
			rooms = append(rooms, MapCalendarResource(item, buildingNames))
		}

		if resp.NextPageToken == "" {
			break
		}
		pageToken = resp.NextPageToken
	}

	return rooms, nil
}

func (g *GoogleClient) withRetry(ctx context.Context, fn func(reqCtx context.Context) error) error {
	var lastErr error
	for attempt := 0; attempt < g.maxRetries; attempt++ {
		if attempt > 0 {
			wait := g.retryBackoff * time.Duration(1<<(attempt-1))
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}

		reqCtx, cancel := context.WithTimeout(ctx, g.requestTimeout)
		err := fn(reqCtx)
		cancel()

		if err == nil {
			return nil
		}
		lastErr = err
		if !isRetryableGoogleError(err) {
			return err
		}
	}
	return lastErr
}

func isRetryableGoogleError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var apiErr *googleapi.Error
	if errors.As(err, &apiErr) {
		return apiErr.Code == http.StatusTooManyRequests || apiErr.Code >= http.StatusInternalServerError
	}
	return true
}

func resolveCredentialsPath(ref string) string {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return ""
	}
	if fromEnv := strings.TrimSpace(os.Getenv(trimmed)); fromEnv != "" {
		return fromEnv
	}
	return trimmed
}

// HybridClient pairs fake/static Admin SDK room discovery with the real Google Calendar API.
// Only rooms explicitly mapped in calendarIDsByRoomCode are queried against Google Calendar,
// preventing 404 mismatches between fake room emails and real shared calendars.
type HybridClient struct {
	discovery             WorkspaceClient
	calendar              WorkspaceClient
	calendarIDsByRoomCode map[string]string
}

// NewHybridClient creates a HybridClient mapping fake room codes to real Google Calendar IDs.
func NewHybridClient(discovery, calendarClient WorkspaceClient, calendarIDsByRoomCode map[string]string) *HybridClient {
	copied := make(map[string]string, len(calendarIDsByRoomCode))
	for k, v := range calendarIDsByRoomCode {
		copied[k] = v
	}
	return &HybridClient{
		discovery:             discovery,
		calendar:              calendarClient,
		calendarIDsByRoomCode: copied,
	}
}

func (h *HybridClient) FetchMetadata(ctx context.Context) (MetadataResult, error) {
	meta, err := h.discovery.FetchMetadata(ctx)
	if err != nil {
		return MetadataResult{}, err
	}
	for i := range meta.Rooms {
		if realCalID, ok := h.calendarIDsByRoomCode[meta.Rooms[i].Code]; ok && realCalID != "" {
			meta.Rooms[i].ResourceEmail = realCalID
		}
	}
	return meta, nil
}

func (h *HybridClient) FetchEventsForRooms(ctx context.Context, rooms []domain.Room, from, to time.Time) (map[string][]domain.Event, error) {
	mappedRooms := make([]domain.Room, 0, len(rooms))
	result := make(map[string][]domain.Event, len(rooms))

	for _, r := range rooms {
		if realCalID, ok := h.calendarIDsByRoomCode[r.Code]; ok && realCalID != "" {
			r.ResourceEmail = realCalID
			mappedRooms = append(mappedRooms, r)
		} else {
			result[r.Code] = []domain.Event{}
		}
	}

	if len(mappedRooms) == 0 {
		return result, nil
	}

	liveEvents, err := h.calendar.FetchEventsForRooms(ctx, mappedRooms, from, to)
	if err != nil {
		return nil, err
	}
	for code, evs := range liveEvents {
		result[code] = evs
	}
	return result, nil
}

func (h *HybridClient) FetchRoomEvents(ctx context.Context, room domain.Room, from, to time.Time) ([]domain.Event, error) {
	realCalID, ok := h.calendarIDsByRoomCode[room.Code]
	if !ok || realCalID == "" {
		return []domain.Event{}, nil
	}
	room.ResourceEmail = realCalID
	return h.calendar.FetchRoomEvents(ctx, room, from, to)
}
