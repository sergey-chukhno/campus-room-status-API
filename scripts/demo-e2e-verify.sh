#!/usr/bin/env bash
# ==============================================================================
# RoomStatusCampus — 6-Stage Live End-to-End Docker Compose Demo Verification
# ==============================================================================
# Boots the real production Docker Compose stack (PostgreSQL 16 + Go API) and
# verifies every milestone (M1-M6) live over real HTTP:
#   Stage 1: Container health, /api/v1/health, security headers, Swagger UI
#   Stage 2: Mandatory public JVSI display endpoints + search & alternatives
#   Stage 3: Admin auth (401), closures CRUD (201/409/204), live maintenance flip
#   Stage 4: Analytics stats, explainable predictions (normal + null), CSV & PDF
#   Stage 5: SSRF blocking (400), HMAC webhook registration, live SSE + delivery
#   Stage 6: Automatic clean teardown (set KEEP_RUNNING=1 to keep stack running)
#
# Usage:
#   ./scripts/demo-e2e-verify.sh
#   KEEP_RUNNING=1 ./scripts/demo-e2e-verify.sh
# ==============================================================================

set -euo pipefail

PG_PORT="${POSTGRES_PORT:-5439}"
API_PORT="${APP_PORT:-8080}"
ADMIN_KEY="${ADMIN_API_KEYS:-dev-admin-key}"
BASE_URL="http://127.0.0.1:${API_PORT}"
KEEP_RUNNING="${KEEP_RUNNING:-0}"
STACK_STARTED=0
SSE_PID=""
TMP_DIR="$(mktemp -d)"

cleanup() {
  if [ -n "${SSE_PID}" ]; then
    kill "${SSE_PID}" >/dev/null 2>&1 || true
  fi
  rm -rf "${TMP_DIR}"
  if [ "${STACK_STARTED}" -eq 1 ] && [ "${KEEP_RUNNING}" -ne 1 ]; then
    echo ""
    echo ">>> [Stage 6] Tearing down Docker Compose stack..."
    POSTGRES_PORT="${PG_PORT}" APP_PORT="${API_PORT}" docker compose down -v >/dev/null 2>&1 || true
    echo ">>> Cleanup complete."
  fi
}
trap cleanup EXIT

assert_status() {
  local label="$1"
  local expected="$2"
  local actual="$3"
  local body_file="${4:-}"
  if [ "${actual}" != "${expected}" ]; then
    echo "  [FAIL] ${label}: expected HTTP ${expected}, got ${actual}"
    if [ -n "${body_file}" ] && [ -f "${body_file}" ]; then
      cat "${body_file}"
      echo ""
    fi
    exit 1
  fi
  echo "  [PASS] ${label} (HTTP ${actual})"
}

assert_contains() {
  local label="$1"
  local file="$2"
  local needle="$3"
  if ! grep -q "${needle}" "${file}"; then
    echo "  [FAIL] ${label}: missing expected content '${needle}'"
    cat "${file}"
    echo ""
    exit 1
  fi
}

echo "=============================================================================="
echo "STAGE 1: Boot Production Compose Stack & Verify Security Baseline"
echo "=============================================================================="
POSTGRES_PORT="${PG_PORT}" APP_PORT="${API_PORT}" ADMIN_API_KEYS="${ADMIN_KEY}" \
  docker compose up -d --build --wait >/dev/null
STACK_STARTED=1
echo "  [PASS] PostgreSQL 16 and API containers are healthy."

code="$(curl -sS -D "${TMP_DIR}/h1.txt" -o "${TMP_DIR}/b1.json" -w '%{http_code}' "${BASE_URL}/api/v1/health")"
assert_status "GET /api/v1/health" "200" "${code}" "${TMP_DIR}/b1.json"
assert_contains "health status" "${TMP_DIR}/b1.json" '"status":"healthy"'
assert_contains "X-Content-Type-Options" "${TMP_DIR}/h1.txt" "X-Content-Type-Options: nosniff"
assert_contains "X-Frame-Options" "${TMP_DIR}/h1.txt" "X-Frame-Options: DENY"

