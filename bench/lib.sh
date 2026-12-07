# Shared setup for the benchmark scripts. Source it right after
# `set -euo pipefail`, then call keep_awake "$@" first thing:
#
#   . "$(dirname "$0")/lib.sh"
#   keep_awake "$@"

ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN="$ROOT/bin"
RUN_START=$(date +%s) # for check_sleep at the end
GATEWAY_PORT=19000
FIRST_BACKEND_PORT=19001 # fake backend i listens on FIRST_BACKEND_PORT + i

# keep_awake re-runs the script under caffeinate, so the Mac doesn't go to
# idle sleep mid-run: in sleep every process and clock pauses, which
# distorts the measurements (this happened; see bench/README.md). It can't
# stop sleep from closing the lid; check_sleep catches that. macOS only;
# elsewhere it does nothing.
keep_awake() {
  if command -v caffeinate >/dev/null && [ -z "${KV_AWAKE:-}" ]; then
    KV_AWAKE=1 exec caffeinate -i "$0" "$@"
  fi
}

# check_sleep warns, and writes $OUT/SLEPT.txt, if the Mac slept or was
# in DarkWake (lid closed, no display) during the run.
check_sleep() {
  python3 "$ROOT/bench/check_sleep.py" "$OUT" "$RUN_START"
}

# build_tools builds the named commands (cmd/<name>) into $BIN.
build_tools() {
  mkdir -p "$BIN"
  for cmd in "$@"; do
    go build -o "$BIN/$cmd" "$ROOT/cmd/$cmd"
  done
}

# generate_trace writes the trace for $TRACE_FLAGS to $TRACE. It's
# regenerated from the flags (deterministic) rather than stored, so
# delete it at the end.
generate_trace() {
  TRACE="$OUT/trace.jsonl"
  # shellcheck disable=SC2086
  "$BIN/tracegen" $TRACE_FLAGS -o "$TRACE"
}

# Processes started by the script, stopped by cleanup (also on exit).
PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do kill "$pid" 2>/dev/null || true; done
  wait 2>/dev/null || true
  PIDS=()
}
trap cleanup EXIT

# backend_url i is fake backend i's address.
backend_url() {
  echo "http://127.0.0.1:$((FIRST_BACKEND_PORT + $1))"
}

# start_fake_backend i starts fake backend i with $BACKEND_FLAGS, and
# sets BACKEND_PID.
start_fake_backend() {
  # shellcheck disable=SC2086
  "$BIN/fakebackend" -addr "127.0.0.1:$((FIRST_BACKEND_PORT + $1))" -seed "$((SEED + $1))" $BACKEND_FLAGS 2>/dev/null &
  BACKEND_PID=$!
  PIDS+=("$BACKEND_PID")
}

# start_gateway <log> <id=url>... starts the gateway for $POLICY with
# $GATEWAY_FLAGS in front of the given backends.
start_gateway() {
  local log=$1
  shift
  # shellcheck disable=SC2086
  "$BIN/gateway" -addr "127.0.0.1:$GATEWAY_PORT" -policy "$POLICY" $GATEWAY_FLAGS \
    -backends "$(IFS=,; echo "$*")" 2>"$log" &
  PIDS+=($!)
}

# wait_healthy url waits up to 10 s for url/health to answer.
wait_healthy() {
  for _ in $(seq 200); do
    curl -sf "$1/health" >/dev/null && return 0
    sleep 0.05
  done
  echo "timed out waiting for $1" >&2
  return 1
}

# meta_common prints the meta.json fields every run records, so it can be
# reproduced: the commit (-dirty if there were uncommitted changes), the
# date, the machine and the Go version.
meta_common() {
  cat <<EOF
  "git_commit": "$(git -C "$ROOT" rev-parse HEAD)$(git -C "$ROOT" diff HEAD --quiet || echo "-dirty")",
  "date": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "machine": "$(uname -sm), $(sysctl -n hw.ncpu 2>/dev/null || nproc) CPUs",
  "go": "$(go version | awk '{print $3}')"
EOF
}
