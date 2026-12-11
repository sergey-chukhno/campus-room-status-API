# Future Roadmap — RoomStatusCampus

This roadmap outlines the recommended next phases to evolve **RoomStatusCampus** from its production-ready v1.0 modular monolith into an enterprise-grade, multi-institution campus management platform across four pillars: **Campus Management**, **Security**, **Deployment & Observability**, and **Performance & Scale**.

---

## Roadmap Overview & Priority Matrix

| Phase | Horizon | Focus Area | Key Outcomes |
|---|---|---|---|
| **Phase 1 — Quick Production Wins** | Short-term (1–2 weeks) | Observability, ETag caching, TLS & Webhook Replay Protection | Prometheus `/metrics`, `304 Not Modified` for JVSI screens, `X-RoomStatus-Timestamp` replay guard |
| **Phase 2 — Enterprise Security & Campus Admin** | Medium-term (3–6 weeks) | OIDC/RBAC, Audit Logs, Multi-Campus Provisioning & Recurring Closures | Zero static keys, full actor audit trail, self-service campus onboarding, `RRULE` closures |
| **Phase 3 — High Availability & Multi-Year Scale** | Long-term (1–3 months) | Multi-Replica SSE (`LISTEN/NOTIFY`), DB Partitioning, M365 Adapter, `k6` Load CI | Active-active API replicas (still zero Redis), instant partition drops, Google + Microsoft 365 support |

---

## Pillar 1 — Production Campus Management

### 1.1 Multi-Campus Admin Provisioning API
- **Current state:** Additional campuses and Workspace configs are persisted in PostgreSQL (`campuses`, `google_workspace_configs`), while the default campus is auto-bootstrapped from environment variables.
- **Next step:** Expose admin CRUD endpoints (`/api/v1/admin/campuses`, `/api/v1/admin/campuses/{slug}/workspace-config`) with dynamic `CampusSyncer` hot-start/hot-stop so IT teams can onboard new campus buildings or cities with zero downtime.

### 1.2 Recurring Closures & Academic Calendar Windows
- **Current state:** `closures` supports non-overlapping single time intervals (`starts_at` → `ends_at`).
- **Next step:** Add optional iCalendar `RRULE` recurrence rules (e.g., *"Every Friday 17:00–19:00 lab maintenance"* or semester holiday blocks) evaluated alongside one-off closures in `domain.EvaluateRoom`.

### 1.3 Structured Room Equipment & Accessibility Taxonomy
- **Current state:** Rooms expose `capacity`, `floor`, `building`, and `type`.
- **Next step:** Add structured JSONB/relational attributes (`projector`, `whiteboard`, `wheelchair_accessible`, `power_outlets`, `pc_workstations`) to `metadata_overrides` and expose them as filter parameters on `GET /api/v1/rooms/find-available` and weighted scoring signals in `GET /api/v1/rooms/{code}/alternatives`.

### 1.4 Multi-Provider Calendar Adapters (Microsoft 365 / Exchange)
- **Current state:** `WorkspaceClient` cleanly isolates Google Workspace (`fake`, `hybrid`, `google`).
- **Next step:** Implement a `microsoft365` provider backed by **Microsoft Graph Places + Calendar API** behind the exact same `WorkspaceClient` interface, enabling deployment at campuses using Microsoft Entra / Outlook.

---

## Pillar 2 — Enterprise Security & Governance

### 2.1 OIDC / SSO + Role-Based Access Control (RBAC)
- **Current state:** `/api/v1/admin/*` uses static comma-separated `ADMIN_API_KEYS` with constant-time comparison.
- **Next step:** Support short-lived OIDC JWTs issued by the institution's Identity Provider (Google Workspace OIDC, Keycloak, Microsoft Entra ID) with scoped roles:
  - `viewer`: read analytics & delivery history
  - `campus_admin`: manage closures, overrides, and webhooks for assigned campus(es)
  - `super_admin`: manage global campuses and Workspace credentials

### 2.2 Tamper-Evident Admin Audit Log
- **Current state:** Structured `slog` JSON logs record HTTP requests without PII.
- **Next step:** Add an append-only `admin_audit_logs` table recording `(actor_id, campus_id, action, target_id, before_json, after_json, client_ip, created_at)` for every admin mutation, exportable for compliance audits.

