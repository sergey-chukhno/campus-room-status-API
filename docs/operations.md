# Operations Runbook & Final Demo Playbook — RoomStatusCampus

---

## 1. Environment Variables Reference

| Variable | Default | Required | Notes |
|---|---|---|---|
| `APP_ENV` | `development` | No | `development`, `staging`, `production`, `test` |
| `APP_PORT` | `8080` | No | HTTP listen port |
| `LOG_LEVEL` | `info` | No | `debug`, `info`, `warn`, `error` |
| `DATABASE_URL` | — | **Yes** | PostgreSQL 16 DSN (redacted in logs) |
| `ADMIN_API_KEYS` | — | **Yes** | Comma-separated admin API keys (redacted in logs) |
| `GOOGLE_PROVIDER_MODE` | `fake` | No | `fake` (offline/CI), `hybrid` (fake Admin + real Calendar), `google` (full Workspace) |
| `GOOGLE_APPLICATION_CREDENTIALS` | `""` | In `hybrid`/`google` | Path to Service Account JSON key |
| `GOOGLE_DELEGATED_ADMIN_EMAIL` | `""` | In `google` | Workspace admin email for domain-wide delegation |
| `GOOGLE_CUSTOMER_ID` | `my_customer` | No | Google Admin SDK customer ID |
| `GOOGLE_HYBRID_CALENDARS` | `""` | In `hybrid` | Comma-separated `ROOM_CODE=calendarId` mapping |
| `CACHE_METADATA_TTL` | `1h` | No | Minimum `1h` enforced at startup |
| `CACHE_EVENTS_TTL` | `2m` | No | Strictly bounded `1m`–`5m` |
| `ANALYTICS_RETENTION_DAYS` | `90` | No | Hourly retention loop prunes older rows |
| `SEED_DEMO_DATA` | `false` | No | Seeds 6 weeks of weekday demo history (**forbidden in `production`**) |
| `RATE_LIMIT_RPS` / `RATE_LIMIT_BURST` | `20` / `40` | No | Per-IP token-bucket rate limiter |
| `WEBHOOK_ALLOW_HTTP_DEV` | `false` | No | Allows `http://` public URLs in dev (**forbidden in `production`**) |

---

## 2. Deployment & Provider Modes

- **`fake` mode:** Deterministic campus fixtures (`BAT-A`, `BAT-B`, `AMPHI-A`, `LAB-INFO-1`, etc.) — ideal for CI, offline development, and presentations.
- **`hybrid` mode:** Uses fake building/room discovery paired with real Google Calendar API calls via `GOOGLE_HYBRID_CALENDARS=AMPHI-A=mycal@gmail.com,...` (useful with a personal Google account before Workspace domain-wide delegation is provisioned).
- **`google` mode:** Full Google Workspace Admin SDK Directory API + Calendar API using a Service Account with domain-wide delegation (`GOOGLE_APPLICATION_CREDENTIALS` + `GOOGLE_DELEGATED_ADMIN_EMAIL`).

---

## 3. Graceful Shutdown & Health Checks

- On `SIGINT` or `SIGTERM`, the server drains active HTTP connections (10s timeout), cancels `CampusSyncer` refresh loops, stops the hourly analytics retention loop, and drains the webhook `Enqueuer` and `Dispatcher` cleanly via `sync.WaitGroup`.
- Container `HEALTHCHECK` probes `GET /api/v1/health` every 10 seconds.

---

## 4. Reproducible Verification Scripts

```bash
# Build Docker image, boot full Compose stack, verify 200 OK on all key routes, and clean up:
./scripts/verify-docker-stack.sh

# Same check, but leave the stack running at http://localhost:8080/docs for manual browsing:
KEEP_RUNNING=1 ./scripts/verify-docker-stack.sh

# Run full Go testing.B benchmarks + PostgreSQL 16 EXPLAIN (ANALYZE, BUFFERS):
./scripts/run-benchmarks.sh
```

---

## 5. Step-by-Step Final Demo Playbook

Use this exact sequence during live project demos or jury evaluations:

### Part A — Boot the Full Stack in One Command
```bash
KEEP_RUNNING=1 POSTGRES_PORT=5439 ./scripts/verify-docker-stack.sh
```
Confirm all 4 checks print `[PASS]` (`health`, `rooms`, `analytics/occupancy`, `/docs`) and the non-root container user is `uid=10001(appuser)`.

### Part B — JVSI Display Contract & Swagger UI (`http://localhost:8080/docs`)
1. Open **`http://localhost:8080/docs`** (demonstrate the Light / Dark / Terminal theme switcher).
2. Execute **`GET /api/v1/rooms`** and **`GET /api/v1/rooms/AMPHI-A/schedule`** without authentication (confirm public JVSI read access).
3. Execute **`GET /api/v1/rooms/find-available`** and **`GET /api/v1/rooms/AMPHI-A/alternatives`**.

### Part C — Historical Analytics, Explainable Predictions & PDF/CSV Export
1. Execute **`GET /api/v1/analytics/occupancy`** (shows seeded 6-week summary, `by_room`, `by_building`, `by_hour`, `by_day_of_week`).
2. Execute **`GET /api/v1/analytics/predictions?room=AMPHI-A&day_of_week=1&hour=10`** (shows transparent probability, confidence tier, and plain-language explanation) and `day_of_week=0` (shows honest `null` probability with zero samples).
3. Execute **`GET /api/v1/analytics/report?format=pdf`** → click **Download file** and open the generated A4 PDF report.

### Part D — Real-Time SSE + SSRF-Safe Signed Webhook Live Demo
1. Open **`https://play.svix.com`** in a browser tab and copy the generated HTTPS URL.
2. In Swagger UI, click **Authorize** (top right) and enter **`dev-admin-key`**.
3. **Prove SSRF protection (`400`):** Call `POST /api/v1/admin/webhooks` with:
   ```json
   {"url": "https://169.254.169.254/latest/meta-data/", "events": ["closure.created"]}
   ```
   Show the **`400 INVALID_PARAMETERS`** SSRF rejection.
4. **Register live webhook (`201`):** Call `POST /api/v1/admin/webhooks` with your Svix Play URL, `["room.status_changed", "closure.created", "closure.deleted"]`, and `"signing_secret_ref": "demo-secret"`. Point out `"has_signing_secret": true` (secret is never echoed).
5. **Open live SSE terminal:**
   ```bash
   curl -N http://localhost:8080/api/v1/events/stream
   ```
   Show `event: connected` and `: heartbeat`.
6. **Trigger live event:** Call `POST /api/v1/admin/closures` for `AMPHI-A` (`"reason": "Live demo maintenance"`).
7. **Show 3 simultaneous outcomes:**
   - **SSE terminal:** immediately prints `event: closure.created`.
   - **Svix Play tab:** receives signed `POST` (`204`) with `X-RoomStatus-Signature: sha256=...`, `X-RoomStatus-Event: closure.created`, `X-RoomStatus-Delivery`, and zero-PII JSON body.
   - **Swagger `GET /api/v1/admin/webhooks/{id}/deliveries`:** shows `status: "delivered"`, `attempts: 1`, `last_http_status: 204`.

### Part E — Clean Teardown
```bash
POSTGRES_PORT=5439 docker compose down -v
```
