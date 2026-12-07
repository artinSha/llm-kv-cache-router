#!/usr/bin/env bash
# Start a pool of vLLM servers for the benchmarks (see bench/VLLM.md).
#
# Usage: bench/vllm/serve.sh <log_dir>
#
# Starts N servers, spread over the GPUs listed in GPUS, waits until all
# are healthy, and prints the BACKENDS value for run_sweep.sh. Stop them
# with: kill $(cat <log_dir>/pids)
#
# Every server gets the settings a fair benchmark needs:
#   VLLM_SERVER_DEV_MODE=1      serves POST /reset_prefix_cache, so each
#                               run can start with empty caches
#   --enable-prefix-caching     the feature being routed for
#   --enable-prompt-tokens-details   cached_tokens in each reply's usage
#   --max-num-seqs              requests run at once (the fake backend's
#                               -max-concurrency); more wait in vLLM's queue
#   --served-model-name         the name the trace asks for
set -euo pipefail

LOG=${1:?usage: serve.sh <log_dir>}
MODEL=${MODEL:-Qwen/Qwen2.5-0.5B-Instruct}
NAME=${NAME:-kv-model}         # model name in requests (tracegen -model)
N=${N:-4}                      # servers
GPUS=${GPUS:-0}                # GPUs to use, e.g. 0,1,2,3; servers go round-robin
# Share of a GPU's memory per server. With several servers on one GPU the
# shares must add up to less than ~0.9.
MEM=${MEM:-0.2}
MAX_SEQS=${MAX_SEQS:-16}
MAX_LEN=${MAX_LEN:-32768}
FIRST_PORT=${FIRST_PORT:-8001}
HOST=${HOST:-127.0.0.1}
EXTRA=${EXTRA:-""}             # more vllm serve flags

mkdir -p "$LOG"
IFS=, read -r -a gpus <<< "$GPUS"
: > "$LOG/pids"
backends=()
for i in $(seq 0 $((N - 1))); do
  port=$((FIRST_PORT + i))
  gpu=${gpus[$((i % ${#gpus[@]}))]}
  # shellcheck disable=SC2086
  CUDA_VISIBLE_DEVICES=$gpu VLLM_SERVER_DEV_MODE=1 nohup vllm serve "$MODEL" \
    --host "$HOST" --port "$port" --served-model-name "$NAME" \
    --enable-prefix-caching --enable-prompt-tokens-details \
    --gpu-memory-utilization "$MEM" --max-num-seqs "$MAX_SEQS" --max-model-len "$MAX_LEN" \
    --seed "$i" $EXTRA > "$LOG/vllm-$i.log" 2>&1 &
  echo $! >> "$LOG/pids"
  backends+=("b$i=http://$HOST:$port")
  echo "server b$i: GPU $gpu, port $port, log $LOG/vllm-$i.log" >&2
  # Servers sharing a GPU must start one at a time: each measures free
  # memory when it starts.
  if [ "${#gpus[@]}" -lt "$N" ]; then
    for _ in $(seq 600); do
      curl -sf "http://$HOST:$port/health" >/dev/null && break
      kill -0 "$(tail -1 "$LOG/pids")" 2>/dev/null || { echo "b$i exited; see $LOG/vllm-$i.log" >&2; exit 1; }
      sleep 1
    done
  fi
done

for i in $(seq 0 $((N - 1))); do
  url="http://$HOST:$((FIRST_PORT + i))"
  for _ in $(seq 600); do
    curl -sf "$url/health" >/dev/null && break
    sleep 1
  done
  curl -sf "$url/health" >/dev/null || { echo "b$i not healthy after 10 min; see $LOG/vllm-$i.log" >&2; exit 1; }
  # vLLM logs its KV cache size at startup; the gateway's -index-blocks
  # should match it (bench/VLLM.md, preflight).
  grep -h -m1 -i 'KV cache size' "$LOG/vllm-$i.log" >&2 || true
done

echo "all $N servers healthy" >&2
echo "BACKENDS=$(IFS=,; echo "${backends[*]}")" | tee "$LOG/backends.env"
