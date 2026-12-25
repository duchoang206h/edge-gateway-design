#!/usr/bin/env bash
# Update and rollback test (docs/design.md section 4.9, ADR-008).
#
# This script plays the update agent. Devices push data the whole time. The
# gateway starts as version 1, and then the agent tries three updates to
# version 2 on the same local store:
#
#   1. Version 2 accepts and commits data but never uploads it (fault "stall").
#      The health check fails, and the agent rolls back to version 1.
#   2. Version 2 crashes 2 s after it starts (fault "crash"). The agent sees
#      that the process is gone and rolls back to version 1.
#   3. Version 2 is healthy for the whole health window. The agent confirms it.
#
# Version 2 migrates the store to schema 2 in the first attempt, so both
# rollbacks run version 1 on a store that version 2 wrote. At the end, every
# record that a device saw acknowledged must be in the cloud, and no batch
# sequence number may be missing.
#
# One binary stands for both releases: the -version flag selects the schema
# that the build writes. HEALTH_WINDOW stands for the 10 minutes of the design.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
RUN="$ROOT/run/update"
DURATION="${DURATION:-45s}"
HEALTH_WINDOW="${HEALTH_WINDOW:-6}"
GW_ADDR=127.0.0.1:18090
CLOUD_ADDR=127.0.0.1:18091

(cd "$ROOT" && go build -o "$ROOT/bin/poc" ./cmd/poc)
POC="$ROOT/bin/poc"
rm -rf "$RUN" && mkdir -p "$RUN"

pids=()
cleanup() { for p in "${pids[@]:-}"; do kill -9 "$p" 2>/dev/null || true; done; }
trap cleanup EXIT

start_gateway() { # version fault
  "$POC" gateway -addr "$GW_ADDR" -db "$RUN/gateway.db" -cloud "http://$CLOUD_ADDR" \
    -version "$1" -fault "$2" >>"$RUN/gateway.log" 2>&1 &
  GW=$!; pids+=("$GW")
}
clean_stops=0
stop_gateway() { # a running gateway gets SIGTERM, and it must stop cleanly
  if ! kill -0 "$GW" 2>/dev/null; then wait "$GW" 2>/dev/null || true; return; fi
  kill -TERM "$GW"
  local status=0
  wait "$GW" 2>/dev/null || status=$?
  if [ "$status" -ne 0 ]; then echo "FAIL: the gateway did not stop cleanly (exit $status)"; exit 1; fi
  clean_stops=$((clean_stops + 1))
}
health() { curl -fsS "http://$GW_ADDR/health" 2>/dev/null; }

wait_healthy() { # the old version must come back healthy after a rollback
  for _ in $(seq 1 20); do
    if health >/dev/null; then return 0; fi
    sleep 0.5
  done
  echo "FAIL: version 1 is not healthy after the rollback"; exit 1
}

rollbacks=0; confirmed=0
update_to_v2() { # fault
  echo "update: stop version 1, start version 2 (fault: ${1:-none})"
  stop_gateway
  start_gateway 2 "$1"
  sleep 1
  local reason=""
  for _ in $(seq 1 "$HEALTH_WINDOW"); do
    if ! kill -0 "$GW" 2>/dev/null; then reason="process exited"; break; fi
    h="$(curl -sS "http://$GW_ADDR/health" 2>/dev/null || true)"
    case "$h" in *'"ok":true'*) ;; *) reason="health check failed: ${h:-no answer}"; break ;; esac
    sleep 1
  done
  if [ -z "$reason" ]; then
    echo "update: version 2 confirmed after ${HEALTH_WINDOW}s: $(health)"
    confirmed=$((confirmed + 1))
    return
  fi
  echo "update: $reason, roll back to version 1"
  stop_gateway
  start_gateway 1 ""
  wait_healthy
  echo "update: version 1 is back: $(health)"
  rollbacks=$((rollbacks + 1))
}

"$POC" cloud -addr "$CLOUD_ADDR" -db "$RUN/cloud.db" -fail-rate 0.1 -drop-ack-rate 0.05 >>"$RUN/cloud.log" 2>&1 &
CLOUD=$!; pids+=("$CLOUD")
start_gateway 1 ""
"$POC" devices -gateway "http://$GW_ADDR" -duration "$DURATION" -acked "$RUN/acked.log" >>"$RUN/devices.log" 2>&1 &
DEV=$!; pids+=("$DEV")

sleep 5
update_to_v2 stall
sleep 3
update_to_v2 crash
sleep 3
update_to_v2 ""

echo "waiting for devices to finish"
wait "$DEV"
echo "waiting for the gateway backlog to drain"
for _ in $(seq 1 120); do
  h="$(health || true)"
  case "$h" in *'"backlog_batches":0,'*) break ;; esac
  sleep 1
done
echo "gateway: $h"
stop_gateway
kill "$CLOUD"; wait "$CLOUD" 2>/dev/null || true

if [ "$rollbacks" -ne 2 ] || [ "$confirmed" -ne 1 ]; then
  echo "FAIL: want 2 rollbacks and 1 confirmed update, got $rollbacks and $confirmed"; exit 1
fi
echo "updates: 2 rolled back, 1 confirmed. Graceful stops on SIGTERM: $clean_stops"
"$POC" verify -acked "$RUN/acked.log" -cloud-db "$RUN/cloud.db"
