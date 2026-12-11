# RoomStatusCampus API

Live campus room availability, historical occupancy analytics, explainable availability predictions, Server-Sent Events (SSE), and SSRF-safe durable webhooks — built as a single-binary **Go 1.26** modular monolith backed by **Google Workspace** (Admin SDK Directory API + Calendar API) and **PostgreSQL 16**.

---

## Quickstart (One Command with Docker)

```bash
# Start PostgreSQL 16 + API with fake Workspace fixtures & 6-week demo analytics history:
docker compose up --build
# (If port 5433 is already in use on your machine, override it: POSTGRES_PORT=5439 docker compose up --build)
```

Once healthy:
- **Interactive Swagger UI (Light / Dark / Terminal theme):** `http://localhost:8080/docs`
- **Raw OpenAPI 3.0.3 Spec:** `http://localhost:8080/openapi.yaml`
- **Health Check:** `http://localhost:8080/api/v1/health`
- **Postman Collection:** `postman/RoomStatusCampus.postman_collection.json`
- **Default Dev Admin API Key** (only for `/api/v1/admin/*`): `dev-admin-key`

To build, boot, and verify the entire Docker stack automatically:
```bash
./scripts/verify-docker-stack.sh
```

---

## Key Capabilities

| Area | Endpoints / Features | Auth |
|---|---|---|
| **Mandatory JVSI Display Contract** | `GET /api/v1/buildings`, `/rooms` (7 filters + sort), `/rooms/{code}`, `/rooms/{code}/schedule`, `/health` | Public |
| **Interval Search & Alternatives** | `GET /api/v1/rooms/find-available`, `GET /api/v1/rooms/{code}/alternatives` | Public |
| **Analytics & Reporting** | `GET /api/v1/analytics/occupancy`, `/predictions` (explainable, zero ML), `/report?format=csv\|pdf` | Public |
| **Real-Time Push (SSE)** | `GET /api/v1/events/stream?building=&room=` (`room.status_changed`, `closure.created`, `closure.deleted`) | Public |
| **Admin Closures & Overrides** | `POST/GET/DELETE /api/v1/admin/closures`, `PUT/GET/DELETE /api/v1/admin/overrides` | `X-API-Key` / `Bearer` |
| **SSRF-Safe Durable Webhooks** | `POST/GET/DELETE /api/v1/admin/webhooks`, `GET /api/v1/admin/webhooks/{id}/deliveries` (HMAC-SHA256 + `SKIP LOCKED`) | `X-API-Key` / `Bearer` |

All read and admin endpoints support optional multi-campus scoping via `?campus=<slug>` or `X-Campus: <slug>`, defaulting transparently to the primary campus (`is_default = true`) for single-campus JVSI screens.

---

## Local Development (Without Docker for Go)

```bash
# 1. Start PostgreSQL 16
POSTGRES_PORT=5439 docker compose up -d postgres --wait

# 2. Run the API locally
APP_ENV=development \
DATABASE_URL=postgres://campus:campus_dev_password@localhost:5439/campus_room_status?sslmode=disable \
GOOGLE_PROVIDER_MODE=fake \
SEED_DEMO_DATA=true \
ADMIN_API_KEYS=dev-admin-key \
go run ./cmd/server
```

### Tests & Benchmarks

```bash
# Full unit & HTTP test suite with race detector
go test -race ./...

# Full benchmark + PostgreSQL 16 EXPLAIN (ANALYZE, BUFFERS) suite
./scripts/run-benchmarks.sh

# Full Docker image + Compose live HTTP verification
./scripts/verify-docker-stack.sh
```

---

## Documentation Index

- **[docs/architecture.md](docs/architecture.md)** — Modular monolith architecture, lock-free two-tier cache, Google Workspace syncer, 7-table schema, analytics, SSE & webhooks.
- **[docs/security.md](docs/security.md)** — Admin auth, two-stage SSRF protection, HMAC-SHA256 verification, zero-PII/redaction, `gosec`, `govulncheck`, and non-root Docker hardening.
- **[docs/operations.md](docs/operations.md)** — Environment variables, `fake` / `hybrid` / `google` provider modes, retention, troubleshooting, and the **step-by-step Final Demo Playbook**.
- **[docs/testing-and-benchmarks.md](docs/testing-and-benchmarks.md)** — Testing strategy, benchmark testing scenario (scope, honest limits, interpretation), and real measured `testing.B` + PostgreSQL 16 `EXPLAIN (ANALYZE, BUFFERS)` results.
- **[docs/manual-e2e-test-guide.md](docs/manual-e2e-test-guide.md)** — Step-by-step manual Swagger UI testing guide covering every API endpoint and feature.
- **[docs/future-roadmap.md](docs/future-roadmap.md)** — Production roadmap across Campus Management, Security, Deployment & Observability, and Performance & Scale.
- **[docs/adr/](docs/adr/)** — Architecture Decision Records (`ADR-001`, `ADR-002`).
