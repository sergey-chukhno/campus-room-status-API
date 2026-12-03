package cache

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// MetadataSnapshot is an immutable point-in-time view of a campus's buildings and rooms.
// Once constructed and published via atomic.Pointer, it must never be mutated.
type MetadataSnapshot struct {
	Buildings     []domain.Building
	Rooms         []domain.Room
	BuildingsByID map[string]domain.Building
	RoomsByCode   map[string]domain.Room
	FetchedAt     time.Time
	TTL           time.Duration
}

// NewMetadataSnapshot builds an immutable MetadataSnapshot with defensive copies
// and pre-indexed lookup maps.
func NewMetadataSnapshot(buildings []domain.Building, rooms []domain.Room, fetchedAt time.Time, ttl time.Duration) *MetadataSnapshot {
	bCopy := make([]domain.Building, len(buildings))
	bByID := make(map[string]domain.Building, len(buildings))
	for i, b := range buildings {
		b.Floors = slices.Clone(b.Floors)
		bCopy[i] = b
		bByID[b.ID] = b
	}

	rCopy := slices.Clone(rooms)
	rByCode := make(map[string]domain.Room, len(rCopy))
	for _, r := range rCopy {
		rByCode[r.Code] = r
	}

	return &MetadataSnapshot{
		Buildings:     bCopy,
		Rooms:         rCopy,
		BuildingsByID: bByID,
		RoomsByCode:   rByCode,
		FetchedAt:     fetchedAt.UTC(),
		TTL:           ttl,
	}
}

// IsExpired reports whether the snapshot has exceeded its configured TTL at now.
func (s *MetadataSnapshot) IsExpired(now time.Time) bool {
	if s == nil {
		return true
	}
	return now.Sub(s.FetchedAt) >= s.TTL
}

// EventsSnapshot is an immutable point-in-time view of calendar events for a campus
// over [WindowStart, WindowEnd). Once published, it must never be mutated.
type EventsSnapshot struct {
	EventsByRoom map[string][]domain.Event
	WindowStart  time.Time
	WindowEnd    time.Time
	FetchedAt    time.Time
	TTL          time.Duration
}

// NewEventsSnapshot builds an immutable EventsSnapshot with defensive map/slice copies.
func NewEventsSnapshot(eventsByRoom map[string][]domain.Event, windowStart, windowEnd, fetchedAt time.Time, ttl time.Duration) *EventsSnapshot {
	copied := make(map[string][]domain.Event, len(eventsByRoom))
	for code, evs := range eventsByRoom {
		copied[code] = slices.Clone(evs)
	}
	return &EventsSnapshot{
		EventsByRoom: copied,
		WindowStart:  windowStart.UTC(),
		WindowEnd:    windowEnd.UTC(),
		FetchedAt:    fetchedAt.UTC(),
		TTL:          ttl,
	}
}

// IsExpired reports whether the events snapshot has exceeded its configured TTL at now.
func (s *EventsSnapshot) IsExpired(now time.Time) bool {
	if s == nil {
		return true
	}
	return now.Sub(s.FetchedAt) >= s.TTL
}

// CoversWindow reports whether [from, to) lies completely inside this cached window.
func (s *EventsSnapshot) CoversWindow(from, to time.Time) bool {
	if s == nil {
		return false
	}
	return !from.Before(s.WindowStart) && !to.After(s.WindowEnd)
}

// CampusCache stores the two independent immutable snapshots and Google connectivity
// health state for a single campus.
type CampusCache struct {
	metadata atomic.Pointer[MetadataSnapshot]
	events   atomic.Pointer[EventsSnapshot]

	healthMu          sync.RWMutex
	adminConnected    bool
	calendarConnected bool
	lastMetadataSync  *time.Time
	lastEventsSync    *time.Time
	lastAdminError    string
	lastCalendarError string
}

// NewCampusCache returns an empty, thread-safe CampusCache.
func NewCampusCache() *CampusCache {
	return &CampusCache{}
}

// Metadata returns the current immutable MetadataSnapshot lock-free (nil if never loaded).
func (c *CampusCache) Metadata() *MetadataSnapshot {
	return c.metadata.Load()
}

// Events returns the current immutable EventsSnapshot lock-free (nil if never loaded).
func (c *CampusCache) Events() *EventsSnapshot {
	return c.events.Load()
}

