#!/usr/bin/env bash
# Sweep the request rate for one routing policy against local fake backends.
#
# Usage: bench/run_sweep.sh <policy> <out_dir> [rate ...]
#
#   bench/run_sweep.sh roundrobin bench/results/2026-12-06-roundrobin 10 20 40
#
# For every rate, the backends and gateway are restarted so each run starts
# with cold caches and no leftover queue; runs don't affect each other. The
# trace, arrival seed and backend settings are identical across rates and
# policies; only the policy (and the rate) change.
#
# Settings can be overridden through environment variables (see below);
# whatever is used is recorded in <out_dir>/meta.json.
set -euo pipefail
# Keep the Mac awake for the whole run: in idle sleep every process and
# clock pauses, which distorts the measurements (this happened; see
# bench/README.md). caffeinate is macOS-only; elsewhere this is skipped.
if command -v caffeinate >/dev/null && [ -z "${KV_AWAKE:-}" ]; then
  KV_AWAKE=1 exec caffeinate -i "$0" "$@"
fi

POLICY=${1:?usage: run_sweep.sh <policy> <out_dir> [rate ...]}
OUT=${2:?usage: run_sweep.sh <policy> <out_dir> [rate ...]}
shift 2
RATES=("$@")
[ ${#RATES[@]} -gt 0 ] || RATES=(10 20 40 60 80)

NUM_BACKENDS=${NUM_BACKENDS:-4}
SEED=${SEED:-1}
WARMUP=${WARMUP:-200}
# Fake backend cost model and capacity (fakebackend defaults unless set).
BACKEND_FLAGS=${BACKEND_FLAGS:-"-prefill-per-token 100us -decode-per-token 10ms -max-concurrency 16 -cache-blocks 8192"}
# Trace shape (tracegen defaults unless set).
TRACE_FLAGS=${TRACE_FLAGS:-"-seed 1 -sessions 200 -concurrent-sessions 32"}
# Extra gateway flags, e.g. "-load-factor 1.5" for the prefix policy.
GATEWAY_FLAGS=${GATEWAY_FLAGS:-""}

ROOT=$(cd "$(dirname "$0")/.." && pwd)
START=$(date +%s)  # for the sleep check at the end
BIN="$ROOT/bin"
GATEWAY_PORT=19000
FIRST_BACKEND_PORT=19001

mkdir -p "$BIN" "$OUT"
for cmd in fakebackend gateway loadgen tracegen; do
  go build -o "$BIN/$cmd" "$ROOT/cmd/$cmd"
done

# The trace is regenerated from flags (deterministic) rather than stored.
TRACE="$OUT/trace.jsonl"
# shellcheck disable=SC2086
"$BIN/tracegen" $TRACE_FLAGS -o "$TRACE"

# Record everything needed to reproduce this sweep.
cat > "$OUT/meta.json" <<EOF
{
  "policy": "$POLICY",
  "rates": [$(IFS=,; echo "${RATES[*]}")],
  "num_backends": $NUM_BACKENDS,
  "arrival_seed": $SEED,
  "warmup": $WARMUP,
  "backend_flags": "$BACKEND_FLAGS",
  "trace_flags": "$TRACE_FLAGS",
  "gateway_flags": "$GATEWAY_FLAGS",
  "git_commit": "$(git -C "$ROOT" rev-parse HEAD)$(git -C "$ROOT" diff HEAD --quiet || echo "-dirty")",
  "date": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "machine": "$(uname -sm), $(sysctl -n hw.ncpu 2>/dev/null || nproc) CPUs",
  "go": "$(go version | awk '{print $3}')"
}
EOF

PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do kill "$pid" 2>/dev/null || true; done
  wait 2>/dev/null || true
  PIDS=()
}
trap cleanup EXIT

wait_healthy() {
  for _ in $(seq 100); do
    curl -sf "$1/health" >/dev/null && return 0
    sleep 0.05
  done
  echo "timed out waiting for $1" >&2
  return 1
}

for rate in "${RATES[@]}"; do
  echo "=== $POLICY @ $rate req/s ===" >&2
  backends=()
  for i in $(seq 0 $((NUM_BACKENDS - 1))); do
    port=$((FIRST_BACKEND_PORT + i))
    # shellcheck disable=SC2086
    "$BIN/fakebackend" -addr "127.0.0.1:$port" -seed "$((SEED + i))" $BACKEND_FLAGS 2>/dev/null &
    PIDS+=($!)
    backends+=("b$i=http://127.0.0.1:$port")
  done
  # shellcheck disable=SC2086
  "$BIN/gateway" -addr "127.0.0.1:$GATEWAY_PORT" -policy "$POLICY" $GATEWAY_FLAGS \
    -backends "$(IFS=,; echo "${backends[*]}")" 2>"$OUT/gateway-$rate.log" &
  PIDS+=($!)

  for i in $(seq 0 $((NUM_BACKENDS - 1))); do
    wait_healthy "http://127.0.0.1:$((FIRST_BACKEND_PORT + i))"
  done
  wait_healthy "http://127.0.0.1:$GATEWAY_PORT"

  "$BIN/loadgen" -url "http://127.0.0.1:$GATEWAY_PORT" -trace "$TRACE" \
    -rate "$rate" -seed "$SEED" -warmup "$WARMUP" -label "$POLICY" \
    -out "$OUT/rate-$rate" >/dev/null

  cleanup
done

# The trace is reproducible from trace_flags; don't keep the large copy.
rm -f "$TRACE"
python3 "$ROOT/bench/collect.py" "$OUT"
python3 "$ROOT/bench/check_sleep.py" "$OUT" "$START"