code="$(curl -sS -o "${TMP_DIR}/docs.html" -w '%{http_code}' "${BASE_URL}/docs")"
assert_status "GET /docs (Swagger UI)" "200" "${code}"
assert_contains "Swagger UI" "${TMP_DIR}/docs.html" "swagger-ui"

code="$(curl -sS -o "${TMP_DIR}/spec.yaml" -w '%{http_code}' "${BASE_URL}/openapi.yaml")"
assert_status "GET /openapi.yaml" "200" "${code}"

echo ""
echo "=============================================================================="
echo "STAGE 2: Mandatory JVSI Public Contract + Search & Alternatives (No Auth)"
echo "=============================================================================="
# Build an active window [now - 1h, now + 2h] in UTC for search/closures, plus YYYY-MM-DD for /schedule.
START_UTC="$(python3 -c 'import datetime; print((datetime.datetime.now(datetime.timezone.utc)-datetime.timedelta(hours=1)).strftime("%Y-%m-%dT%H:%M:%SZ"))')"
END_UTC="$(python3 -c 'import datetime; print((datetime.datetime.now(datetime.timezone.utc)+datetime.timedelta(hours=2)).strftime("%Y-%m-%dT%H:%M:%SZ"))')"
TODAY_DATE="$(python3 -c 'import datetime; print(datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%d"))')"
TOMORROW_DATE="$(python3 -c 'import datetime; print((datetime.datetime.now(datetime.timezone.utc)+datetime.timedelta(days=1)).strftime("%Y-%m-%d"))')"

for endpoint in \
  "/api/v1/buildings" \
  "/api/v1/rooms" \
  "/api/v1/rooms/AMPHI-A" \
  "/api/v1/rooms/AMPHI-A/schedule?start=${TODAY_DATE}&end=${TOMORROW_DATE}" \
  "/api/v1/rooms/find-available?duration=1h" \
  "/api/v1/rooms/AMPHI-A/alternatives?duration=1h"; do
  code="$(curl -sS -o "${TMP_DIR}/jvsi.json" -w '%{http_code}' "${BASE_URL}${endpoint}")"
  assert_status "GET ${endpoint}" "200" "${code}" "${TMP_DIR}/jvsi.json"
done

echo ""
echo "=============================================================================="
echo "STAGE 3: Admin Auth (401), Closures Lifecycle (201/409/204) & Maintenance Flip"
echo "=============================================================================="
code="$(curl -sS -o /dev/null -w '%{http_code}' "${BASE_URL}/api/v1/admin/closures")"
assert_status "GET /api/v1/admin/closures without API key -> 401" "401" "${code}"

CLOSURE_BODY="{\"scope_type\":\"room\",\"target_code\":\"AMPHI-A\",\"starts_at\":\"${START_UTC}\",\"ends_at\":\"${END_UTC}\",\"reason\":\"E2E live maintenance\"}"
code="$(curl -sS -X POST "${BASE_URL}/api/v1/admin/closures" \
  -H "Content-Type: application/json" -H "X-API-Key: ${ADMIN_KEY}" \
  -d "${CLOSURE_BODY}" -o "${TMP_DIR}/cl.json" -w '%{http_code}')"
assert_status "POST /api/v1/admin/closures (AMPHI-A)" "201" "${code}" "${TMP_DIR}/cl.json"
CLOSURE_ID="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "${TMP_DIR}/cl.json")"

code="$(curl -sS -X POST "${BASE_URL}/api/v1/admin/closures" \
  -H "Content-Type: application/json" -H "X-API-Key: ${ADMIN_KEY}" \
  -d "${CLOSURE_BODY}" -o "${TMP_DIR}/cl_dup.json" -w '%{http_code}')"
assert_status "POST overlapping closure -> 409 CLOSURE_OVERLAP" "409" "${code}" "${TMP_DIR}/cl_dup.json"

