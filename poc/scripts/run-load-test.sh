#!/usr/bin/env bash
# End-to-end load test (docs/design.md section 5.4).
#
# Unlike the storage benchmark, this test runs the whole path: simulated
# devices send JSON over HTTP, the gateway commits groups to SQLite and
# acknowledges, the sync loop uploads to the fake cloud, and the cloud commits
# each record. The link is clean (no injected failures).
#
# It reports, for each load level:
#   - the acknowledged records per second that the devices achieved,
#   - the acknowledgment latency per request (p50, p95, p99, max),
#   - the delivery latency per lane, from record creation to the cloud commit,
#   - the CPU use and the peak memory (RSS) of the gateway process, and the CPU
#     use of the fake cloud.
#
# Devices, gateway, and cloud share one machine, so they compete for CPU. The
# numbers show the shape of the system on this machine, not the capacity of
# the target hardware.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
RUN="$ROOT/run/load"
DURATION="${DURATION:-20s}"
WINDOW="${WINDOW:-200ms}"   # the commit window of the design (section 3.2)
GW_ADDR=127.0.0.1:18100
CLOUD_ADDR=127.0.0.1:18101
# name:devices:records per request, with a 50 ms pause between requests. The
# devices wait for each acknowledgment, so the rate also depends on how fast the
# gateway answers: the script reports the rate that the devices reached.
LEVELS="${LEVELS:-low:16:50 model:70:50 3x-model:165:50}"

(cd "$ROOT" && go build -o "$ROOT/bin/poc" ./cmd/poc)
POC="$ROOT/bin/poc"
rm -rf "$RUN" && mkdir -p "$RUN"

pids=()
cleanup() { for p in "${pids[@]:-}"; do kill -9 "$p" 2>/dev/null || true; done; }
trap cleanup EXIT

cpu_seconds() { # cumulative CPU time of a process, from ps "[[dd-]hh:]mm:ss.ss"
  ps -o time= -p "$1" | awk -F: '{ s = 0; for (i = 1; i <= NF; i++) s = s * 60 + $i; print s }'
}

for level in $LEVELS; do
  IFS=: read -r name devices batch <<<"$level"
  dir="$RUN/$name"; mkdir -p "$dir"
  "$POC" cloud -addr "$CLOUD_ADDR" -db "$dir/cloud.db" >"$dir/cloud.log" 2>&1 &
  CLOUD=$!; pids+=("$CLOUD")
  "$POC" gateway -addr "$GW_ADDR" -db "$dir/gateway.db" -cloud "http://$CLOUD_ADDR" \
    -commit-window "$WINDOW" -queue 1024 >"$dir/gateway.log" 2>&1 &
  GW=$!; pids+=("$GW")
  sleep 1
  cpu0="$(cpu_seconds "$GW")"; ccpu0="$(cpu_seconds "$CLOUD")"; t0="$(date +%s)"
  "$POC" devices -gateway "http://$GW_ADDR" -devices "$devices" -batch "$batch" -interval 50ms \
    -duration "$DURATION" -acked "$dir/acked.log" >"$dir/devices.log" 2>&1 &
  DEV=$!; pids+=("$DEV")
  peak=0
  while kill -0 "$DEV" 2>/dev/null; do
    rss="$(ps -o rss= -p "$GW" | tr -d ' ')"
    [ "${rss:-0}" -gt "$peak" ] && peak="$rss"
    sleep 1
  done
  cpu1="$(cpu_seconds "$GW")"; ccpu1="$(cpu_seconds "$CLOUD")"; t1="$(date +%s)"
  for _ in $(seq 1 60); do
    case "$(curl -fsS "http://$GW_ADDR/stats" || true)" in *'"batches":0,'*) break ;; esac
    sleep 1
  done
  echo "== $name: $devices devices x $batch records per request, commit window $WINDOW"
  grep -E 'throughput|ack latency' "$dir/devices.log" | sed 's/^devices: //'
  echo "delivery latency to the cloud: $(curl -fsS "http://$CLOUD_ADDR/latency")"
  awk -v c0="$cpu0" -v c1="$cpu1" -v t0="$t0" -v t1="$t1" -v rss="$peak" \
    -v k0="$ccpu0" -v k1="$ccpu1" \
    'BEGIN { printf "gateway: %.0f%% of one core on average, peak RSS %.0f MB. fake cloud: %.0f%% of one core\n", 100 * (c1 - c0) / (t1 - t0), rss / 1024, 100 * (k1 - k0) / (t1 - t0) }'
  kill "$GW" "$CLOUD" 2>/dev/null || true; wait "$GW" "$CLOUD" 2>/dev/null || true
  "$POC" verify -acked "$dir/acked.log" -cloud-db "$dir/cloud.db" | grep -E 'missing in cloud|PASS|FAIL'
done
