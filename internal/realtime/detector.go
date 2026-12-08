package realtime

import (
	"context"
	"log/slog"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

const defaultDetectTimeout = 5 * time.Second

// ClosureProvider supplies active closures overlapping a point in time.
type ClosureProvider interface {
	ListOverlapping(ctx context.Context, campusID string, from, to time.Time) ([]domain.Closure, error)
}

// Detector compares previous and new event snapshots on each sync and reacts to
// administrative closure mutations, publishing canonical events to Broker.
type Detector struct {
	broker   *Broker
	closures ClosureProvider
	logger   *slog.Logger
	nowFn    func() time.Time
}

// NewDetector constructs a Detector publishing transitions to broker.
func NewDetector(broker *Broker, closures ClosureProvider, logger *slog.Logger) *Detector {
	if logger == nil {
		logger = slog.Default()
	}
	return &Detector{
		broker:   broker,
		closures: closures,
		logger:   logger,
		nowFn:    func() time.Time { return time.Now().UTC() },
	}
}

// WithClock overrides the clock for deterministic unit tests.
func (d *Detector) WithClock(nowFn func() time.Time) *Detector {
	if nowFn != nil {
		d.nowFn = nowFn
	}
	return d
}

// OnEventsSynced returns a syncer.OnEventsSyncedFunc hook that emits
// room.status_changed events whenever a room's evaluated status changes.
// Cold starts (prevEvents == nil) are silently skipped.
func (d *Detector) OnEventsSynced() func(context.Context, domain.Campus, *cache.MetadataSnapshot, *cache.EventsSnapshot, *cache.EventsSnapshot) {
	return func(ctx context.Context, campus domain.Campus, meta *cache.MetadataSnapshot, prevEvents, newEvents *cache.EventsSnapshot) {
		if d.broker == nil || meta == nil || prevEvents == nil || newEvents == nil || len(meta.Rooms) == 0 {
			return
		}

		now := d.nowFn().UTC()
		loc := loadLocation(campus.Timezone)

		var activeClosures []domain.Closure
		if d.closures != nil {
			opCtx, cancel := context.WithTimeout(ctx, defaultDetectTimeout)
			var err error
			activeClosures, err = d.closures.ListOverlapping(opCtx, campus.ID, now, now.Add(time.Second))
			cancel()
			if err != nil {
				d.logger.Warn("realtime detector failed to load closures", "campus_slug", campus.Slug, "error", err)
				return
			}
		}

		for _, rm := range meta.Rooms {
			prevEval := domain.EvaluateRoom(now, loc, rm, prevEvents.EventsByRoom[rm.Code], activeClosures)
			currEval := domain.EvaluateRoom(now, loc, rm, newEvents.EventsByRoom[rm.Code], activeClosures)
			if prevEval.Status == currEval.Status {
				continue
			}

			d.broker.Publish(Event{
				Type:         EventRoomStatusChanged,
				CampusID:     campus.ID,
				CampusSlug:   campus.Slug,
				BuildingCode: rm.Building.ID,
				RoomCode:     rm.Code,
				OccurredAt:   now,
				Data: RoomStatusChangedData{
					RoomCode:       rm.Code,
					BuildingCode:   rm.Building.ID,
					PreviousStatus: prevEval.Status,
					CurrentStatus:  currEval.Status,
				},
			})
		}
	}
}

// OnClosureChanged returns a closure.OnChangedFunc hook that emits
// closure.created or closure.deleted events immediately on admin mutations.
func (d *Detector) OnClosureChanged() func(context.Context, string, string, *domain.Closure) {
	return func(_ context.Context, campusID string, action string, c *domain.Closure) {
		if d.broker == nil || c == nil {
			return
		}

		var eventType EventType
		switch action {
		case "created":
			eventType = EventClosureCreated
		case "deleted":
			eventType = EventClosureDeleted
		default:
			return
		}

		evt := Event{
			Type:       eventType,
			CampusID:   campusID,
			OccurredAt: d.nowFn().UTC(),
		}

		data := ClosureEventData{
			ClosureID:  c.ID,
			ScopeType:  c.ScopeType,
			TargetCode: c.TargetCode,
			Reason:     c.Reason,
		}
		if !c.StartsAt.IsZero() {
			s := c.StartsAt.UTC()
			data.StartsAt = &s
		}
		if !c.EndsAt.IsZero() {
			e := c.EndsAt.UTC()
			data.EndsAt = &e
		}

		switch c.ScopeType {
		case domain.ClosureScopeBuilding:
			evt.BuildingCode = c.TargetCode
		case domain.ClosureScopeRoom:
			evt.RoomCode = c.TargetCode
		}
		evt.Data = data

		d.broker.Publish(evt)
	}
}

func loadLocation(tz string) *time.Location {
	if tz == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	return loc
}