### 2.3 Webhook Replay Protection & Zero-Downtime Secret Rotation
- **Current state:** Outbound webhooks send `X-RoomStatus-Signature: sha256=<hex>` using a single `signing_secret_ref`.
- **Next step:**
  - Include `X-RoomStatus-Timestamp` (Unix epoch) inside the signed message (`HMAC-SHA256(secret, timestamp + "." + rawBody)`) so receivers can reject replayed requests older than 5 minutes.
  - Support a dual-secret overlap window (`current_secret_ref` + `previous_secret_ref`) during key rotation.

### 2.4 Cloud Secret Manager Integration
- **Current state:** Secrets are injected via environment variables and file paths (`GOOGLE_APPLICATION_CREDENTIALS`).
- **Next step:** Support direct `secretmanager://` / Vault references for `DATABASE_URL`, Google Service Account keys, and webhook HMAC secrets with automatic periodic refresh.

---

## Pillar 3 — Production Deployment, Reliability & Observability

### 3.1 Prometheus `/metrics` & OpenTelemetry Instrumentation
- **Next step:** Expose a dedicated internal `/metrics` endpoint and optional OTLP tracing capturing:
  - HTTP RED metrics (Request rate, Error rate, Duration p50/p95/p99 per route)
  - Google Workspace sync latency, error count, and cache staleness age
  - Active SSE client gauge & dropped slow-consumer event counter
  - Webhook queue depth (`pending`/`failed`/`dead`) and delivery latency histogram
- Pair with pre-built Grafana dashboards and alert rules (e.g., alert if `cache_events_age > 10m` or `webhook_dead_count` increases).

### 3.2 Multi-Replica High Availability with PostgreSQL `LISTEN/NOTIFY`
- **Current state:** Our `FOR UPDATE OF d SKIP LOCKED` webhook worker is already safe across multiple API replicas, while `realtime.Broker` is in-process for a single instance.
- **Next step:** Bridge `realtime.Broker` across horizontal API replicas using **PostgreSQL `LISTEN/NOTIFY`** so an admin closure created on Replica A immediately fans out to SSE screens connected to Replica B — achieving full active-active HA while **still requiring zero Redis or Kafka**.

### 3.3 Hardened Production Deployment & Automated Backups
- Deploy behind a TLS-terminating reverse proxy (Caddy, Traefik, Cloud Run, or Kubernetes Ingress) with automatic Let's Encrypt certificates and HSTS.
- Run containers with `read_only: true` root filesystem, `cap_drop: [ALL]`, and `no-new-privileges: true`.
- Enable managed PostgreSQL Point-in-Time Recovery (PITR) and automated weekly restore drills.

---

## Pillar 4 — Performance & Scale

### 4.1 `ETag` / `If-None-Match` (`304 Not Modified`) & Response Compression
- **Next step:** Compute a lightweight version/ETag from `(meta.FetchedAt, events.FetchedAt, latestClosureUpdatedAt)` on `GET /api/v1/buildings` and `GET /api/v1/rooms`. Polling JVSI screens sending `If-None-Match` receive an instant `304 Not Modified` with zero JSON serialization, alongside gzip/brotli compression for full responses.

### 4.2 PostgreSQL Monthly Table Partitioning & Multi-Year Rollups
- **Current state:** `occupancy_observations` stores up to 90 days (~220 MB per 100-room campus) and prunes via hourly `DELETE`.
- **Next step:** Convert `occupancy_observations` to declarative monthly range partitions (`PARTITION BY RANGE (observed_at)`). Expiring a month becomes an instant `DROP TABLE` with zero `VACUUM` overhead. Add optional `occupancy_daily_rollups` if campuses ever want 1–3 year historical trend comparisons.

### 4.3 Automated `k6` Load & Chaos Testing in CI
- **Next step:** Add a nightly `k6` workflow simulating 500+ concurrent JVSI screens + active SSE connections + Google API `429`/`503` fault injection to continuously enforce p99 latency SLAs and stale-cache resilience.
