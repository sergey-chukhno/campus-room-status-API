package syncer

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/googleworkspace"
)

const (
	defaultEventsWindowDays = 7
	defaultSyncTimeout      = 15 * time.Second
)

// OverrideProvider loads optional per-campus metadata overrides during metadata sync.
type OverrideProvider interface {
	ListByCampus(ctx context.Context, campusID string) ([]domain.MetadataOverride, error)
}

// OnEventsSyncedFunc is an optional hook invoked after a successful events snapshot swap
// so downstream modules (M4 analytics, M5 SSE/webhooks) can react without coupling syncer.
type OnEventsSyncedFunc func(
	ctx context.Context,
	campus domain.Campus,
	meta *cache.MetadataSnapshot,
	prevEvents, newEvents *cache.EventsSnapshot,
)

// Options configures a CampusSyncer.
type Options struct {
	Campus         domain.Campus
	WorkspaceCfg   domain.WorkspaceConfig
	Client         googleworkspace.WorkspaceClient
	Cache          *cache.CampusCache
	Overrides      OverrideProvider
	OnEventsSynced OnEventsSyncedFunc
	Logger         *slog.Logger
	WindowDays     int
	SyncTimeout    time.Duration
	NowFn          func() time.Time
}

// CampusSyncer coordinates startup synchronization, singleflight-deduplicated refreshes,
// stale-cache preservation, and non-overlapping background refresh loops for one campus.
type CampusSyncer struct {
	campus         domain.Campus
	loc            *time.Location
	wsCfg          domain.WorkspaceConfig
	client         googleworkspace.WorkspaceClient
	cache          *cache.CampusCache
	overrides      OverrideProvider
	onEventsSynced OnEventsSyncedFunc
	logger         *slog.Logger
	windowDays     int
	syncTimeout    time.Duration
	nowFn          func() time.Time

	sf singleflight.Group
}

