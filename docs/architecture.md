# Architecture — RoomStatusCampus

RoomStatusCampus is a **modular monolith** written in Go (`go 1.26.x`) with **PostgreSQL 16** as its sole stateful dependency — intentionally avoiding Redis, message brokers, microservices, and external PDF binaries to keep deployment simple, reliable, and sub-millisecond fast.

---

## 1. High-Level Component Diagram

```text
                    ┌──────────────────────────────┐
                    │   JVSI Display Screens &     │
                    │   Admin / Dashboard Clients  │
                    └──────────────┬───────────────┘
                                   │ HTTP / SSE
                                   ▼
┌──────────────────────────────────────────────────────────────────────┐
│ internal/httpapi (chi/v5)                                            │
│  Middleware: Recover -> SecurityHeaders -> BodyLimit(1MiB)           │
│              -> IPRateLimiter -> RequestLog -> CampusMiddleware      │
│  Public:  /buildings, /rooms*, /health, /analytics/*, /events/stream │
│  Admin:   /admin/closures*, /admin/overrides*, /admin/webhooks*      │
│  Docs:    /docs (Swagger UI), /openapi.yaml (embedded OpenAPI 3.0.3) │
└───────┬──────────────────┬──────────────────┬──────────────────┬─────┘
        │                  │                  │                  │
        ▼                  ▼                  ▼                  ▼
┌──────────────┐  ┌────────────────┐  ┌──────────────┐  ┌──────────────┐
│internal/room │  │internal/closure│  │internal/     │  │internal/     │
│Live status,  │  │Non-overlapping │  │analytics     │  │realtime &    │
│search &      │  │closures with   │  │Recorder,     │  │webhook       │
│alternatives  │  │advisory locks  │  │Stats, Predict│  │Broker, SSE,  │
└──────┬───────┘  └───────┬────────┘  │CSV & PDF     │  │SSRF & Worker │
       │                  │           └──────┬───────┘  └──────┬───────┘
       ▼                  │                  │                 │
┌──────────────────┐      │                  │                 │
│ internal/cache   │      │                  │                 │
│ Lock-free atomic │      │                  │                 │
│ Metadata (1h+) & │      │                  │                 │
│ Events (1–5m)    │      │                  │                 │
└────────▲─────────┘      │                  │                 │
         │                │                  │                 │
┌────────┴─────────┐      ▼                  ▼                 ▼
│ internal/syncer  │  ┌────────────────────────────────────────────────┐
│ singleflight +   │  │ internal/storage (pgx/v5 + goose/v3 embedded)  │
│ stale-on-outage  │  │ PostgreSQL 16 — 7 tables                       │
└────────▲─────────┘  └────────────────────────────────────────────────┘
         │
┌────────┴──────────────────┐
│ internal/googleworkspace  │
│ fake | hybrid | google    │
│ (Admin SDK + Calendar API)│
└───────────────────────────┘
```

---

## 2. Two-Tier Lock-Free Cache & Resilience (`internal/cache`, `internal/syncer`)

JVSI display screens must never hit Google APIs directly or break during a Google outage:

- **Tier 1 — Metadata Snapshot (`CACHE_METADATA_TTL >= 1h`):** Buildings and rooms discovered dynamically from Google Admin SDK Directory API (merged with optional per-campus `metadata_overrides`).
- **Tier 2 — Events Snapshot (`CACHE_EVENTS_TTL` 1–5m, default `2m`):** Calendar events fetched via `events.list` (required for `title` and `organizer`).
- **Lock-Free Reads (`atomic.Pointer`):** Snapshots are immutable once constructed and swapped atomically, delivering `0.21 ns/op` and `0 allocs/op` under parallel multi-core reads.
- **Stampede & Outage Protection:** `golang.org/x/sync/singleflight` deduplicates concurrent refreshes; if Google APIs fail, the last known valid snapshot is preserved rather than evicted.

---

## 3. PostgreSQL 16 Schema (7 Tables)

Embedded SQL migrations (`internal/storage/migrations/00001_initial_schema.sql`) run automatically at startup:

1. `campuses` — Multi-campus registry (`slug`, IANA `timezone`, single `is_default = true` partial unique index).
2. `google_workspace_configs` — Per-campus provider mode, delegated admin email, and TTL constraints.
3. `metadata_overrides` — Optional building/room metadata overrides when Workspace fields are opaque.
4. `closures` — Administrative room/building maintenance periods protected against overlaps by `pg_advisory_xact_lock`.
5. `occupancy_observations` — 15-minute bucketed historical snapshots (`UNIQUE (campus_id, room_code, observed_at)`) with composite indexes `ix_occupancy_observations_campus_time` and `ix_occupancy_observations_campus_pattern`.
6. `webhook_subscriptions` — SSRF-validated outbound webhook targets & subscribed event types.
7. `webhook_deliveries` — Durable delivery queue (`UNIQUE (subscription_id, event_id)`) with partial index `ix_webhook_deliveries_pending` (`WHERE status IN ('pending', 'failed')`).

---

## 4. Analytics, Predictions & Reporting (`internal/analytics`)

- **Write Path (`Recorder`):** Hooks into `syncer.OnEventsSynced`, truncates timestamps to 15-minute buckets (`now.Truncate(15m)`), computes `day_of_week`/`slot_hour` in campus-local time, and upserts all rooms in a single `pgx.Batch` round-trip. An hourly loop prunes rows older than `ANALYTICS_RETENTION_DAYS` (default `90`).
- **Read Path (`Service`):**
  - `GET /api/v1/analytics/occupancy` executes a **single-pass PostgreSQL `GROUPING SETS`** query computing overall, per-room, per-building, per-hour, and per-weekday stats (bounded to 90 days).
  - `GET /api/v1/analytics/predictions` computes a zero-ML historical free-rate probability (`(available + upcoming) / sample_count`) with honest sample-size confidence tiers (`low` < 4, `medium` 4–11, `high` ≥ 12) and a plain-language explanation.
  - `GET /api/v1/analytics/report?format=csv|pdf` reuses `GetOccupancyStats` to render a flat 11-column CSV (`encoding/csv`) or a pure-Go A4 PDF (`github.com/go-pdf/fpdf`).

---

## 5. Real-Time Events & Durable Webhooks (`internal/realtime`, `internal/webhook`)

- **`Detector` + `Broker`:** Diffs `prevEvents` vs `newEvents` on every sync (silent on cold start, respects active closure precedence) to publish `room.status_changed`, and hooks into `closure.Service` to publish `closure.created`/`closure.deleted`.
- **SSE (`GET /api/v1/events/stream`):** Uses bounded non-blocking subscriber channels (`64`), clears the 30s server `WriteTimeout` via `http.NewResponseController`, sends periodic `: heartbeat` keepalives, and unsubscribes cleanly on disconnect.
- **Durable Webhooks:** `Worker.RunEnqueuer` subscribes to `Broker` and persists rows idempotently into `webhook_deliveries`. `Worker.RunDispatcher` claims batches using atomic `FOR UPDATE OF d SKIP LOCKED` with a 60-second lease (releasing DB locks before HTTP I/O) and retries with exponential backoff (`30s -> 2m -> 10m -> 30m -> dead`).
