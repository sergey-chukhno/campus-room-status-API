# Manual E2E Test Scenario Guide (Swagger UI)

This guide walks you step by step through starting **RoomStatusCampus** and manually testing **every single endpoint and feature** directly in **Swagger UI** (`http://localhost:8080/docs`), with copy-pasteable JSON bodies and exact expected outcomes.

---

## 0. Starting the Project

### Option A — One-Command Docker Compose (Recommended)
```bash
# If host port 5433 is free:
docker compose up --build

# If host port 5433 is already occupied by another Postgres instance:
POSTGRES_PORT=5439 docker compose up --build
```

### Option B — Boot + Pre-Verify + Keep Running
```bash
KEEP_RUNNING=1 POSTGRES_PORT=5439 ./scripts/verify-docker-stack.sh
```

Once healthy:
- Open **`http://localhost:8080/docs`** in Chrome/Firefox/Safari.
- Try the **Light | Dark | `>_ Terminal`** theme switcher in the top-right corner (persisted in `localStorage`).
- **Default Admin API Key:** `dev-admin-key` (only needed for `/api/v1/admin/*` routes).

---

## Scenario 1 — Mandatory JVSI Display Endpoints (Public — Do NOT Authorize Yet!)

All JVSI screen endpoints must work **without** clicking **Authorize**:

1. **`GET /api/v1/health`** → Click **Try it out** → **Execute**
   - **Expected:** `200 OK`, `"status": "healthy"`, `"google_admin_api": "connected"`, `"google_calendar_api": "connected"`.
2. **`GET /api/v1/buildings`** → **Execute**
   - **Expected:** `200 OK`, returns discovered buildings (`BAT-A`, `BAT-B`) with floor lists and addresses.
3. **`GET /api/v1/rooms`** → **Execute**
   - **Expected:** `200 OK`, returns all rooms with live `status` (`available`, `occupied`, `upcoming`, or `maintenance`).
   - **Test filters:** set `building` = `BAT-A`, `capacity_min` = `30`, `sort` = `capacity`, `order` = `desc` → **Execute** → verify filtered, descending-capacity list.
4. **`GET /api/v1/rooms/{code}`** → set `code` = `AMPHI-A` → **Execute**
   - **Expected:** `200 OK`, room details + `current_event` / `next_event` + `schedule_today`.
   - **Negative test:** set `code` = `NO-SUCH-ROOM` → **Execute** → expect **`404 ROOM_NOT_FOUND`**.
5. **`GET /api/v1/rooms/{code}/schedule`** → set `code` = `AMPHI-A`, `start` = `2026-12-11`, `end` = `2026-12-12` (`YYYY-MM-DD`) → **Execute**
   - **Expected:** `200 OK`, chronological schedule within the requested window.

---

## Scenario 2 — Interval Search & Alternative-Room Suggestions (Public)

1. **`GET /api/v1/rooms/find-available`** → set `duration` = `1h`, `capacity_min` = `20` → **Execute**
   - **Expected:** `200 OK`, rooms free for the entire requested interval.
2. **`GET /api/v1/rooms/{code}/alternatives`** → set `code` = `AMPHI-A`, `duration` = `1h` → **Execute**
   - **Expected:** `200 OK`, ranked alternative rooms with `score` and human-readable `match_reasons` (e.g., `same_building`, `sufficient_capacity`).

---

## Scenario 3 — Historical Analytics, Explainable Predictions & CSV/PDF Reports (Public)

The Docker Compose stack boots with `SEED_DEMO_DATA=true` (**900 pre-seeded observations** covering 6 weeks of weekday history):

1. **`GET /api/v1/analytics/occupancy`** → leave all fields blank → **Execute**
   - **Expected:** `200 OK`, `summary` (`total_observations`, `occupancy_rate`), `by_room` (busiest first), `by_building`, `by_hour`, `by_day_of_week`.
   - **90-day guard test:** set `from` = `2026-01-01`, `to` = `2026-12-11` → **Execute** → expect **`400 INVALID_PARAMETERS`** (`date range cannot exceed 90 days`).
2. **`GET /api/v1/analytics/predictions`**
   - **Busy lecture slot:** `room` = `AMPHI-A`, `day_of_week` = `1` (Monday), `hour` = `10`, `weeks` = `6` → **Execute** → expect `200 OK`, `availability_probability: 0`, `confidence: "medium"`, and a plain-language `explanation`.
   - **Free morning slot:** `room` = `AMPHI-A`, `day_of_week` = `1`, `hour` = `8` → **Execute** → expect `availability_probability: 1`.
   - **Zero-sample honesty:** `room` = `AMPHI-A`, `day_of_week` = `0` (Sunday), `hour` = `10` → **Execute** → expect `availability_probability: null`, `sample_count: 0`, `confidence: "low"`.
