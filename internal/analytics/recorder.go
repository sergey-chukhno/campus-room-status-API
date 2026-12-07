package analytics

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

const (
	BucketDuration         = 15 * time.Minute
	defaultRetentionPeriod = 1 * time.Hour
	defaultRecordTimeout   = 5 * time.Second
	demoSeedDays           = 42 // 6 weeks of synthetic local demo history
	seedChunkSize          = 200
)

// ObservationStore defines the durable storage operations required by Recorder.
type ObservationStore interface {
	UpsertObservations(ctx context.Context, obs []domain.OccupancyObservation) error
	PruneOlderThan(ctx context.Context, campusID string, cutoff time.Time) (int64, error)
}

// ClosureProvider supplies active closures overlapping a point in time.
type ClosureProvider interface {
	ListOverlapping(ctx context.Context, campusID string, from, to time.Time) ([]domain.Closure, error)
}

// Recorder captures 15-minute bucketed occupancy observations on each events sync,
// prunes data older than retentionDays, and optionally seeds local demo history.
type Recorder struct {
	store    ObservationStore
	closures ClosureProvider
	logger   *slog.Logger
	nowFn    func() time.Time
}

// NewRecorder constructs an analytics Recorder.
func NewRecorder(store ObservationStore, closures ClosureProvider, logger *slog.Logger) *Recorder {
	if logger == nil {
		logger = slog.Default()
	}
	return &Recorder{
		store:    store,
		closures: closures,
		logger:   logger,
		nowFn:    func() time.Time { return time.Now().UTC() },
	}
}

// WithClock overrides the clock for deterministic unit tests.
func (r *Recorder) WithClock(nowFn func() time.Time) *Recorder {
	if nowFn != nil {
		r.nowFn = nowFn
	}
	return r
}

// RecordSnapshot evaluates every room in meta against events and active closures,
// buckets the timestamp to 15 minutes, computes campus-local day_of_week/slot_hour,
// and idempotently upserts the observations.
func (r *Recorder) RecordSnapshot(ctx context.Context, campus domain.Campus, meta *cache.MetadataSnapshot, events *cache.EventsSnapshot) error {
	if meta == nil || events == nil || len(meta.Rooms) == 0 {
		return nil
	}

	opCtx, cancel := context.WithTimeout(ctx, defaultRecordTimeout)
	defer cancel()

	now := r.nowFn().UTC()
	bucket := now.Truncate(BucketDuration)
	loc := loadLocation(campus.Timezone)
	localBucket := bucket.In(loc)

	var activeClosures []domain.Closure
	if r.closures != nil {
		var err error
		activeClosures, err = r.closures.ListOverlapping(opCtx, campus.ID, now, now.Add(time.Second))
		if err != nil {
			r.logger.Warn("analytics recorder failed to load closures", "campus_slug", campus.Slug, "error", err)
			return err
		}
	}

	obs := make([]domain.OccupancyObservation, 0, len(meta.Rooms))
	for _, rm := range meta.Rooms {
		eval := domain.EvaluateRoom(now, loc, rm, events.EventsByRoom[rm.Code], activeClosures)
		obs = append(obs, domain.OccupancyObservation{
			CampusID:     campus.ID,
			RoomCode:     rm.Code,
			BuildingCode: rm.Building.ID,
			ObservedAt:   bucket,
			DayOfWeek:    int(localBucket.Weekday()),
			SlotHour:     localBucket.Hour(),
			Status:       eval.Status,
		})
	}

	if err := r.store.UpsertObservations(opCtx, obs); err != nil {
		r.logger.Warn("analytics recorder failed to upsert observations", "campus_slug", campus.Slug, "error", err)
		return err
	}
	return nil
}

// OnEventsSynced returns a syncer.OnEventsSyncedFunc hook that records observations
// without ever failing or blocking cache updates.
func (r *Recorder) OnEventsSynced() func(context.Context, domain.Campus, *cache.MetadataSnapshot, *cache.EventsSnapshot, *cache.EventsSnapshot) {
	return func(ctx context.Context, campus domain.Campus, meta *cache.MetadataSnapshot, _, newEvents *cache.EventsSnapshot) {
		_ = r.RecordSnapshot(ctx, campus, meta, newEvents)
	}
}