// SetMetadata atomically replaces the MetadataSnapshot and marks Admin SDK healthy.
func (c *CampusCache) SetMetadata(snap *MetadataSnapshot) {
	if snap == nil {
		return
	}
	c.metadata.Store(snap)

	c.healthMu.Lock()
	c.adminConnected = true
	t := snap.FetchedAt
	c.lastMetadataSync = &t
	c.lastAdminError = ""
	c.healthMu.Unlock()
}

// SetEvents atomically replaces the EventsSnapshot and marks Calendar API healthy.
func (c *CampusCache) SetEvents(snap *EventsSnapshot) {
	if snap == nil {
		return
	}
	c.events.Store(snap)

	c.healthMu.Lock()
	c.calendarConnected = true
	t := snap.FetchedAt
	c.lastEventsSync = &t
	c.lastCalendarError = ""
	c.healthMu.Unlock()
}

// MarkAdminFailure records an Admin SDK sync error while preserving the last-known-good
// MetadataSnapshot untouched.
func (c *CampusCache) MarkAdminFailure(err error) {
	c.healthMu.Lock()
	c.adminConnected = false
	if err != nil {
		c.lastAdminError = err.Error()
	}
	c.healthMu.Unlock()
}

// MarkCalendarFailure records a Calendar API sync error while preserving the last-known-good
// EventsSnapshot untouched.
func (c *CampusCache) MarkCalendarFailure(err error) {
	c.healthMu.Lock()
	c.calendarConnected = false
	if err != nil {
		c.lastCalendarError = err.Error()
	}
	c.healthMu.Unlock()
}

// IsReady reports whether both metadata and events snapshots have been loaded at least once.
func (c *CampusCache) IsReady() bool {
	return c.metadata.Load() != nil && c.events.Load() != nil
}

// Health returns the current health snapshot for GET /api/v1/health without calling Google.
//   - "unhealthy": cold start — initial snapshots have never been loaded
//   - "healthy": snapshots loaded and both Admin & Calendar APIs succeeded on latest sync
//   - "degraded": last-known-good snapshots exist, but Admin or Calendar latest sync failed
func (c *CampusCache) Health(version string, responseTimeMS int64) domain.HealthStatus {
	ready := c.IsReady()

	c.healthMu.RLock()
	adminOK := c.adminConnected
	calOK := c.calendarConnected
	lastMeta := c.lastMetadataSync
	lastEvents := c.lastEventsSync
	c.healthMu.RUnlock()

	var lastSync *time.Time
	switch {
	case lastMeta != nil && lastEvents != nil:
		if lastEvents.After(*lastMeta) {
			t := *lastEvents
			lastSync = &t
		} else {
			t := *lastMeta
			lastSync = &t
		}
	case lastEvents != nil:
		t := *lastEvents
		lastSync = &t
	case lastMeta != nil:
		t := *lastMeta
		lastSync = &t
	}

	status := "unhealthy"
	if ready {
		if adminOK && calOK {
			status = "healthy"
		} else {
			status = "degraded"
		}
	}

	return domain.HealthStatus{
		Status:                     status,
		Version:                    version,
		GoogleAdminAPIConnected:    adminOK,
		GoogleCalendarAPIConnected: calOK,
		LastSync:                   lastSync,
		ResponseTimeMS:             responseTimeMS,
	}
}

// Registry manages per-campus CampusCache instances in a multi-campus deployment.
type Registry struct {
	mu       sync.RWMutex
	campuses map[string]*CampusCache
}

// NewRegistry creates an empty multi-campus cache Registry.
func NewRegistry() *Registry {
	return &Registry{
		campuses: make(map[string]*CampusCache),
	}
}

// GetOrCreate returns the CampusCache for campusID, creating one if absent.
func (r *Registry) GetOrCreate(campusID string) *CampusCache {
	r.mu.RLock()
	cc, ok := r.campuses[campusID]
	r.mu.RUnlock()
	if ok {
		return cc
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if cc, ok = r.campuses[campusID]; ok {
		return cc
	}
	cc = NewCampusCache()
	r.campuses[campusID] = cc
	return cc
}

// Get returns the CampusCache for campusID if registered.
func (r *Registry) Get(campusID string) (*CampusCache, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cc, ok := r.campuses[campusID]
	return cc, ok
}
