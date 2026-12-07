package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// AnalyticsRepository persists and prunes historical occupancy observations.
type AnalyticsRepository struct {
	pool *pgxpool.Pool
}

// NewAnalyticsRepository creates an AnalyticsRepository backed by pool.
func NewAnalyticsRepository(pool *pgxpool.Pool) *AnalyticsRepository {
	return &AnalyticsRepository{pool: pool}
}

// UpsertObservations idempotently writes a batch of 15-minute bucketed observations
// in a single pgx.Batch round-trip. Re-observing the same (campus_id, room_code, observed_at)
// updates the existing row in place rather than creating duplicates.
func (r *AnalyticsRepository) UpsertObservations(ctx context.Context, obs []domain.OccupancyObservation) error {
	if len(obs) == 0 {
		return nil
	}

	const q = `
		INSERT INTO occupancy_observations (
			campus_id, room_code, building_code, observed_at,
			day_of_week, slot_hour, status
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (campus_id, room_code, observed_at) DO UPDATE SET
			building_code = EXCLUDED.building_code,
			day_of_week   = EXCLUDED.day_of_week,
			slot_hour     = EXCLUDED.slot_hour,
			status        = EXCLUDED.status
	`

	batch := &pgx.Batch{}
	for _, o := range obs {
		batch.Queue(
			q,
			o.CampusID,
			o.RoomCode,
			o.BuildingCode,
			o.ObservedAt.UTC(),
			o.DayOfWeek,
			o.SlotHour,
			string(o.Status),
		)
	}

	results := r.pool.SendBatch(ctx, batch)
	defer func() { _ = results.Close() }()

	for i := range obs {
		if _, err := results.Exec(); err != nil {
			return fmt.Errorf("upsert occupancy observation %d (%s): %w", i, obs[i].RoomCode, err)
		}
	}
	return nil
}

// PruneOlderThan deletes occupancy observations for campusID strictly older than cutoff.
func (r *AnalyticsRepository) PruneOlderThan(ctx context.Context, campusID string, cutoff time.Time) (int64, error) {
	const q = `
		DELETE FROM occupancy_observations
		WHERE campus_id = $1
		  AND observed_at < $2
	`
	tag, err := r.pool.Exec(ctx, q, campusID, cutoff.UTC())
	if err != nil {
		return 0, fmt.Errorf("prune occupancy observations for campus %s: %w", campusID, err)
	}
	return tag.RowsAffected(), nil
}

// CountByCampus returns the total number of persisted observations for campusID.
func (r *AnalyticsRepository) CountByCampus(ctx context.Context, campusID string) (int64, error) {
	const q = `
		SELECT COUNT(*)
		FROM occupancy_observations
		WHERE campus_id = $1
	`
	var count int64
	if err := r.pool.QueryRow(ctx, q, campusID).Scan(&count); err != nil {
		return 0, fmt.Errorf("count occupancy observations for campus %s: %w", campusID, err)
	}
	return count, nil
}
