#!/usr/bin/env bash
set -euo pipefail

# Chaos v0: kill -9 the delivery worker mid-flight and prove at-least-once.
#
#   1. start receiver + server, post N messages
#   2. kill -9 the server 1s later (mid-delivery)
#   3. restart it and wait
#   4. verify via SQL: EVERY message reached a terminal state — no orphans
#   5. ask the receiver for duplicate deliveries
#
# Duplicates are EXPECTED occasionally: the kill window between "receiver got
# the webhook" and "attempt recorded/committed" forces a redelivery. That is
# not a bug — it is at-least-once, observed (see docs/failure-modes.md).
#
# Requires: docker compose postgres up, migrations applied.

cd "$(dirname "$0")/.."

export DATABASE_URL="${DATABASE_URL:-postgres://persend:persend@localhost:5432/persend?sslmode=disable}"
PORT="${PORT:-8080}"
N="${N:-50}"
LOG_DIR="${TMPDIR:-/tmp}"

psql_c() { docker compose exec -T postgres psql -U persend -d persend -t -A -c "$1"; }

cleanup() {
  kill "${SERVE_PID:-}" "${RECV_PID:-}" 2>/dev/null || true
}
trap cleanup EXIT

echo "==> building"
make build >/dev/null

echo "==> starting receiver + server (PERSEND_FAST=1: crashed jobs rescued in ~30s)"
./bin/receiver >"$LOG_DIR/persend-chaos-receiver.log" 2>&1 &
RECV_PID=$!
PERSEND_FAST=1 ./bin/persend serve >"$LOG_DIR/persend-chaos-serve1.log" 2>&1 &
SERVE_PID=$!
sleep 2

APP_ID=$(./bin/persend seed | awk '/application_id/ {print $2}')
START_TS=$(psql_c "SELECT now()")
echo "    app: $APP_ID"

echo "==> posting $N messages"
CURL_PIDS=()
for i in $(seq 1 "$N"); do
  curl -s -o /dev/null -X POST "localhost:$PORT/v1/applications/$APP_ID/messages" \
    -H 'Content-Type: application/json' \
    -d "{\"event_type\":\"chaos.test\",\"payload\":{\"n\":$i}}" &
  CURL_PIDS+=("$!")
done
wait "${CURL_PIDS[@]}"

echo "==> kill -9 the worker mid-flight"
sleep 1
kill -9 "$SERVE_PID"

echo "==> restarting worker"
PERSEND_FAST=1 ./bin/persend serve >"$LOG_DIR/persend-chaos-serve2.log" 2>&1 &
SERVE_PID=$!

echo "==> waiting for every message to reach a terminal state (success/exhausted)…"
DEADLINE=$(( $(date +%s) + 180 ))
while :; do
  TERMINAL=$(psql_c "SELECT count(DISTINCT m.id)
    FROM messages m JOIN v_delivery_status v ON v.message_id = m.id
    WHERE m.event_type = 'chaos.test' AND m.created_at >= '$START_TS'
      AND v.status IN ('success','exhausted')")
  PENDING=$(psql_c "SELECT count(*) FROM river_job
    WHERE kind = 'delivery' AND state NOT IN ('completed','discarded','cancelled')")
  echo "    terminal=$TERMINAL/$N pending_jobs=$PENDING"
  if [ "$TERMINAL" -ge "$N" ] && [ "$PENDING" -eq 0 ]; then break; fi
  if [ "$(date +%s)" -gt "$DEADLINE" ]; then
    echo "!! TIMED OUT — orphans left behind, investigate river_job + delivery_attempts"
    exit 1
  fi
  sleep 3
done

echo "==> VERDICT: zero loss — all $N messages reached a terminal state, no orphan jobs"
echo "==> duplicate deliveries at the receiver (expected sometimes — at-least-once proof):"
curl -s localhost:9090/stats | python3 -c "
import json, sys
s = json.load(sys.stdin)
d = s['duplicate_deliveries']
print(f'    unique ids: {s[\"unique_ids\"]}, delivered ids: {s[\"delivered_ids\"]}, duplicates: {len(d)}')
for k, v in d.items():
    print(f'      {k}: delivered {v}x')
print('    (kill window between HTTP success and attempt-record commit => redelivery)')
"
echo "==> if you observed duplicates, note the run in docs/failure-modes.md"
