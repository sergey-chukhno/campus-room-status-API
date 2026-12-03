#!/usr/bin/env bash
set -euo pipefail

# RoomStatusCampus — Background Syncer, Stampede & Outage Resilience Demo/Test Runner
# Runs each test in internal/syncer under Go's race detector (-race) with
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
  if go test -race -v -count=1 -run "^${test_name}$" ./internal/syncer; then
    echo "[RESULT] PASS — $test_name"
    PASSED=$((PASSED + 1))
  else
    echo "[RESULT] FAIL — $test_name"
    FAILED=$((FAILED + 1))
  fi
  echo
}

echo "======================================================================"
echo " RoomStatusCampus — Syncer & Outage Resilience Test Suite (-race)"
echo "======================================================================"
echo

run_case \
  "TestSyncer_StartupSyncWithOverrides" \
  "Startup sync populates both cache tiers, applies optional metadata_overrides, marks health healthy, and fires OnEventsSynced hook."

run_case \
  "TestSyncer_OutagePreservesStaleCacheAndRecovers" \
  "Simulates full Google outage after boot: last-known-good snapshots stay intact, health flips to degraded, and recovery restores healthy."

run_case \
  "TestSyncer_ColdStartOutageReportsUnhealthy" \
  "Simulates Google outage on cold start: cache stays unready and /health honestly reports unhealthy (never pretends ready)."

run_case \
  "TestSyncer_SingleflightPreventsStampede" \
  "Fires 10 simultaneous metadata refreshes and 10 simultaneous events refreshes: proves singleflight collapses each burst to exactly 1 Google call."

run_case \
  "TestSyncer_BackgroundRefreshAndGracefulShutdown" \
  "Verifies non-overlapping background metadata/events tickers refresh periodically and exit cleanly on context cancellation."

echo "======================================================================"
echo " SUMMARY: ${PASSED} passed, ${FAILED} failed"
echo "======================================================================"

if [ "$FAILED" -ne 0 ]; then
  exit 1
fi
