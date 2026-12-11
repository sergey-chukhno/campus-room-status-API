# Testing Strategy, Security Gates & Performance Benchmarks

This document describes the automated test suite, security static analysis (`gosec` + `govulncheck`), reproducible performance benchmark harness (`scripts/run-benchmarks.sh`), and real measured results for **RoomStatusCampus**.

---

## 1. Automated Quality & Security Gates (CI)

Every pull request runs three GitHub Actions jobs (`.github/workflows/ci.yml`) on Go `1.26.x`:

| Gate | Tool | What It Verifies |
|---|---|---|
| **Static Analysis & SAST** | `golangci-lint` (`errcheck`, **`gosec`**, `govet`, `ineffassign`, `staticcheck`, `unused`) | Unchecked errors, SQL injection (`G201`/`G202`), hardcoded secrets (`G101`), HTTP timeouts (`G112`), weak crypto/RNG (`G401`/`G404`), SSRF taint (`G704`), and dead code |
| **Unit, HTTP & PostgreSQL 16 Tests** | `go test -race ./...` against live PostgreSQL 16 service container | Race-free concurrency across cache, syncer, room service, analytics, SSE broker, SSRF/HMAC webhooks, and real SQL migrations/repositories |
| **Vulnerability Scan** | `govulncheck ./...` | Known CVEs in Go standard library and third-party module dependencies |

---

## 2. How to Reproduce Benchmarks & `EXPLAIN (ANALYZE, BUFFERS)`

Run the self-contained script from the repository root (requires Go and Docker):

```bash
./scripts/run-benchmarks.sh
# Optional custom host port if 5439 is in use:
POSTGRES_PORT=5439 ./scripts/run-benchmarks.sh
```

The script automatically:
1. Executes all Go in-memory benchmarks (`-benchmem -benchtime=1s`).
2. Starts a temporary PostgreSQL 16 container on `POSTGRES_PORT`, runs migrations, seeds **115,200** occupancy observations (2 campuses × 20 rooms × 30 days × 96 15-minute buckets/day) + 525 webhook delivery rows, runs Go `pgx` storage benchmarks, and runs `EXPLAIN (ANALYZE, BUFFERS)` on all 3 hot SQL queries.
3. Tears down the temporary PostgreSQL container and volume cleanly via an `EXIT` trap.

---

## 3. Real Captured Benchmark Results

**Environment:** macOS (`darwin/arm64`), **Apple M4 (10 cores)**, Go `1.26.x`, PostgreSQL `16-alpine` (local Docker container), captured `2026-12-11` via `./scripts/run-benchmarks.sh`.

| Benchmark | Package | Latency (`ns/op`) | Approx. Throughput | Heap (`B/op`) | Allocs (`allocs/op`) |
|---|---|---:|---:|---:|---:|
| `BenchmarkEvaluateRoom-10` | `internal/domain` | `925.4 ns/op` (`0.93 µs`) | ~`1,080,600 ops/s` | `2,752 B/op` | `7` |
| `BenchmarkCampusCache_ReadParallel-10` | `internal/cache` | `0.2144 ns/op` | ~`4.66B ops/s` (10 cores) | `0 B/op` | `0` |
| `BenchmarkListRooms_CachedHTTP-10` | `internal/httpapi` | `34,484 ns/op` (`34.5 µs`) | ~`29,000 req/s` | `13,294 B/op` | `75` |
| `QueryOccupancyStats_7d_115kRows-10` | `internal/storage` | `8,603,445 ns/op` (`8.60 ms`) | ~`116 queries/s` | `25,272 B/op` | `409` |
| `QueryPredictionCounts_6w_115kRows-10` | `internal/storage` | `969,449 ns/op` (`0.97 ms`) | ~`1,031 queries/s` | `867 B/op` | `13` |

---

## 4. Testing Scenario — Scope, Honest Limits & Result Interpretation

### 4.1 `BenchmarkEvaluateRoom` (`internal/domain/status_bench_test.go`)
- **What it does:** Evaluates a single room against a realistic 8-event daily schedule and an administrative closure list using `domain.EvaluateRoom`.
- **Scope:** Pure CPU business logic (time-window matching, `< 30m` upcoming threshold, closure precedence, deterministic schedule sorting).
- **Honest limits:** Single-room synthetic fixture; does not include I/O, JSON serialization, or database access.
- **Interpretation:** At `925.4 ns/op` (`< 1 µs`), evaluating an entire 100-room campus takes `< 0.1 ms` of CPU time. Room evaluation is never a bottleneck.

### 4.2 `BenchmarkCampusCache_ReadParallel` (`internal/cache/snapshot_bench_test.go`)
- **What it does:** Spawns parallel goroutines across all CPU cores (`b.RunParallel`) reading `cc.Metadata()` and `cc.Events()` concurrently from a populated `CampusCache`.
- **Scope:** Lock-free `atomic.Pointer` snapshot reads under high concurrency.
- **Honest limits:** Measures pure pointer load without writer churn or HTTP parsing (concurrent reader/writer safety is separately verified by `scripts/test-cache-concurrency.sh` under `-race`).
- **Interpretation:** `0.2144 ns/op` with **`0 B/op` and `0 allocs/op`** confirms zero lock contention and zero GC pressure when hundreds of JVSI display screens poll simultaneously.