3. **`GET /api/v1/analytics/report`**
   - Set `format` = `csv` → **Execute** → click **Download file** → open in Excel/Sheets (flat 11-column CSV).
   - Set `format` = `pdf` → **Execute** → click **Download file** → open A4 executive PDF report.

---

## Scenario 4 — Admin Authentication, Closures & Metadata Overrides

1. **Verify `401 UNAUTHORIZED` before logging in:**
   - Call `GET /api/v1/admin/closures` without authorizing → expect **`401 UNAUTHORIZED`**.
2. **Authorize in Swagger UI:**
   - Click **Authorize** (top right) → enter **`dev-admin-key`** under **`ApiKeyAuth`** → click **Authorize** → **Close**.
3. **Create an active room closure (`201 Created`):**
   - Call `POST /api/v1/admin/closures` with a window covering **now** (adjust dates to today's UTC date):
     ```json
     {
       "scope_type": "room",
       "target_code": "AMPHI-A",
       "starts_at": "2026-12-11T00:00:00Z",
       "ends_at": "2026-12-11T23:59:00Z",
       "reason": "Manual Swagger E2E test"
     }
     ```
   - Copy the returned `id`.
4. **Verify overlap protection (`409 Conflict`):**
   - Click **Execute** a second time with the same payload → expect **`409 CLOSURE_OVERLAP`**.
5. **Verify live status precedence:**
   - Call `GET /api/v1/rooms/AMPHI-A` → confirm `"status": "maintenance"`!
6. **Delete closure (`204 No Content`):**
   - Call `DELETE /api/v1/admin/closures/{id}` with the copied `id` → expect **`204`**.
   - Re-run `GET /api/v1/rooms/AMPHI-A` → room returns to its normal calendar status.
7. **Metadata Override (`PUT /api/v1/admin/overrides`):**
   - Send:
     ```json
     {
       "entity_type": "room",
       "external_key": "amphi-a@fake.campus.local",
       "code_override": "AMPHI-A",
       "type_override": "Grand Amphitheatre"
     }
     ```
   - Expect `200 OK`, then list via `GET /api/v1/admin/overrides` and delete via `DELETE /api/v1/admin/overrides/{id}`.

---

## Scenario 5 — Real-Time SSE & SSRF-Safe Signed Webhooks

1. **Verify SSRF protection (`400 Bad Request`):**
   - Call `POST /api/v1/admin/webhooks` with:
     ```json
     {
       "url": "https://169.254.169.254/latest/meta-data/",
       "events": ["closure.created"]
     }
     ```
   - Expect **`400 INVALID_PARAMETERS`** (SSRF policy blocks cloud metadata IP).
   - Repeat with `"url": "http://localhost:8080/api/v1/health"` → expect **`400 INVALID_PARAMETERS`**.
2. **Register a live webhook (`201 Created`):**
   - Open **`https://play.svix.com`** in another tab and copy your unique HTTPS URL.
   - Call `POST /api/v1/admin/webhooks`:
     ```json
     {
       "url": "https://play.svix.com/in/<your-svix-id>/",
       "events": ["room.status_changed", "closure.created", "closure.deleted"],
       "signing_secret_ref": "demo-hmac-secret"
     }
     ```
   - Expect `201 Created` with `"has_signing_secret": true` (and confirm `"demo-hmac-secret"` is **NOT** present in the response!). Copy the webhook `id`.
3. **Open a live SSE stream in a terminal:**
   ```bash
   curl -N http://localhost:8080/api/v1/events/stream
   ```
   Confirm `event: connected` appears immediately.
4. **Trigger a live event:**
   - Call `POST /api/v1/admin/closures` for `LAB-INFO-1` → expect `201 Created`.
   - Within ~2 seconds verify **all three**:
     1. **SSE terminal** prints `event: closure.created` with the JSON payload.
     2. **Svix Play browser tab** displays the incoming `POST` with `X-RoomStatus-Event: closure.created`, `X-RoomStatus-Delivery`, and `X-RoomStatus-Signature: sha256=...`.
     3. **Swagger `GET /api/v1/admin/webhooks/{id}/deliveries`** shows `"status": "delivered"`, `"attempts": 1`, `"last_http_status": 204`.
5. **Cleanup:**
   - Delete the test closure (`DELETE /api/v1/admin/closures/{id}` — watch `closure.deleted` fire on SSE & Svix Play!) and delete the webhook (`DELETE /api/v1/admin/webhooks/{id}`).

---

## 6. Stopping the Stack

```bash
# Stop and remove containers + temporary database volume:
POSTGRES_PORT=5439 docker compose down -v
```