// NewCampusSyncer creates a CampusSyncer for a single campus.
func NewCampusSyncer(opts Options) *CampusSyncer {
	loc, err := time.LoadLocation(opts.Campus.Timezone)
	if err != nil || loc == nil {
		loc = time.UTC
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	windowDays := opts.WindowDays
	if windowDays <= 0 {
		windowDays = defaultEventsWindowDays
	}
	syncTimeout := opts.SyncTimeout
	if syncTimeout <= 0 {
		syncTimeout = defaultSyncTimeout
	}
	nowFn := opts.NowFn
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	metaTTL := opts.WorkspaceCfg.MetadataTTL
	if metaTTL <= 0 {
		metaTTL = time.Hour
	}
	eventsTTL := opts.WorkspaceCfg.EventsTTL
	if eventsTTL <= 0 {
		eventsTTL = 2 * time.Minute
	}
	wsCfg := opts.WorkspaceCfg
	wsCfg.MetadataTTL = metaTTL
	wsCfg.EventsTTL = eventsTTL

	return &CampusSyncer{
		campus:         opts.Campus,
		loc:            loc,
		wsCfg:          wsCfg,
		client:         opts.Client,
		cache:          opts.Cache,
		overrides:      opts.Overrides,
		onEventsSynced: opts.OnEventsSynced,
		logger:         logger.With("campus_slug", opts.Campus.Slug),
		windowDays:     windowDays,
		syncTimeout:    syncTimeout,
		nowFn:          nowFn,
	}
}

// SyncInitial performs startup synchronization of metadata followed by events.
// Failure does not panic or wipe cached data; health flags reflect the failure honestly.
func (s *CampusSyncer) SyncInitial(ctx context.Context) error {
	if err := s.RefreshMetadata(ctx); err != nil {
		return fmt.Errorf("initial metadata sync: %w", err)
	}
	if err := s.RefreshEvents(ctx); err != nil {
		return fmt.Errorf("initial events sync: %w", err)
	}
	return nil
}

// RefreshMetadata fetches buildings and rooms via singleflight (preventing stampedes),
// overlays optional metadata_overrides, and atomically swaps MetadataSnapshot on success.
// On failure, the previous snapshot is preserved untouched and Admin health is marked down.
func (s *CampusSyncer) RefreshMetadata(ctx context.Context) error {
	_, err, _ := s.sf.Do("metadata", func() (any, error) {
		syncCtx, cancel := context.WithTimeout(ctx, s.syncTimeout)
		defer cancel()

		meta, err := s.client.FetchMetadata(syncCtx)
		if err != nil {
			s.cache.MarkAdminFailure(err)
			s.logger.Warn("metadata sync failed; preserving last-known-good cache", "error", err)
			return nil, err
		}

		if s.overrides != nil {
			ovs, ovErr := s.overrides.ListByCampus(syncCtx, s.campus.ID)
			if ovErr != nil {
				s.cache.MarkAdminFailure(ovErr)
				s.logger.Warn("load metadata overrides failed; preserving last-known-good cache", "error", ovErr)
				return nil, ovErr
			}
			meta = googleworkspace.ApplyMetadataOverrides(meta, ovs)
		}

		snap := cache.NewMetadataSnapshot(meta.Buildings, meta.Rooms, s.nowFn(), s.wsCfg.MetadataTTL)
		s.cache.SetMetadata(snap)
		return nil, nil
	})
	return err
}

// RefreshEvents fetches calendar events for all cached rooms via singleflight,
// atomically swaps EventsSnapshot on success, and invokes OnEventsSynced if configured.
// On failure, the previous snapshot is preserved untouched and Calendar health is marked down.
func (s *CampusSyncer) RefreshEvents(ctx context.Context) error {
	_, err, _ := s.sf.Do("events", func() (any, error) {
		meta := s.cache.Metadata()
		if meta == nil {
			return nil, domain.ErrCacheNotReady
		}

		syncCtx, cancel := context.WithTimeout(ctx, s.syncTimeout)
		defer cancel()

		now := s.nowFn()
		inLoc := now.In(s.loc)
		windowStart := time.Date(inLoc.Year(), inLoc.Month(), inLoc.Day(), 0, 0, 0, 0, s.loc).UTC()
		windowEnd := windowStart.AddDate(0, 0, s.windowDays)

		eventsByRoom, err := s.client.FetchEventsForRooms(syncCtx, meta.Rooms, windowStart, windowEnd)
		if err != nil {
			s.cache.MarkCalendarFailure(err)
			s.logger.Warn("events sync failed; preserving last-known-good cache", "error", err)
			return nil, err
		}

		prev := s.cache.Events()
		next := cache.NewEventsSnapshot(eventsByRoom, windowStart, windowEnd, now, s.wsCfg.EventsTTL)
		s.cache.SetEvents(next)

		if s.onEventsSynced != nil {
			s.onEventsSynced(ctx, s.campus, meta, prev, next)
		}
		return nil, nil
	})
	return err
}

// Run executes the non-overlapping background refresh loop until ctx is cancelled.
func (s *CampusSyncer) Run(ctx context.Context) {
	metaTicker := time.NewTicker(s.wsCfg.MetadataTTL)
	eventsTicker := time.NewTicker(s.wsCfg.EventsTTL)
	defer metaTicker.Stop()
	defer eventsTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-metaTicker.C:
			_ = s.RefreshMetadata(ctx)
		case <-eventsTicker.C:
			if s.cache.Metadata() == nil {
				_ = s.RefreshMetadata(ctx)
			}
			if s.cache.Metadata() != nil {
				_ = s.RefreshEvents(ctx)
			}
		}
	}
}

// Manager orchestrates startup sync and background refresh loops across all enabled campuses.
type Manager struct {
	syncers map[string]*CampusSyncer
	wg      sync.WaitGroup
}

// NewManager creates a Manager from a slice of CampusSyncers.
func NewManager(syncers ...*CampusSyncer) *Manager {
	m := &Manager{
		syncers: make(map[string]*CampusSyncer, len(syncers)),
	}
	for _, s := range syncers {
		m.syncers[s.campus.ID] = s
	}
	return m
}

// SyncInitialAll runs startup synchronization for all managed campuses concurrently.
// Errors are returned per campusID; one campus failing never blocks another campus.
func (m *Manager) SyncInitialAll(ctx context.Context) map[string]error {
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		errs = make(map[string]error)
	)
	for id, s := range m.syncers {
		id, s := id, s
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.SyncInitial(ctx); err != nil {
				mu.Lock()
				errs[id] = err
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return errs
}

// StartAll launches one background refresh goroutine per managed campus.
// Call Wait() after cancelling ctx to ensure clean graceful shutdown.
func (m *Manager) StartAll(ctx context.Context) {
	for _, s := range m.syncers {
		s := s
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			s.Run(ctx)
		}()
	}
}

// Wait blocks until all background campus sync loops have exited cleanly.
func (m *Manager) Wait() {
	m.wg.Wait()
}

// SyncerFor returns the CampusSyncer for a campusID (e.g. for admin override refresh triggers).
func (m *Manager) SyncerFor(campusID string) (*CampusSyncer, bool) {
	s, ok := m.syncers[campusID]
	return s, ok
}
