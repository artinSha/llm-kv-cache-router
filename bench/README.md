# Benchmarks

How routing policies are compared, and what the numbers do and don't mean.
Terms like TTFT, p99 and open-loop are explained in
[docs/GLOSSARY.md](../docs/GLOSSARY.md).

## Running a sweep

```sh
bench/run_sweep.sh <policy> bench/results/<date>-<policy> 10 20 30 40 50 60 80
```

For each rate the script starts fresh fake backends and a fresh gateway, so
every run begins with cold caches. It replays the same trace with the same
arrival seed, so the only things that change are the policy and the rate.
Settings can be overridden with environment variables (`NUM_BACKENDS`,
`SEED`, `WARMUP`, `BACKEND_FLAGS`, `TRACE_FLAGS`, `GATEWAY_FLAGS`).

Each sweep directory contains:

| File | Contents |
|---|---|
| `meta.json` | policy, rates, all flags and seeds, git commit, machine, Go version |
| `rate-<r>.csv` | raw results, one row per request (the source of truth) |
| `rate-<r>.summary.json` | summary computed by loadgen from the raw results |
| `sweep.csv` | the summaries side by side, from `bench/collect.py` |
| `gateway-<r>.log` | gateway log for that run (for `prefix`, ends with its decision counts) |

Traces aren't stored. `tracegen` is deterministic, so `trace_flags` in
`meta.json` regenerates the exact trace.

## Method

- **Open-loop arrivals.** Send times are drawn from a Poisson process
  before the run starts and don't depend on responses. Queueing delay near
  saturation therefore shows up in the latencies instead of slowing the
  generator down.
- **Latency from the scheduled time.** TTFT and end-to-end latency are
  measured from when a request *should* have been sent. `max_send_lag_ms`
  shows how far the generator itself fell behind. If it's large compared
  with TTFT, the run is not trustworthy.
- **Warmup excluded.** The first `WARMUP` requests (default 200) fill caches
  from cold and aren't counted in summaries. They are still in the CSV.
- **TTFT split by kind.** Agent turns and one-shot requests are reported
  separately, since cache-aware routing can help one at the expense of the
  other.
- **Cache hit rate is measured, not estimated.** It's the backends' own
  `cached_tokens / prompt_tokens`, taken from the usage chunk of each
  response.

## Results so far (fake backend)

From `bench/results/2026-12-06-{saturation,longctx}-*`: 4 fake backends
(8192 cache blocks, 16 requests at a time each), trace seed 1, arrival
seed 1, one run per point. The tables below are generated from each
`sweep.csv`. Prefix uses its defaults (load factor 1.25, min match 4).

**Default workload** — TTFT p50 / p99 in ms, cache hit rate

| req/s | roundrobin | leastload-requests | leastload-tokens | prefix |
|---:|---:|---:|---:|---:|
| 40 | 45 / 249, 82% | 45 / 258, 82% | 44 / 239, 82% | 32 / 214, 90% |
| 60 | 45 / 250, 82% | 44 / 257, 82% | 44 / 251, 82% | 32 / 214, 90% |
| 80 | 60 / 286, 82% | 55 / 299, 82% | 64 / 357, 82% | 36 / 321, 91% |
| 90 | 192 / 584, 82% | 192 / 632, 82% | 194 / 678, 82% | 120 / 511, 91% |
| 100 | 1249 / 2154, 82% | 1223 / 2094, 82% | 1256 / 2157, 82% | 814 / 1658, 91% |
| 120 | 2946 / 5231, 82% | 2911 / 5183, 82% | 2948 / 5503, 82% | 2450 / 5089, 92% |

Throughput at the highest rate: roundrobin 86.41, leastload-requests 86.18, leastload-tokens 84.45, prefix 86.16 req/s.

**Long-context workload (`-preset long-context`)** — TTFT p50 / p99 in ms, cache hit rate

| req/s | roundrobin | leastload-requests | leastload-tokens | prefix |
|---:|---:|---:|---:|---:|
| 10 | 168 / 973, 78% | 164 / 972, 78% | 157 / 959, 79% | 88 / 761, 91% |
| 15 | 170 / 974, 78% | 160 / 947, 79% | 157 / 968, 80% | 87 / 825, 91% |
| 20 | 170 / 984, 78% | 165 / 986, 78% | 171 / 992, 79% | 87 / 771, 92% |
| 25 | 327 / 1490, 78% | 276 / 1477, 79% | 344 / 1659, 79% | 113 / 1261, 92% |
| 30 | 5441 / 10285, 78% | 5166 / 9890, 79% | 5477 / 10537, 79% | 2554 / 5484, 93% |

Throughput at the highest rate: roundrobin 25.41, leastload-requests 25.81, leastload-tokens 25.59, prefix 27.33 req/s.

**What the numbers say**

- **Prefix-aware routing raises the cache hit rate** from 82% to 90–92%
  (default) and from 78% to 91–93% (long context). The other policies all
  get about the same hit rate: every backend caches the shared system
  prompts, which are most of each prompt, but not the conversation history.
- **It cuts typical TTFT** while backends have spare capacity: p50 drops
  from ~45 to ~32 ms (default) and ~170 to ~88 ms (long context). Agent
  turns gain most (63 → 32 ms and 222 → 95 ms), since their history is
  what the other policies make backends recompute.
