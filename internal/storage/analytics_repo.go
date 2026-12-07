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

// GROUPING(room_code, building_code, slot_hour, day_of_week) bitmasks:
// bit3=room_code (8), bit2=building_code (4), bit1=slot_hour (2), bit0=day_of_week (1).
const (
	grpSummary  = 15 // ()
	grpByRoom   = 3  // (room_code, building_code)
	grpByBldg   = 11 // (building_code)
	grpByHour   = 13 // (slot_hour)
	grpByWkday  = 14 // (day_of_week)
)

// QueryOccupancyStats computes overall, per-room, per-building, per-hour, and per-weekday
// occupancy counts in a single index-backed GROUPING SETS scan.
func (r *AnalyticsRepository) QueryOccupancyStats(ctx context.Context, query domain.OccupancyQuery) (domain.OccupancyAggregates, error) {
	const q = `
		SELECT
			GROUPING(room_code, building_code, slot_hour, day_of_week) AS grp,
			COALESCE(room_code, '')     AS room_code,
			COALESCE(building_code, '') AS building_code,
			COALESCE(slot_hour, -1)     AS slot_hour,
			COALESCE(day_of_week, -1)   AS day_of_week,
			COUNT(*)                                       AS total,
			COUNT(*) FILTER (WHERE status = 'available')   AS available_cnt,
			COUNT(*) FILTER (WHERE status = 'occupied')    AS occupied_cnt,
			COUNT(*) FILTER (WHERE status = 'upcoming')    AS upcoming_cnt,
			COUNT(*) FILTER (WHERE status = 'maintenance') AS maintenance_cnt
		FROM occupancy_observations
		WHERE campus_id = $1
		  AND observed_at >= $2
		  AND observed_at < $3
		  AND ($4 = '' OR building_code = $4)
		  AND ($5 = '' OR room_code = $5)
		GROUP BY GROUPING SETS (
			(),
			(room_code, building_code),
			(building_code),
			(slot_hour),
			(day_of_week)
		)
	`

	rows, err := r.pool.Query(
		ctx,
		q,
		query.CampusID,
		query.From.UTC(),
		query.To.UTC(),
		query.BuildingCode,
		query.RoomCode,
	)
	if err != nil {
		return domain.OccupancyAggregates{}, fmt.Errorf("query occupancy stats: %w", err)
	}
	defer rows.Close()

	agg := domain.OccupancyAggregates{
		ByRoom:      []domain.RoomOccupancyRow{},
		ByBuilding:  []domain.BuildingOccupancyRow{},
		ByHour:      []domain.HourOccupancyRow{},
		ByDayOfWeek: []domain.WeekdayOccupancyRow{},
	}

	for rows.Next() {
		var (
			grp          int
			roomCode     string
			buildingCode string
			slotHour     int
			dayOfWeek    int
			counts       domain.StatusCounts
		)
		if err := rows.Scan(
			&grp,
			&roomCode,
			&buildingCode,
			&slotHour,
			&dayOfWeek,
			&counts.Total,
			&counts.Available,
			&counts.Occupied,
			&counts.Upcoming,
			&counts.Maintenance,
		); err != nil {
			return domain.OccupancyAggregates{}, fmt.Errorf("scan occupancy stats row: %w", err)
		}

		switch grp {
		case grpSummary:
			agg.Summary = counts
		case grpByRoom:
			agg.ByRoom = append(agg.ByRoom, domain.RoomOccupancyRow{
				RoomCode:     roomCode,
				BuildingCode: buildingCode,
				Counts:       counts,
			})
		case grpByBldg:
			agg.ByBuilding = append(agg.ByBuilding, domain.BuildingOccupancyRow{
				BuildingCode: buildingCode,
				Counts:       counts,
			})
		case grpByHour:
			agg.ByHour = append(agg.ByHour, domain.HourOccupancyRow{
				SlotHour: slotHour,
				Counts:   counts,
			})
		case grpByWkday:
			agg.ByDayOfWeek = append(agg.ByDayOfWeek, domain.WeekdayOccupancyRow{
				DayOfWeek: dayOfWeek,
				Counts:    counts,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return domain.OccupancyAggregates{}, fmt.Errorf("iterate occupancy stats rows: %w", err)
	}

	return agg, nil
}

// QueryPredictionCounts counts historical statuses for an exact (campus, room, weekday, hour)
// pattern within [Since, Until), backed by ix_occupancy_observations_campus_pattern.
func (r *AnalyticsRepository) QueryPredictionCounts(ctx context.Context, query domain.PredictionQuery) (domain.StatusCounts, error) {
	const q = `
		SELECT
			COUNT(*)                                       AS total,
			COUNT(*) FILTER (WHERE status = 'available')   AS available_cnt,
			COUNT(*) FILTER (WHERE status = 'occupied')    AS occupied_cnt,
			COUNT(*) FILTER (WHERE status = 'upcoming')    AS upcoming_cnt,
			COUNT(*) FILTER (WHERE status = 'maintenance') AS maintenance_cnt
		FROM occupancy_observations
		WHERE campus_id = $1
		  AND room_code = $2
		  AND day_of_week = $3
		  AND slot_hour = $4
		  AND observed_at >= $5
		  AND observed_at < $6
	`

	var counts domain.StatusCounts
	err := r.pool.QueryRow(
		ctx,
		q,
		query.CampusID,
		query.RoomCode,
		query.DayOfWeek,
		query.SlotHour,
		query.Since.UTC(),
		query.Until.UTC(),
	).Scan(
		&counts.Total,
		&counts.Available,
		&counts.Occupied,
		&counts.Upcoming,
		&counts.Maintenance,
	)
	if err != nil {
		return domain.StatusCounts{}, fmt.Errorf("query prediction counts: %w", err)
	}
	return counts, nil
}
