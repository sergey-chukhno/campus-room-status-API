# ADR-002: Architecture, Cache, Multi-Campus, and Data Model

- **Status:** Accepted
- **Date:** 2026-12-02
- **Decision Makers:** Project Owner & Architecture Review

## Context

RoomStatusCampus must deliver a reliable, low-latency, multi-campus room availability API backed by Google Workspace within a two-week timeframe, while avoiding premature distributed infrastructure (no microservices, Kubernetes, Redis, or message brokers).

## Architectural Decision: Modular Monolith

The application is structured as a single Go binary with clearly separated internal packages and a single PostgreSQL 16 database:

```text
cmd/server/              # Application wiring, startup sync, graceful shutdown
internal/
  config/                # Typed environment configuration and validation
  domain/                # Core models and pure room status calculation
  googleworkspace/       # WorkspaceClient interface, Google SDK impl, Fake & Hybrid modes
  cache/                 # Per-campus two-tier immutable snapshot cache
  syncer/                # Startup sync, bounded background refresh, status diffing
  storage/               # PostgreSQL repositories (pgxpool) and SQL migrations
  room/                  # List/filter/sort, detail, schedule, advanced search, alternatives
  closure/               # Administrative room/building closures
  analytics/             # Occupancy recorder, SQL stats, pattern prediction, CSV/PDF reports
  events/                # Lightweight in-process non-blocking event bus
  realtime/              # Campus-scoped SSE hub with bounded clients and queues
  webhook/               # Subscription CRUD, SSRF-safe delivery, retries, idempotency
  httpapi/               # chi router, mandatory /api/v1 handlers, middleware, error envelope
```

## Google Workspace Integration & Metadata Mapping

Official Google Admin SDK Directory API (`v1`) schemas were verified:
- `resources.buildings` natively provides `buildingId`, `buildingName`, `address`, and `floorNames[]`.
- `resources.calendars` natively provides `resourceId`, `resourceName`, `resourceEmail`, `buildingId`, `floorName`, `capacity`, `resourceType`, and `resourceCategory`.
- Google Calendar API `events.list` (with `singleEvents=true`, `orderBy=startTime`, and `fields=...` projection) is used instead of `freebusy.query` alone because the mandatory `/api/v1` contract requires event `title` and `organizer`.

**Mapping strategy:**
1. **Google Admin SDK is the primary source of truth** (zero DB rows required for dynamic discovery).
2. **Deterministic fallbacks in code** handle optional/opaque fields (`room.code` from `resourceId` or slugified `resourceName`; `room.type` from `resourceType` or mapped `resourceCategory`).
3. **Optional `metadata_overrides` table** allows an administrator to override messy `room_code`, `type`, `address`, or `floors` per campus without hardcoding anything.

**Provider modes** (switched purely via configuration):
- `fake`: `FakeWorkspaceClient` for CI and offline development.
- `hybrid`: Static/fake resource discovery + live Google Calendar API (for testing with personal Google accounts without a Workspace org).
- `google`: Full Google Admin SDK + Google Calendar API for production Google Workspace.

## Two-Tier Immutable Snapshot Cache

Per campus, two immutable snapshots are stored behind `atomic.Pointer`:
- **Metadata snapshot** (buildings & rooms): TTL >= 60 minutes.
- **Events snapshot** (room events window): TTL 1–5 minutes (default 2 minutes).

**Guarantees:**
- Readers perform lock-free snapshot reads and never observe partial updates.
- Background refresh builds and validates a complete snapshot before atomically swapping the pointer.
- `singleflight.Group` prevents concurrent duplicate refreshes and cache stampedes per `(campus, tier)`.
- On Google outage, the last-known-good snapshot is preserved (`200 OK` on reads) while `/api/v1/health` reports `google_*_api_connected: false` and `status: "degraded"`. `503` is returned only when no snapshot has ever been loaded (cold start outage) or for an uncached out-of-window schedule request during an outage.

## Multi-Campus Model

Basic multi-campus support inside one application and one database:
- Default single-campus consumers (JVSI screens) omit any campus parameter and automatically resolve to the default campus (`is_default = true`).
- Multi-campus consumers pass `?campus=<slug>` (or `X-Campus: <slug>` header; query parameter takes precedence).
- Campus scope is enforced across cache keys, sync loops, closures, analytics queries, SSE subscriptions, and webhooks.

## Real-Time & Webhooks

- **SSE only** (`GET /api/v1/events/stream`) for campus display screens; WebSockets are omitted because there is no bidirectional requirement.
- **Webhooks** use PostgreSQL-backed delivery rows (`webhook_deliveries`) processed by a bounded in-process worker pool (exponential backoff retries, `X-Webhook-Id` idempotency, HMAC-SHA256 signatures, and DNS/IP SSRF blocking).

## Relational Data Model (7 Tables)

Transient cache data is not duplicated in PostgreSQL. Only durable state is persisted:

1. `campuses` — campus identity, slug, timezone, `is_default`.
2. `google_workspace_configs` — per-campus provider mode, `customer_id`, `domain`, `delegated_admin_email`, `credentials_ref` (env/file reference only; never raw secrets), TTL settings.
3. `metadata_overrides` — optional per-campus overrides for building/room metadata.
4. `closures` — administrative room/building closure periods (always override calendar availability to `maintenance`).
5. `occupancy_observations` — 15-minute bucketed historical observations (`UNIQUE(campus_id, room_code, observed_at)`), retained for 90 days (configurable) for occupancy stats and explainable pattern-based availability prediction.
6. `webhook_subscriptions` — campus-scoped webhook targets, subscribed events, signing secret reference, active flag.
7. `webhook_deliveries` — asynchronous delivery queue, retry state, `UNIQUE(subscription_id, event_id)` idempotency, last status/error.

## Consequences

- Keeps the operational footprint to two containers (`app` + `postgres:16-alpine`).
- Preserves 100% compatibility with JVSI display screens while cleanly supporting all additional project features.
- Single-instance in-memory cache and SSE hub are sufficient for campus scale; horizontal scaling is explicitly out of scope for this two-week project.
