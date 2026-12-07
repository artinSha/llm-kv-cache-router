#!/usr/bin/env bash
# Kill a backend in the middle of a run and measure the damage.
#
# Usage: bench/run_failover.sh <policy> <out_dir> <rate>
#
#   bench/run_failover.sh prefix bench/results/2026-12-07-failover-prefix 50
#
# Starts NUM_BACKENDS fake backends and a gateway, replays the trace at a
# fixed rate, and KILL_AT seconds in kills backend KILL_INDEX with SIGKILL
# (a crash: no chance to finish requests). If RESTART_AFTER is set, the
# backend is started again that many seconds later, with an empty cache.
# bench/failover.py then turns the per-request results into a timeline.
#
# To compare with and without the gateway's failure handling, run twice:
#   GATEWAY_FLAGS="-health-interval 0 -retries 0"   (handling off)
#   GATEWAY_FLAGS=""                                 (defaults: on)
set -euo pipefail
. "$(dirname "$0")/lib.sh"
keep_awake "$@"

POLICY=${1:?usage: run_failover.sh <policy> <out_dir> <rate>}
OUT=${2:?usage: run_failover.sh <policy> <out_dir> <rate>}
RATE=${3:?usage: run_failover.sh <policy> <out_dir> <rate>}

NUM_BACKENDS=${NUM_BACKENDS:-4}
SEED=${SEED:-1}
WARMUP=${WARMUP:-200}
KILL_AT=${KILL_AT:-15}            # seconds after load starts
KILL_INDEX=${KILL_INDEX:-1}       # which backend (b0, b1, ...)
RESTART_AFTER=${RESTART_AFTER:-}  # seconds after the kill; empty = never
BACKEND_FLAGS=${BACKEND_FLAGS:-"-prefill-per-token 100us -decode-per-token 10ms -max-concurrency 16 -cache-blocks 8192"}
TRACE_FLAGS=${TRACE_FLAGS:-"-seed 1 -sessions 200 -concurrent-sessions 32"}
GATEWAY_FLAGS=${GATEWAY_FLAGS:-""}

now() { python3 -c 'import time; print(f"{time.time():.3f}")'; }

mkdir -p "$OUT"
build_tools fakebackend gateway loadgen tracegen
generate_trace

backends=()
for i in $(seq 0 $((NUM_BACKENDS - 1))); do
  start_fake_backend "$i"
  [ "$i" -eq "$KILL_INDEX" ] && VICTIM_PID=$BACKEND_PID
  backends+=("b$i=$(backend_url "$i")")
done
start_gateway "$OUT/gateway.log" "${backends[@]}"
for i in $(seq 0 $((NUM_BACKENDS - 1))); do
  wait_healthy "$(backend_url "$i")"
done
wait_healthy "http://127.0.0.1:$GATEWAY_PORT"

"$BIN/loadgen" -url "http://127.0.0.1:$GATEWAY_PORT" -trace "$TRACE" \
  -rate "$RATE" -seed "$SEED" -warmup "$WARMUP" -label "$POLICY" \
  -out "$OUT/run" >/dev/null 2>"$OUT/loadgen.log" &
LOADGEN=$!
# loadgen prints "replaying ..." just before it starts sending; times in
# its CSV count from then.
until grep -q replaying "$OUT/loadgen.log" 2>/dev/null; do sleep 0.01; done
LOAD_START=$(now)

sleep "$KILL_AT"
# Take the time first: python takes ~30 ms to start, so reading it after
# the kill would record the kill too late.
KILLED=$(now)
kill -9 "$VICTIM_PID"
echo "killed b$KILL_INDEX" >&2
RESTARTED=null
if [ -n "$RESTART_AFTER" ]; then
  sleep "$RESTART_AFTER"
  start_fake_backend "$KILL_INDEX"
  RESTARTED=$(now)
  echo "restarted b$KILL_INDEX" >&2
fi
wait "$LOADGEN"

cat > "$OUT/meta.json" <<EOF
{
  "policy": "$POLICY",
  "rate": $RATE,
  "num_backends": $NUM_BACKENDS,
  "arrival_seed": $SEED,
  "warmup": $WARMUP,
  "killed_backend": "b$KILL_INDEX",
  "load_start_unix": $LOAD_START,
  "kill_at_s": $(python3 -c "print(round($KILLED - $LOAD_START, 3))"),
  "restart_at_s": $( [ "$RESTARTED" = null ] && echo null || python3 -c "print(round($RESTARTED - $LOAD_START, 3))"),
  "backend_flags": "$BACKEND_FLAGS",
  "trace_flags": "$TRACE_FLAGS",
  "gateway_flags": "$GATEWAY_FLAGS",
$(meta_common)
}
EOF
rm -f "$TRACE"
python3 "$ROOT/bench/failover.py" "$OUT"
check_sleep
