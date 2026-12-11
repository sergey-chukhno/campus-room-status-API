package storage

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

// BenchmarkAnalyticsRepository_PostgreSQL measures real PostgreSQL 16 query latency
// for QueryOccupancyStats (7-day GROUPING SETS) and QueryPredictionCounts (6-week pattern lookup)
// on a seeded multi-campus dataset. Skips automatically when DATABASE_URL is unset.
func BenchmarkAnalyticsRepository_PostgreSQL(b *testing.B) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		b.Skip("DATABASE_URL not set; skipping PostgreSQL benchmarks")
	}

	ctx := context.Background()
	if err := RunMigrations(ctx, dbURL); err != nil {
		b.Fatalf("RunMigrations: %v", err)
	}
	pool, err := NewPool(ctx, dbURL)
	if err != nil {
		b.Fatalf("NewPool: %v", err)
	}
	defer pool.Close()

	// Seed 2 campuses x 20 rooms x 30 days x 96 buckets/day = 115,200 rows via fast SQL generate_series
	const seedSQL = `
		TRUNCATE campuses CASCADE;
		WITH c AS (
			INSERT INTO campuses (slug, name, timezone, is_default)
			VALUES
				('bench-1', 'Bench Campus 1', 'Europe/Paris', true),
				('bench-2', 'Bench Campus 2', 'Europe/Paris', false)
			RETURNING id
		),
		rooms AS (
			SELECT
				'ROOM-' || LPAD(r::text, 2, '0') AS room_code,
				'BAT-' || CHR(65 + ((r - 1) / 5)) AS building_code
			FROM generate_series(1, 20) AS r
		),
		buckets AS (
			SELECT generate_series(
				TIMESTAMPTZ '2026-11-11 00:00:00+00',
				TIMESTAMPTZ '2026-12-10 23:45:00+00',
				INTERVAL '15 minutes'
			) AS ts
		)
		INSERT INTO occupancy_observations (campus_id, room_code, building_code, observed_at, day_of_week, slot_hour, status)
		SELECT
			c.id,
			rm.room_code,
			rm.building_code,
			b.ts,
			EXTRACT(DOW FROM b.ts AT TIME ZONE 'Europe/Paris')::smallint,
			EXTRACT(HOUR FROM b.ts AT TIME ZONE 'Europe/Paris')::smallint,
			(ARRAY['available','occupied','upcoming','maintenance'])[1 + (ABS(HASHTEXT(rm.room_code || b.ts::text)) % 4)]
		FROM c CROSS JOIN rooms rm CROSS JOIN buckets b;
		ANALYZE occupancy_observations;
	`
	if _, err := pool.Exec(ctx, seedSQL); err != nil {
		b.Fatalf("seed 115,200 observations: %v", err)
	}

	var campusID string
	if err := pool.QueryRow(ctx, `SELECT id FROM campuses WHERE slug = 'bench-1'`).Scan(&campusID); err != nil {
		b.Fatalf("lookup bench-1 campus: %v", err)
	}

	repo := NewAnalyticsRepository(pool)

	b.Run("QueryOccupancyStats_7d_115kRows", func(b *testing.B) {
		q := domain.OccupancyQuery{
			CampusID: campusID,
			From:     time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC),
			To:       time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := repo.QueryOccupancyStats(ctx, q); err != nil {
				b.Fatalf("QueryOccupancyStats: %v", err)
			}
		}
	})

	b.Run("QueryPredictionCounts_6w_115kRows", func(b *testing.B) {
		q := domain.PredictionQuery{
			CampusID:  campusID,
			RoomCode:  "ROOM-01",
			DayOfWeek: 1,
			SlotHour:  10,
			Since:     time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC),
			Until:     time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := repo.QueryPredictionCounts(ctx, q); err != nil {
				b.Fatalf("QueryPredictionCounts: %v", err)
			}
		}
	})
}
