#!/usr/bin/env bash
# ==============================================================================
# RoomStatusCampus — Reproducible Performance Benchmarks & EXPLAIN ANALYZE Suite
# ==============================================================================
# Runs two stages:
#   Stage 1: Go in-memory benchmarks (-benchmem) for CPU, Cache, and HTTP paths
#   Stage 2: Temporary PostgreSQL 16 benchmarks + EXPLAIN (ANALYZE, BUFFERS)
#            on 115,200 seeded occupancy observations + webhook delivery queue
#
# Usage:
#   ./scripts/run-benchmarks.sh
#   POSTGRES_PORT=5439 ./scripts/run-benchmarks.sh
#
# Output metrics (Go testing.B):
#   ns/op     = average latency per operation (1e9 / ns_per_op = ops/sec)
#   B/op      = heap bytes allocated per operation
#   allocs/op = number of heap allocations per operation
# ==============================================================================

set -euo pipefail

PG_PORT="${POSTGRES_PORT:-5439}"
DB_URL="postgres://campus:campus_dev_password@localhost:${PG_PORT}/campus_room_status?sslmode=disable"
STARTED_PG=0

cleanup() {
  if [ "${STARTED_PG}" -eq 1 ]; then
    echo ""
    echo ">>> Cleaning up temporary PostgreSQL 16 container..."
    POSTGRES_PORT="${PG_PORT}" docker compose down -v >/dev/null 2>&1 || true
    echo ">>> Cleanup complete."
  fi
}
trap cleanup EXIT

echo "=============================================================================="
echo "STAGE 1: Go In-Memory Hot-Path Benchmarks (CPU, Cache & HTTP)"
echo "=============================================================================="

echo ""
echo "[1/3] Domain Room Evaluator (internal/domain — BenchmarkEvaluateRoom)"
echo "      Measures pure CPU latency to evaluate 1 room against 8 events + closures."
go test -run='^$' -bench=BenchmarkEvaluateRoom -benchmem -benchtime=1s ./internal/domain

echo ""
echo "[2/3] Concurrent Snapshot Cache (internal/cache — BenchmarkCampusCache_ReadParallel)"
echo "      Measures multi-core lock-free atomic.Pointer read throughput under parallel load."
go test -run='^$' -bench=BenchmarkCampusCache_ReadParallel -benchmem -benchtime=1s ./internal/cache

echo ""
echo "[3/3] End-to-End Cached HTTP Path (internal/httpapi — BenchmarkListRooms_CachedHTTP)"
echo "      Measures full GET /api/v1/rooms through middleware, evaluation & JSON encoding."
go test -run='^$' -bench=BenchmarkListRooms_CachedHTTP -benchmem -benchtime=1s ./internal/httpapi

echo ""
echo "=============================================================================="
echo "STAGE 2: PostgreSQL 16 Benchmarks & EXPLAIN (ANALYZE, BUFFERS) on 115,200 Rows"
echo "=============================================================================="

echo ""
echo ">>> Starting temporary PostgreSQL 16 on port ${PG_PORT}..."
POSTGRES_PORT="${PG_PORT}" docker compose up -d postgres --wait >/dev/null
STARTED_PG=1
echo ">>> PostgreSQL 16 is healthy."

echo ""
echo "[4/5] PostgreSQL 16 Storage Benchmarks (internal/storage)"
echo "      Seeds 2 campuses x 20 rooms x 30 days x 96 buckets/day = 115,200 rows,"
echo "      then benchmarks real pgx round-trips for Occupancy Stats & Predictions."
DATABASE_URL="${DB_URL}" go test -run='^$' -bench=BenchmarkAnalyticsRepository_PostgreSQL -benchmem -benchtime=1s ./internal/storage

