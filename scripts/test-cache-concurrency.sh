#!/usr/bin/env bash
set -euo pipefail

# RoomStatusCampus — Cache Concurrency & Snapshot Integrity Demo/Test Runner
# Runs each test in internal/cache under Go's race detector (-race) with
# clear descriptions of what is being verified.

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

PASSED=0
FAILED=0

run_case() {
  local test_name="$1"
  local description="$2"

  echo "======================================================================"
  echo "[LAUNCH] $test_name"
  echo "[VERIFY] $description"
  echo "----------------------------------------------------------------------"
  if go test -race -v -count=1 -run "^${test_name}$" ./internal/cache; then
    echo "[RESULT] PASS — $test_name"
    PASSED=$((PASSED + 1))
  else
    echo "[RESULT] FAIL — $test_name"
    FAILED=$((FAILED + 1))
  fi
  echo
}

echo "======================================================================"
echo " RoomStatusCampus — Cache Concurrency & Integrity Test Suite (-race)"
echo "======================================================================"
echo

run_case \
  "TestCampusCache_ConcurrentReadsAndAtomicSwaps" \
  "16 concurrent readers + 4 concurrent writers swapping atomic.Pointer snapshots: verifies zero data races and zero torn/partial reads."

run_case \
  "TestCampusCache_TTLAndWindowCoverage" \
  "Verifies mandatory TTL expiration boundaries (metadata >= 60m, events 1-5m) and cached schedule window coverage."

run_case \
  "TestCampusCache_HealthTransitionsAndStalePreservation" \
  "Verifies cold-start unhealthy -> healthy -> degraded on Google failure (preserving last-known-good snapshot) -> healthy recovery."

run_case \
  "TestRegistry_MultiCampusIsolation" \
  "Verifies Registry isolates per-campus caches and health states so Campus B outage never degrades Campus A."

echo "======================================================================"
echo " SUMMARY: ${PASSED} passed, ${FAILED} failed"
echo "======================================================================"

if [ "$FAILED" -ne 0 ]; then
  exit 1
fi