code="$(curl -sS -o "${TMP_DIR}/amphi_maint.json" -w '%{http_code}' "${BASE_URL}/api/v1/rooms/AMPHI-A")"
assert_status "GET /api/v1/rooms/AMPHI-A during active closure" "200" "${code}" "${TMP_DIR}/amphi_maint.json"
assert_contains "AMPHI-A flipped to maintenance" "${TMP_DIR}/amphi_maint.json" '"status":"maintenance"'
echo "  [PASS] AMPHI-A live status confirmed as 'maintenance'"

code="$(curl -sS -X DELETE "${BASE_URL}/api/v1/admin/closures/${CLOSURE_ID}" \
  -H "X-API-Key: ${ADMIN_KEY}" -w '%{http_code}')"
assert_status "DELETE /api/v1/admin/closures/${CLOSURE_ID}" "204" "${code}"

echo ""
echo "=============================================================================="
echo "STAGE 4: Historical Analytics, Explainable Predictions & CSV/PDF Reports"
echo "=============================================================================="
code="$(curl -sS -o "${TMP_DIR}/occ.json" -w '%{http_code}' "${BASE_URL}/api/v1/analytics/occupancy")"
assert_status "GET /api/v1/analytics/occupancy" "200" "${code}" "${TMP_DIR}/occ.json"
assert_contains "seeded occupancy stats" "${TMP_DIR}/occ.json" '"by_room":'

code="$(curl -sS -o "${TMP_DIR}/pred1.json" -w '%{http_code}' "${BASE_URL}/api/v1/analytics/predictions?room=AMPHI-A&day_of_week=1&hour=10")"
assert_status "GET /api/v1/analytics/predictions (weekday)" "200" "${code}" "${TMP_DIR}/pred1.json"
assert_contains "prediction explanation" "${TMP_DIR}/pred1.json" '"explanation":'

code="$(curl -sS -o "${TMP_DIR}/pred0.json" -w '%{http_code}' "${BASE_URL}/api/v1/analytics/predictions?room=AMPHI-A&day_of_week=0&hour=10")"
assert_status "GET /api/v1/analytics/predictions (Sunday -> null prob)" "200" "${code}" "${TMP_DIR}/pred0.json"
assert_contains "honest null probability" "${TMP_DIR}/pred0.json" '"availability_probability":null'

code="$(curl -sS -o "${TMP_DIR}/report.csv" -w '%{http_code}' "${BASE_URL}/api/v1/analytics/report?format=csv")"
assert_status "GET /api/v1/analytics/report?format=csv" "200" "${code}"
assert_contains "CSV 11-column header" "${TMP_DIR}/report.csv" "section,building_code,room_code,slot_hour,day_of_week"

code="$(curl -sS -o "${TMP_DIR}/report.pdf" -w '%{http_code}' "${BASE_URL}/api/v1/analytics/report?format=pdf")"
assert_status "GET /api/v1/analytics/report?format=pdf" "200" "${code}"
if ! head -c 5 "${TMP_DIR}/report.pdf" | grep -q '%PDF-'; then
  echo "  [FAIL] PDF report missing %PDF- header"
  exit 1
fi
echo "  [PASS] PDF report starts with valid %PDF- binary signature"

echo ""
echo "=============================================================================="
echo "STAGE 5: Real-Time SSE Stream + SSRF-Safe Signed Webhooks"
echo "=============================================================================="
code="$(curl -sS -X POST "${BASE_URL}/api/v1/admin/webhooks" \
  -H "Content-Type: application/json" -H "X-API-Key: ${ADMIN_KEY}" \
  -d '{"url":"https://169.254.169.254/latest/meta-data/","events":["closure.created"]}' \
  -o "${TMP_DIR}/ssrf1.json" -w '%{http_code}')"
assert_status "POST SSRF metadata URL -> 400 blocked" "400" "${code}" "${TMP_DIR}/ssrf1.json"

code="$(curl -sS -X POST "${BASE_URL}/api/v1/admin/webhooks" \
  -H "Content-Type: application/json" -H "X-API-Key: ${ADMIN_KEY}" \
  -d '{"url":"http://localhost:8080/api/v1/health","events":["closure.created"]}' \
  -o "${TMP_DIR}/ssrf2.json" -w '%{http_code}')"
