# Benchmarking against real vLLM servers (milestone 6)

Everything here runs on one Linux machine with NVIDIA GPUs: the vLLM
servers, and the gateway and load generator beside them, so network
latency doesn't land in TTFT. It needs vLLM (`pip install vllm`), Go
(the version in `go.mod`), Python 3 and curl.

Two goals:

1. Repeat the policy comparison with real servers.
2. Check the fake backend's cost model against reality, by measuring a
   real server in the fake backend's terms and re-running the same
   sweeps on fake backends set to match.

## Hardware

- **Best: one GPU per server** (e.g. 4 GPUs for 4 servers). Each backend
  then has its own compute, as in production.
- **Cheaper: several servers on one GPU** (`GPUS=0`, `MEM=0.2` each).
  The cache-routing logic is exercised the same way, but the servers
  share the GPU's compute: one server's long prefill slows the others.
  Say so next to any result from this setup.

A small model keeps this cheap; the gateway doesn't care about the
model. The default is `Qwen/Qwen2.5-0.5B-Instruct` (32k context, a chat
template that accepts tools).

## Steps

In bash (zsh doesn't split `$TRACE_FLAGS` into separate flags):

```bash
# 1. Start the servers. Prints BACKENDS=... and logs each KV cache size.
N=4 GPUS=0,1,2,3 bench/vllm/serve.sh bench/vllm/logs
source bench/vllm/logs/backends.env

# 2. A trace vLLM will accept: its model name, tool_choice "none" (vLLM
#    refuses tools otherwise unless tool parsing is on) and ignore_eos
#    (replies exactly max_tokens long, as with the fake backend).
TRACE_FLAGS="-seed 1 -sessions 200 -concurrent-sessions 32 -model kv-model -tool-choice none -ignore-eos"
go run ./cmd/tracegen $TRACE_FLAGS -o traces/vllm.jsonl

# 3. Check every server before spending time on a run.
for u in $(echo "$BACKENDS" | tr ',' '\n' | cut -d= -f2); do
  go run ./cmd/preflight -backend "$u" -trace traces/vllm.jsonl || break
done

# 4. Measure one server's speed (also gives fake backend settings).
go run ./cmd/calibrate -backend "$(echo "$BACKENDS" | cut -d, -f1 | cut -d= -f2)" -model kv-model \
  -out bench/results/$(date +%F)-vllm-calibrate

# 5. Policy sweeps. INDEX is preflight's suggested -index-blocks.
for p in roundrobin leastload-requests prefix; do
  BACKENDS=$BACKENDS TRACE_FLAGS="$TRACE_FLAGS" GATEWAY_FLAGS="-index-blocks $INDEX" \
    bench/run_sweep.sh $p bench/results/$(date +%F)-vllm-$p 2 4 8 16 24
done
```

Notes:

- **Rates.** The ones above are placeholders: pick them from a first
  coarse round-robin sweep so the last one or two are past saturation.
- **Cold caches.** `run_sweep.sh` resets every server's cache before
  each rate (this is why the servers need `VLLM_SERVER_DEV_MODE=1`) and
  stops if a reset fails.
- **Cache hit rate.** If vLLM leaves the per-request `cached_tokens` empty
  (preflight warns), use the `backend_cache_hit_rate_with_warmup` column,
  from vLLM's own counters.
- **Long-context trace.** Probably too long for a 32k model once real
  tokens are counted. Preflight says how much context the longest
  request needs.
- **Time.** At these rates one policy's sweep takes about 10–15
  minutes, plus model loading. Measured run times will replace this
  estimate.

## Comparing the fake backend with reality

`calibrate` fits the fake backend's model to the real server:

| what | fake backend | measured by |
|---|---|---|
| time per uncached prompt token | `-prefill-per-token` | slope of cold TTFT vs prompt size |
| fixed cost per request | none | intercept of that line |
| time per output token | `-decode-per-token`, the same at any load | decode time at 1, 4, 8, 16, 32 requests at once |
| cache capacity | `-cache-blocks` | vLLM's KV cache size / real-per-estimated tokens / 16 |
| requests at once | `-max-concurrency` | vLLM's `--max-num-seqs` |

Then re-run step 5 with fake backends set to match:

```sh
BACKEND_FLAGS="<fakebackend_flags from calibrate's summary.json> -max-concurrency 16 -cache-blocks $INDEX" \
  TRACE_FLAGS="$TRACE_FLAGS" GATEWAY_FLAGS="-index-blocks $INDEX" \
  bench/run_sweep.sh prefix bench/results/$(date +%F)-vllm-fake-prefix 2 4 8 16 24
```

and compare the two sweeps policy by policy: TTFT p50/p99, the rate at
which each saturates, the hit rate, and above all whether the policies
rank the same way. Where they differ, the calibration's decode-vs-load
curve and fixed cost are the first suspects; write down what differs and
why in `bench/README.md`, as for every other result.