// RunRetentionLoop periodically deletes observations older than retentionDays
// for all campusIDs until ctx is cancelled.
func (r *Recorder) RunRetentionLoop(ctx context.Context, campusIDs []string, retentionDays int, interval time.Duration) {
	if retentionDays < 1 || len(campusIDs) == 0 {
		return
	}
	if interval <= 0 {
		interval = defaultRetentionPeriod
	}

	pruneAll := func() {
		cutoff := r.nowFn().UTC().AddDate(0, 0, -retentionDays)
		for _, id := range campusIDs {
			opCtx, cancel := context.WithTimeout(ctx, defaultRecordTimeout)
			deleted, err := r.store.PruneOlderThan(opCtx, id, cutoff)
			cancel()
			if err != nil {
				r.logger.Warn("analytics retention prune failed", "campus_id", id, "error", err)
				continue
			}
			if deleted > 0 {
				r.logger.Info("pruned expired occupancy observations", "campus_id", id, "deleted", deleted)
			}
		}
	}

	pruneAll()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pruneAll()
		}
	}
}

// SeedDemoHistory idempotently populates 6 weeks of realistic weekday occupancy
// history for local development and presentation demos (never enabled in production).
func (r *Recorder) SeedDemoHistory(ctx context.Context, campus domain.Campus, rooms []domain.Room) (int, error) {
	if len(rooms) == 0 {
		return 0, nil
	}

	loc := loadLocation(campus.Timezone)
	nowLocal := r.nowFn().In(loc)
	todayStart := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, loc)

	all := make([]domain.OccupancyObservation, 0, demoSeedDays*10*len(rooms))
	for dayOffset := demoSeedDays; dayOffset >= 1; dayOffset-- {
		day := todayStart.AddDate(0, 0, -dayOffset)
		wd := day.Weekday()
		if wd == time.Saturday || wd == time.Sunday {
			continue
		}

		for hour := 8; hour < 18; hour++ {
			ts := time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, loc).UTC()
			for _, rm := range rooms {
				all = append(all, domain.OccupancyObservation{
					CampusID:     campus.ID,
					RoomCode:     rm.Code,
					BuildingCode: rm.Building.ID,
					ObservedAt:   ts,
					DayOfWeek:    int(wd),
					SlotHour:     hour,
					Status:       syntheticStatus(rm, wd, hour),
				})
			}
		}
	}

	for start := 0; start < len(all); start += seedChunkSize {
		end := start + seedChunkSize
		if end > len(all) {
			end = len(all)
		}
		if err := r.store.UpsertObservations(ctx, all[start:end]); err != nil {
			return 0, err
		}
	}

	return len(all), nil
}

func syntheticStatus(rm domain.Room, wd time.Weekday, hour int) domain.RoomStatus {
	code := strings.ToUpper(rm.Code)
	roomType := strings.ToUpper(rm.Type)

	// Occasional Friday late-afternoon maintenance on lab rooms.
	if wd == time.Friday && hour == 17 && strings.Contains(roomType, "TP") {
		return domain.StatusMaintenance
	}

	// Large lecture halls / amphitheatres: busy Mon-Fri 09:00-12:00 and 14:00-17:00.
	if rm.Capacity >= 100 || strings.Contains(code, "AMPHI") {
		if (hour >= 9 && hour < 12) || (hour >= 14 && hour < 17) {
			return domain.StatusOccupied
		}
		return domain.StatusAvailable
	}

	// TP / Lab rooms: busy Tue/Thu mornings and Mon/Wed/Fri afternoons.
	if strings.Contains(roomType, "TP") || strings.Contains(code, "LAB") {
		if (wd == time.Tuesday || wd == time.Thursday) && hour >= 9 && hour < 12 {
			return domain.StatusOccupied
		}
		if (wd == time.Monday || wd == time.Wednesday || wd == time.Friday) && hour >= 14 && hour < 17 {
			return domain.StatusOccupied
		}
		return domain.StatusAvailable
	}

	// Standard TD / meeting rooms: light recurring weekday usage.
	if (wd == time.Monday || wd == time.Wednesday) && hour >= 10 && hour < 12 {
		return domain.StatusOccupied
	}
	return domain.StatusAvailable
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
