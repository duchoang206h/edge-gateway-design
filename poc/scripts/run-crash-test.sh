#!/usr/bin/env bash
# Crash and outage test for the store-and-forward path.
#
# Simulated devices push data with at-least-once retries while the gateway is
# killed with SIGKILL repeatedly and the fake cloud rejects uploads, loses
# acknowledgments, and goes fully offline for a while. At the end every record
# a device saw acknowledged must be in the cloud exactly once (duplicates are
# absorbed) and no batch sequence number may be missing.
#
# This tests process crashes only. SIGKILL leaves the OS page cache intact, so
# it does not test power loss; see design.md section 7 for that test.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
RUN="$ROOT/run/crash"
KILLS="${KILLS:-15}"
DURATION="${DURATION:-60s}"
GW_ADDR=127.0.0.1:18080
CLOUD_ADDR=127.0.0.1:18081

(cd "$ROOT" && go build -o "$ROOT/bin/poc" ./cmd/poc)
POC="$ROOT/bin/poc"
rm -rf "$RUN" && mkdir -p "$RUN"

pids=()
cleanup() { for p in "${pids[@]:-}"; do kill -9 "$p" 2>/dev/null || true; done; }
trap cleanup EXIT

start_cloud() {
  "$POC" cloud -addr "$CLOUD_ADDR" -db "$RUN/cloud.db" -fail-rate 0.1 -drop-ack-rate 0.05 >>"$RUN/cloud.log" 2>&1 &
  CLOUD=$!; pids+=("$CLOUD")
}
start_gateway() {
  "$POC" gateway -addr "$GW_ADDR" -db "$RUN/gateway.db" -cloud "http://$CLOUD_ADDR" >>"$RUN/gateway.log" 2>&1 &
  GW=$!; pids+=("$GW")
}

start_cloud
"$POC" devices -gateway "http://$GW_ADDR" -duration "$DURATION" -acked "$RUN/acked.log" >>"$RUN/devices.log" 2>&1 &
DEV=$!; pids+=("$DEV")

for i in $(seq 1 "$KILLS"); do
  start_gateway
  sleep "$((RANDOM % 3 + 1)).$((RANDOM % 10))"
  if [ "$i" -eq $((KILLS / 2)) ]; then
    echo "round $i: cloud offline for 10s"
    kill -9 "$CLOUD"; wait "$CLOUD" 2>/dev/null || true
    sleep 10
    start_cloud
  fi
  kill -9 "$GW"; wait "$GW" 2>/dev/null || true
  echo "round $i: gateway killed"
done

start_gateway
echo "waiting for devices to finish"
wait "$DEV"

echo "waiting for the gateway backlog to drain"
for _ in $(seq 1 120); do
  backlog="$(curl -fsS "http://$GW_ADDR/stats" || echo '{"batches":-1}')"
  case "$backlog" in *'"batches":0,'*) break ;; esac
  sleep 1
done
echo "gateway backlog: $backlog"

kill "$GW" "$CLOUD"; wait "$GW" "$CLOUD" 2>/dev/null || true
"$POC" verify -acked "$RUN/acked.log" -cloud-db "$RUN/cloud.db"