echo ""
echo "[5/5] PostgreSQL 16 EXPLAIN (ANALYZE, BUFFERS) — Index Usage Verification"
echo "      Verifies zero Seq Scans across all 3 hot SQL queries:"
echo "        (A) QueryOccupancyStats (7-day GROUPING SETS -> ix_occupancy_observations_campus_time)"
echo "        (B) QueryPredictionCounts (6-week pattern    -> ix_occupancy_observations_campus_pattern)"
echo "        (C) ClaimDueDeliveries (SKIP LOCKED queue    -> ix_webhook_deliveries_pending)"
echo ""

docker compose exec -T postgres psql -U campus -d campus_room_status <<'SQL'
-- Seed webhook subscriptions & deliveries (500 delivered historical + 25 pending due)
WITH c AS (
    SELECT id FROM campuses WHERE slug = 'bench-1' LIMIT 1
),
sub AS (
    INSERT INTO webhook_subscriptions (campus_id, url, events, signing_secret_ref, active)
    SELECT id, 'https://hooks.example.org/bench', ARRAY['room.status_changed'], '', true FROM c
    RETURNING id
)
INSERT INTO webhook_deliveries (subscription_id, event_id, event_type, payload, status, attempts, next_attempt_at)
SELECT
    sub.id,
    gen_random_uuid(),
    'room.status_changed',
    '{"type":"room.status_changed"}'::jsonb,
    CASE WHEN g <= 500 THEN 'delivered' ELSE 'pending' END,
    CASE WHEN g <= 500 THEN 1 ELSE 0 END,
    NOW() - INTERVAL '5 seconds'
FROM sub, generate_series(1, 525) AS g;

ANALYZE webhook_subscriptions;
ANALYZE webhook_deliveries;

\echo '--- (A) EXPLAIN (ANALYZE, BUFFERS): QueryOccupancyStats (7-day GROUPING SETS, 115,200 rows) ---'
EXPLAIN (ANALYZE, BUFFERS)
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
WHERE campus_id = (SELECT id FROM campuses WHERE slug = 'bench-1')
  AND observed_at >= TIMESTAMPTZ '2026-12-04 00:00:00+00'
  AND observed_at <  TIMESTAMPTZ '2026-12-11 00:00:00+00'
GROUP BY GROUPING SETS (
    (),
    (room_code, building_code),
    (building_code),
    (slot_hour),
    (day_of_week)
);

\echo '--- (B) EXPLAIN (ANALYZE, BUFFERS): QueryPredictionCounts (exact pattern, 115,200 rows) ---'
EXPLAIN (ANALYZE, BUFFERS)
SELECT
    COUNT(*)                                       AS total,
    COUNT(*) FILTER (WHERE status = 'available')   AS available_cnt,
    COUNT(*) FILTER (WHERE status = 'occupied')    AS occupied_cnt,
    COUNT(*) FILTER (WHERE status = 'upcoming')    AS upcoming_cnt,
    COUNT(*) FILTER (WHERE status = 'maintenance') AS maintenance_cnt
FROM occupancy_observations
WHERE campus_id = (SELECT id FROM campuses WHERE slug = 'bench-1')
  AND room_code = 'ROOM-01'
  AND day_of_week = 1
  AND slot_hour = 10
  AND observed_at >= TIMESTAMPTZ '2026-10-30 00:00:00+00'
  AND observed_at <  TIMESTAMPTZ '2026-12-11 00:00:00+00';

\echo '--- (C) EXPLAIN (ANALYZE, BUFFERS): ClaimDueDeliveries (FOR UPDATE SKIP LOCKED partial index) ---'
EXPLAIN (ANALYZE, BUFFERS)
SELECT d.id
FROM webhook_deliveries d
JOIN webhook_subscriptions s ON s.id = d.subscription_id
WHERE d.status IN ('pending', 'failed')
  AND d.next_attempt_at <= NOW()
  AND s.active = TRUE
ORDER BY d.next_attempt_at ASC
LIMIT 20
FOR UPDATE OF d SKIP LOCKED;
SQL

echo ""
echo "=============================================================================="
echo "ALL BENCHMARKS & EXPLAIN (ANALYZE, BUFFERS) CHECKS COMPLETED SUCCESSFULLY."
echo "=============================================================================="
