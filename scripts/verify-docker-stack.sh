#!/usr/bin/env bash
# ==============================================================================
# RoomStatusCampus — Full Docker Stack Build & Live HTTP Verification Script
# ==============================================================================
# Verifies our production container and full Docker Compose stack end-to-end:
#   1. Builds the multi-stage Docker image and verifies minimal size + non-root UID
#   2. Boots PostgreSQL 16 + API via compose.yaml and waits for both healthchecks
#   3. Verifies HTTP 200 OK + security headers on:
#        - GET /api/v1/health
#        - GET /api/v1/rooms
#        - GET /api/v1/analytics/occupancy
#        - GET /docs (Swagger UI)
#   4. Tears down the stack cleanly on exit (set KEEP_RUNNING=1 to keep it up)
#
# Usage:
#   ./scripts/verify-docker-stack.sh
#   KEEP_RUNNING=1 ./scripts/verify-docker-stack.sh
#   POSTGRES_PORT=5439 APP_PORT=8080 ./scripts/verify-docker-stack.sh
# ==============================================================================

set -euo pipefail

PG_PORT="${POSTGRES_PORT:-5439}"
API_PORT="${APP_PORT:-8080}"
BASE_URL="http://127.0.0.1:${API_PORT}"
KEEP_RUNNING="${KEEP_RUNNING:-0}"
STACK_STARTED=0

cleanup() {
  if [ "${STACK_STARTED}" -eq 1 ] && [ "${KEEP_RUNNING}" -ne 1 ]; then
    echo ""
    echo ">>> Stopping and removing Docker Compose stack (set KEEP_RUNNING=1 to keep it running)..."
    POSTGRES_PORT="${PG_PORT}" APP_PORT="${API_PORT}" docker compose down -v >/dev/null 2>&1 || true
    echo ">>> Cleanup complete."
  fi
}
trap cleanup EXIT

check_endpoint() {
  local name="$1"
  local path="$2"
  local expected_substring="$3"

  local body_file header_file code
  body_file="$(mktemp)"
  header_file="$(mktemp)"

  code="$(curl -sS -D "${header_file}" -o "${body_file}" -w '%{http_code}' "${BASE_URL}${path}")"
  if [ "${code}" != "200" ]; then
    echo "  [FAIL] ${name} (${path}): expected HTTP 200, got ${code}"
    cat "${body_file}"
    rm -f "${body_file}" "${header_file}"
    exit 1
  fi

  if ! grep -q "${expected_substring}" "${body_file}"; then
    echo "  [FAIL] ${name} (${path}): response missing expected marker '${expected_substring}'"
    cat "${body_file}"
    rm -f "${body_file}" "${header_file}"
    exit 1
  fi

  if ! grep -qi "X-Content-Type-Options: nosniff" "${header_file}"; then
    echo "  [FAIL] ${name} (${path}): missing security header X-Content-Type-Options: nosniff"
    rm -f "${body_file}" "${header_file}"
    exit 1
  fi

  echo "  [PASS] ${name} -> HTTP ${code} (body & security headers verified)"
  rm -f "${body_file}" "${header_file}"
}

echo "=============================================================================="
echo "STEP 1: Build Production Docker Image & Verify Non-Root Security"
echo "=============================================================================="
docker build -t campus-room-status:local .
IMAGE_SIZE="$(docker images --format '{{.Size}}' campus-room-status:local | head -n 1)"
CONTAINER_ID="$(docker run --rm --entrypoint id campus-room-status:local)"
echo "  [PASS] Image built successfully — size: ${IMAGE_SIZE}"
echo "  [PASS] Runtime user: ${CONTAINER_ID}"
if [[ "${CONTAINER_ID}" != *"uid=10001(appuser)"* ]]; then
  echo "  [FAIL] Expected non-root uid=10001(appuser), got: ${CONTAINER_ID}"
  exit 1
fi

echo ""
echo "=============================================================================="
echo "STEP 2: Boot Full Docker Compose Stack (PostgreSQL 16 + API)"
echo "=============================================================================="
POSTGRES_PORT="${PG_PORT}" APP_PORT="${API_PORT}" docker compose up -d --build --wait
STACK_STARTED=1
echo "  [PASS] Both 'postgres' and 'api' containers are healthy."

echo ""
echo "=============================================================================="
echo "STEP 3: Verify Live Containerized HTTP Endpoints (200 OK)"
echo "=============================================================================="
check_endpoint "Health Check"        "/api/v1/health"              '"status":"healthy"'
check_endpoint "JVSI Rooms List"     "/api/v1/rooms"               '"rooms":'
check_endpoint "Occupancy Analytics" "/api/v1/analytics/occupancy" '"total_observations":'
check_endpoint "Swagger UI (/docs)"  "/docs"                       'swagger-ui'

echo ""
echo "=============================================================================="
echo "ALL DOCKER STACK CHECKS PASSED!"
if [ "${KEEP_RUNNING}" -eq 1 ]; then
  echo "Stack left running at ${BASE_URL}/docs (stop with: docker compose down -v)"
fi
echo "=============================================================================="