- **It adds capacity only when prompts are long.** On the long-context
  workload it serves 27.3 req/s at a 30 req/s target against 25.4–25.8.
  On the default workload, peak throughput is about the same (90.0 at the
  100 req/s target vs 87.6–87.8, then 86.2 vs 86.4 at 120). There, output
  tokens dominate each request's cost, and caching doesn't save those.
- **Least-loaded doesn't beat round-robin** on either workload. Backends
  are identical and requests are similar in size, so taking turns is
  already balanced.

**Where prefix-aware routing loses**

- **Tail latency for one-shot requests near saturation.** One-shot p99 is
  340 vs 191 ms (default, 80 req/s) and 418 vs 131 ms (long context,
  20 req/s), and overall p99 at 80 req/s is 321 vs 286 ms.
  - Cause: following cache matches leaves load less even (404–463 requests
    per backend vs 435–436 for round-robin at 80 req/s). The load limit is
    relative to the average, so near saturation it still lets a backend
    take more requests than its 16 slots. Requests sent there wait.
  - Evidence, reconstructed from the per-request CSVs (client timestamps,
    so approximate): under both policies, one-shots that arrive at a
    backend with fewer than 16 requests running get their first token in
    at most 46–50 ms. Prefix sent 113 one-shots to full backends against
    75 for round-robin (default, 80 req/s), and they waited longer there:
    p50 110 vs 79 ms.
  - A stricter load limit fixes it; see below.

**Load factor: cache reuse against even load**

Prefix-aware routing at load factors 1.0, 1.25 (default) and 1.5, at the
rates where 1.25 lost (`bench/results/2026-12-06-*-prefix-lf*`, same Go
code as the 1.25 runs). Generated from each `sweep.csv`:

**Default workload** — TTFT p50 / p99 / one-shot p99 in ms, cache hit rate

| req/s | round-robin | prefix, 1.0 | prefix, 1.25 | prefix, 1.5 |
|---:|---:|---:|---:|---:|
| 60 | 45 / 250 / 47, 82% | 36 / 255 / 46, 85% | 32 / 214 / 47, 90% | 32 / 153 / 103, 92% |
| 80 | 60 / 286 / 190, 82% | 38 / 265 / 176, 86% | 36 / 321 / 340, 91% | 80 / 610 / 666, 92% |
| 90 | 192 / 584 / 476, 82% | 105 / 486 / 455, 86% | 120 / 511 / 520, 91% | 568 / 1485 / 1492, 92% |

**Long-context workload** — TTFT p50 / p99 / one-shot p99 in ms, cache hit rate

| req/s | round-robin | prefix, 1.0 | prefix, 1.25 | prefix, 1.5 |
|---:|---:|---:|---:|---:|
| 15 | 170 / 974 / 47, 78% | 102 / 947 / 47, 84% | 87 / 825 / 47, 91% | 85 / 532 / 47, 93% |
| 20 | 170 / 984 / 131, 78% | 101 / 910 / 47, 85% | 87 / 771 / 418, 92% | 88 / 784 / 562, 93% |
| 25 | 327 / 1490 / 1031, 78% | 152 / 1139 / 771, 84% | 113 / 1261 / 1276, 92% | 270 / 1963 / 1830, 93% |

- **1.0 fixes the one-shot tail.** It beats round-robin on every column
  near saturation (default 80 req/s: p99 265 vs 286 ms, one-shot p99 176
  vs 190 ms). It gives up some cache reuse: hit rate ~85% vs ~91%, and
  ~640–740 requests per run are steered away from their best match.
  Median TTFT stays well below round-robin's, though above 1.25's at low
  load (102 vs 87 ms, long context at 15 req/s). At default 60 req/s its
  p99 is 255 vs 250 ms for round-robin, within single-run noise.
- **1.5 loses badly near saturation.** It gains about one point of hit
  rate over 1.25, but at default 90 req/s its TTFT p50 is 568 ms against
  192 ms for round-robin. Letting backends run further above average
  queues more requests behind full backends.
- **At low load, a looser limit helps even the tail**: overall p99 at
  default 60 req/s is 153 ms at 1.5 vs 214 at 1.25 and 255 at 1.0, though
  1.5's one-shot p99 rises (103 vs 46–47 ms).
- So the best setting depends on load. Close to saturation, an even load
  matters more than another few points of hit rate. The default is still
  1.25; changing it, or capping load by backend slots instead of by the
  average, is open.

## Known limitations

- **Fake backend.** Until milestone 6, all numbers come from the fake
  backend's cost model (`prefill_per_token × uncached tokens + decode_per_token
  × output tokens`, with a concurrency cap). It doesn't model batching, so
  concurrent requests don't slow each other's decode; load shows up only as
  queueing for a slot. Absolute numbers aren't GPU numbers. Comparisons
  between policies on the same settings are the point.
- **Fixed conversations.** The trace fixes every turn in advance, assistant
  replies included, so replay can stay open-loop. A real agent waits for a
  reply before sending its next turn. Here, under overload, turn k+1 can
  arrive before turn k has finished.
- **Approximate tokenizer.** The gateway and fake backend share an
  approximate tokenizer, so the fake backend's block boundaries match the
  gateway's exactly. A real vLLM backend tokenizes differently. Milestone 6
  measures how much that costs.
- **Single machine.** Generator, gateway and backends share one machine's
  CPUs. Check `max_send_lag_ms` before trusting a high-rate run.