assert_status "POST SSRF localhost URL -> 400 blocked" "400" "${code}" "${TMP_DIR}/ssrf2.json"

code="$(curl -sS -X POST "${BASE_URL}/api/v1/admin/webhooks" \
  -H "Content-Type: application/json" -H "X-API-Key: ${ADMIN_KEY}" \
  -d '{"url":"https://postman-echo.com/post","events":["closure.created","closure.deleted"],"signing_secret_ref":"e2e-demo-secret"}' \
  -o "${TMP_DIR}/wh.json" -w '%{http_code}')"
assert_status "POST valid HTTPS webhook -> 201" "201" "${code}" "${TMP_DIR}/wh.json"
assert_contains "has_signing_secret true" "${TMP_DIR}/wh.json" '"has_signing_secret":true'
if grep -q "e2e-demo-secret" "${TMP_DIR}/wh.json"; then
  echo "  [FAIL] Signing secret leaked in HTTP response!"
  exit 1
fi
echo "  [PASS] Webhook secret redacted from HTTP response"
WEBHOOK_ID="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "${TMP_DIR}/wh.json")"

# Open live SSE stream in background, trigger a closure, and verify both SSE and Webhook queue react!
curl -sN "${BASE_URL}/api/v1/events/stream" > "${TMP_DIR}/sse.log" &
SSE_PID="$!"
sleep 1

code="$(curl -sS -X POST "${BASE_URL}/api/v1/admin/closures" \
  -H "Content-Type: application/json" -H "X-API-Key: ${ADMIN_KEY}" \
  -d "{\"scope_type\":\"room\",\"target_code\":\"LAB-INFO-1\",\"starts_at\":\"${START_UTC}\",\"ends_at\":\"${END_UTC}\",\"reason\":\"SSE+Webhook E2E trigger\"}" \
  -o "${TMP_DIR}/cl2.json" -w '%{http_code}')"
assert_status "POST closure to trigger live SSE + Webhook" "201" "${code}" "${TMP_DIR}/cl2.json"
CLOSURE2_ID="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "${TMP_DIR}/cl2.json")"

sleep 3
kill "${SSE_PID}" >/dev/null 2>&1 || true
SSE_PID=""

assert_contains "SSE connected event" "${TMP_DIR}/sse.log" "event: connected"
assert_contains "SSE closure.created event" "${TMP_DIR}/sse.log" "event: closure.created"
echo "  [PASS] Live SSE stream received 'connected' and 'closure.created' frames"

code="$(curl -sS "${BASE_URL}/api/v1/admin/webhooks/${WEBHOOK_ID}/deliveries" \
  -H "X-API-Key: ${ADMIN_KEY}" -o "${TMP_DIR}/deliv.json" -w '%{http_code}')"
assert_status "GET /api/v1/admin/webhooks/${WEBHOOK_ID}/deliveries" "200" "${code}" "${TMP_DIR}/deliv.json"
assert_contains "Webhook delivery recorded" "${TMP_DIR}/deliv.json" '"event_type":"closure.created"'
echo "  [PASS] Durable webhook delivery row recorded for 'closure.created'"

curl -sS -X DELETE "${BASE_URL}/api/v1/admin/closures/${CLOSURE2_ID}" -H "X-API-Key: ${ADMIN_KEY}" >/dev/null
code="$(curl -sS -X DELETE "${BASE_URL}/api/v1/admin/webhooks/${WEBHOOK_ID}" -H "X-API-Key: ${ADMIN_KEY}" -w '%{http_code}')"
assert_status "DELETE /api/v1/admin/webhooks/${WEBHOOK_ID}" "204" "${code}"

echo ""
echo "=============================================================================="
echo "ALL 6 END-TO-END DEMO VERIFICATION STAGES PASSED!"
if [ "${KEEP_RUNNING}" -eq 1 ]; then
  echo "Stack left running at ${BASE_URL}/docs (stop with: POSTGRES_PORT=${PG_PORT} docker compose down -v)"
fi
echo "=============================================================================="