### 4.3 `BenchmarkListRooms_CachedHTTP` (`internal/httpapi/bench_test.go`)
- **What it does:** Sends `GET /api/v1/rooms` through the full `chi` router (`RecoverMiddleware`, `SecurityHeadersMiddleware`, `BodyLimitMiddleware`, `IPRateLimiter`, `RequestLogMiddleware`, `CampusMiddleware`, `room.Service.ListRooms`, and JSON encoding).
- **Scope:** End-to-end Go HTTP handler stack for the primary JVSI display endpoint.
- **Honest limits:** Uses `httptest.ResponseRecorder` (in-memory) with a disabled/high rate-limit ceiling and silent logger, so it excludes OS TCP socket syscalls, TLS handshakes, and real network latency.
- **Interpretation:** `34.5 µs/op` (~`29,000 req/s` in-process) leaves massive headroom below our `< 100 ms` JVSI SLA even after real network + TLS overhead.

### 4.4 `BenchmarkAnalyticsRepository_PostgreSQL` (`internal/storage/analytics_bench_test.go`)
- **What it does:** Seeds **115,200 rows** across 2 campuses (20 rooms × 30 days × 96 15-minute buckets/day) in real PostgreSQL 16 and measures full Go + `pgxpool` + SQL round-trips for `QueryOccupancyStats` (7-day `GROUPING SETS`) and `QueryPredictionCounts` (6-week exact pattern).
- **Scope:** Real PostgreSQL 16 execution, `pgx` wire decoding, and Go slice/struct allocation.
- **Honest limits:** Runs on local Docker SSD with warm PostgreSQL `shared_buffers` (all pages in RAM). Remote cloud databases (RDS/Cloud SQL) add network RTT (`1–5 ms`) and occasional cold-cache disk reads on very large 90-day windows.
- **Interpretation:**
  - `QueryOccupancyStats` (`8.60 ms/op`) computes all 5 breakdowns (`summary`, `by_room`, `by_building`, `by_hour`, `by_day_of_week`) in a single pass.
  - `QueryPredictionCounts` (`0.97 ms/op`) stays sub-millisecond even with 115,200 rows in the table.

---

## 5. Real PostgreSQL 16 `EXPLAIN (ANALYZE, BUFFERS)` Verification

### (A) `QueryOccupancyStats` — 7-Day `GROUPING SETS` (115,200 rows)

```text
MixedAggregate  (cost=265.15..3507.20 rows=116 width=134) (actual time=8.650..8.665 rows=56 loops=1)
  Hash Key: occupancy_observations.building_code, occupancy_observations.room_code
  Hash Key: occupancy_observations.building_code
  Hash Key: occupancy_observations.slot_hour
  Hash Key: occupancy_observations.day_of_week
  Group Key: ()
  Batches: 1  Memory Usage: 64kB
  Buffers: shared hit=336
  ->  Bitmap Heap Scan on occupancy_observations  (actual time=0.439..1.963 rows=13440 loops=1)
        Heap Blocks: exact=306
        Buffers: shared hit=336
        ->  Bitmap Index Scan on ix_occupancy_observations_campus_time  (actual time=0.400..0.400 rows=13440 loops=1)
              Buffers: shared hit=30
Planning Time: 0.584 ms
Execution Time: 8.753 ms
```

- **Interpretation:** Zero sequential scan. PostgreSQL used `Bitmap Index Scan on ix_occupancy_observations_campus_time` (30 index buffers) and computed all 5 grouping sets in 1 pass using `64 kB` of RAM (`8.753 ms`).

### (B) `QueryPredictionCounts` — Exact Pattern Lookup (115,200 rows)

```text
Aggregate  (cost=69.25..69.26 rows=1 width=40) (actual time=0.092..0.092 rows=1 loops=1)
  Buffers: shared hit=17
  ->  Index Scan using ix_occupancy_observations_campus_pattern on occupancy_observations  (actual time=0.058..0.084 rows=16 loops=1)
        Index Cond: ((campus_id = $0) AND (room_code = 'ROOM-01'::text) AND (day_of_week = 1) AND (slot_hour = 10))
        Filter: ((observed_at >= '2026-10-30 00:00:00+00') AND (observed_at < '2026-12-11 00:00:00+00'))
        Buffers: shared hit=17
Planning Time: 0.130 ms
Execution Time: 0.123 ms
```

- **Interpretation:** Direct `Index Scan using ix_occupancy_observations_campus_pattern` touched only **16 rows** out of 115,200 (`0.123 ms`).

### (C) `ClaimDueDeliveries` — `FOR UPDATE OF d SKIP LOCKED` (525 rows: 500 delivered + 25 pending)

```text
Limit  (cost=23.09..23.34 rows=20 width=36) (actual time=0.093..0.103 rows=20 loops=1)
  ->  LockRows  (actual time=0.093..0.101 rows=20 loops=1)
        ->  Sort  (Sort Key: d.next_attempt_at, Memory: 26kB)
              ->  Nested Loop
                    ->  Seq Scan on webhook_subscriptions s (rows=1, buffers=1)
                    ->  Seq Scan on webhook_deliveries d (rows=25, removed=500, buffers=12)
Planning Time: 0.438 ms
Execution Time: 0.126 ms
```

- **Honest planner note:** At 525 rows (12 heap pages total), PostgreSQL's cost-based planner legitimately prefers scanning 12 contiguous in-memory pages (`0.126 ms`) over index-plus-heap hops. As historical `delivered`/`dead` rows grow into the thousands, our partial index `ix_webhook_deliveries_pending (status, next_attempt_at) WHERE status IN ('pending', 'failed')` becomes cheaper than a table scan and PostgreSQL switches to an `Index Scan` automatically.
