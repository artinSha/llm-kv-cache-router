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

The figures in `bench/plots/` are drawn from these raw results by
`python3 bench/plot.py` (standard library only). Regenerate them rather
than editing them.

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

From `bench/results/2026-12-06-*`: 4 fake backends (8192 cache blocks,
16 requests at a time each), trace seed 1, arrival seed 1, one run per
point. Tables are generated from each `sweep.csv`. "prefix (1.0,
default)" is prefix-aware routing at its default load factor; the 1.25
column is the earlier default, kept for comparison.

**Default workload**: TTFT p50 / p99 in ms, cache hit rate

| req/s | round-robin | least-loaded (requests) | least-loaded (tokens) | prefix (1.0, default) | prefix (1.25) |
|---:|---:|---:|---:|---:|---:|
| 40 | 45 / 249, 82% | 44 / 258, 82% | 44 / 239, 82% | 36 / 252, 86% | 32 / 214, 90% |
| 60 | 45 / 250, 82% | 44 / 257, 82% | 44 / 251, 82% | 36 / 242, 86% | 32 / 214, 90% |
| 80 | 60 / 286, 82% | 55 / 299, 82% | 64 / 357, 82% | 38 / 267, 86% | 36 / 321, 91% |
| 90 | 192 / 584, 82% | 192 / 632, 82% | 194 / 678, 82% | 115 / 516, 85% | 120 / 511, 91% |
| 100 | 1249 / 2154, 82% | 1223 / 2094, 82% | 1256 / 2157, 82% | 1034 / 1757, 85% | 814 / 1658, 91% |
| 120 | 2946 / 5231, 82% | 2911 / 5183, 82% | 2948 / 5503, 82% | 2704 / 4843, 85% | 2450 / 5089, 92% |

Throughput (req/s) at the two highest rates: round-robin 87.56, 86.41; least-loaded (requests) 87.82, 86.18; least-loaded (tokens) 87.28, 84.45; prefix (1.0, default) 88.64, 87.44; prefix (1.25) 90.04, 86.16.

**Long-context workload (`-preset long-context`)**: TTFT p50 / p99 in ms, cache hit rate

| req/s | round-robin | least-loaded (requests) | least-loaded (tokens) | prefix (1.0, default) | prefix (1.25) |
|---:|---:|---:|---:|---:|---:|
| 10 | 168 / 973, 78% | 164 / 972, 78% | 157 / 959, 79% | 99 / 926, 85% | 88 / 761, 91% |
| 15 | 169 / 975, 78% | 160 / 947, 79% | 157 / 968, 80% | 102 / 900, 85% | 87 / 825, 91% |
| 20 | 170 / 984, 78% | 165 / 986, 78% | 171 / 992, 79% | 100 / 960, 85% | 87 / 771, 92% |
| 25 | 327 / 1490, 78% | 276 / 1477, 79% | 344 / 1659, 79% | 144 / 1092, 85% | 113 / 1261, 92% |
| 30 | 5441 / 10285, 78% | 5166 / 9890, 79% | 5477 / 10537, 79% | 4169 / 7584, 85% | 2589 / 6056, 93% |

Throughput (req/s) at the two highest rates: round-robin 24.37, 25.41; least-loaded (requests) 24.67, 25.81; least-loaded (tokens) 24.48, 25.59; prefix (1.0, default) 24.59, 26.63; prefix (1.25) 24.61, 27.27.

![TTFT p50, TTFT p99 and cache hit rate against offered load for each policy, both workloads](plots/latency.svg)

**What the numbers say**

- **Prefix-aware routing raises the cache hit rate**: 85–86% at load
  factor 1.0 and 90–93% at 1.25, against 78–82% for the others. The other
  policies all get about the same hit rate: every backend caches the
  shared system prompts, which are most of each prompt, but not each
  conversation's history.
- **It cuts typical TTFT**: p50 36 vs 45 ms on the default workload and
  ~100 vs ~170 ms on long context (load factor 1.0, below saturation).
  Agent turns gain most, since their history is what the other policies
  make backends recompute.
- **It adds capacity only when prompts are long.** On long context at
  30 req/s it serves 26.6 (1.0) and 27.3 (1.25) req/s against 25.4–25.8.
  On the default workload peak throughput is about the same (~87–90
  req/s for every policy): output tokens dominate each request's cost
  there, and caching doesn't save those.
- **Least-loaded doesn't beat round-robin** on either workload. Backends
  are identical and requests are similar in size, so taking turns is
  already balanced.

**Where prefix-aware routing loses**

- **At load factor 1.25: tail latency for one-shot requests near
  saturation.** One-shot p99 340 vs 190 ms (default, 80 req/s) and 418 vs
  131 ms (long context, 20 req/s). This is why the default is now 1.0.
  - Cause: following cache matches leaves load less even (404–463 requests
    per backend vs 435–436 for round-robin at 80 req/s). The load limit is
    relative to the average, so near saturation it still let a backend
    take more requests than its 16 slots. Requests sent there wait.
  - Evidence, reconstructed from the per-request CSVs (client timestamps,
    so approximate): under both policies, one-shots that arrive at a
    backend with fewer than 16 requests running get their first token in
    at most 46–50 ms. Prefix (1.25) sent 113 one-shots to full backends
    against 75 for round-robin (default, 80 req/s), and they waited longer
    there: p50 110 vs 79 ms.
- **At load factor 1.0: nowhere clearly, but some ties.** p99 at default
  40 req/s is 252 vs 249 ms for round-robin, and one-shot p99 at 90 req/s
  478 vs 476 ms: within single-run noise.
- **1.0 vs 1.25 past saturation.** When every backend is full anyway, the
  extra cache reuse of 1.25 means less work per request: on long context
  at 30 req/s, 1.25 serves 27.3 req/s with p50 2.6 s against 26.6 req/s
  and 4.2 s at 1.0. Below saturation 1.0 has the better tail, which is
  what matters for throughput under a latency target.

**Load factor: cache reuse against even load**

Prefix-aware routing at load factors 1.0, 1.25 and 1.5, at the rates
where 1.25 lost. The 1.0 column is the default re-run
(`*-prefix`); an earlier run with `-load-factor 1.0` at these rates
(`*-prefix-lf1.0`) agrees within a few percent. Generated from each
`sweep.csv`:

**Default workload**: TTFT p50 / p99 / one-shot p99 in ms, cache hit rate

| req/s | round-robin | prefix, 1.0 | prefix, 1.25 | prefix, 1.5 |
|---:|---:|---:|---:|---:|
| 60 | 45 / 250 / 47, 82% | 36 / 242 / 46, 86% | 32 / 214 / 47, 90% | 32 / 153 / 103, 92% |
| 80 | 60 / 286 / 190, 82% | 38 / 267 / 182, 86% | 36 / 321 / 340, 91% | 80 / 610 / 666, 92% |
| 90 | 192 / 584 / 476, 82% | 115 / 516 / 478, 85% | 120 / 511 / 520, 91% | 568 / 1485 / 1492, 92% |

**Long-context workload**: TTFT p50 / p99 / one-shot p99 in ms, cache hit rate

| req/s | round-robin | prefix, 1.0 | prefix, 1.25 | prefix, 1.5 |
|---:|---:|---:|---:|---:|
| 15 | 169 / 975 / 46, 78% | 102 / 900 / 47, 85% | 87 / 825 / 47, 91% | 85 / 532 / 47, 93% |
| 20 | 170 / 984 / 131, 78% | 100 / 960 / 47, 85% | 87 / 771 / 418, 92% | 88 / 784 / 562, 93% |
| 25 | 327 / 1490 / 1031, 78% | 144 / 1092 / 800, 85% | 113 / 1261 / 1276, 92% | 270 / 1963 / 1830, 93% |

- **1.0 fixes the one-shot tail** (long context 20 req/s: 47 vs 418 ms at
  1.25) and matches or beats round-robin on every column here except
  ties within noise. It gives up some cache reuse: ~85% vs ~91% hits,
  and the gateway logs show ~640–740 requests per run steered away from
  their best match.
- **1.5 loses badly near saturation.** It gains about one point of hit
  rate over 1.25, but at default 90 req/s its TTFT p50 is 568 ms against
  192 ms for round-robin.
- **At low load, a looser limit helps even the tail**: overall p99 at
  default 60 req/s is 153 ms at 1.5 vs 214 at 1.25 and 242 at 1.0, though
  1.5's one-shot p99 rises (103 vs 46–47 ms).
- Near saturation, even load matters more than a few more points of hit
  rate. A limit tied to each backend's real capacity (its slots) instead
  of the average might get both; not yet tried.

## Throughput under a latency target

The question an operator asks: how much load can each policy take while
keeping TTFT p99 under a target? To answer it with fewer gaps, every
policy was also run at finer steps near saturation
(`bench/results/2026-12-07-fine-*`, 80–90 req/s in steps of 2 and 20–25
in steps of 1) and past it (`2026-12-07-ext-*`, 92–98 and 26–29). Same
settings as above, one run per point. Generated by `python3
bench/slo.py`, which takes a rate as met only if that rate and every
lower one met the target with no errors. Nothing is interpolated: the
answer lies between the two rates shown.

**Default workload**: highest tested rate meeting the target (and every rate below it), throughput served there, and the next tested rate, which missed

| policy | p99 ≤ 0.5 s | p99 ≤ 1 s |
|---|---:|---:|
| round-robin | 88 req/s (85.9 served); missed at 90 | 94 req/s (88.0 served); missed at 96 |
| least-loaded (requests) | 86 req/s (84.2 served); missed at 88 | 94 req/s (88.0 served); missed at 96 |
| least-loaded (tokens) | 86 req/s (83.9 served); missed at 88 | 92 req/s (87.2 served); missed at 94 |
| prefix (1.0, default) | 88 req/s (86.0 served); missed at 90 | 96 req/s (89.6 served); missed at 98 |
| prefix (1.25) | 84 req/s (82.2 served); missed at 86 | 94 req/s (90.4 served); missed at 96 |

**Long-context workload**: highest tested rate meeting the target (and every rate below it), throughput served there, and the next tested rate, which missed

| policy | p99 ≤ 1 s | p99 ≤ 2 s |
|---|---:|---:|
| round-robin | 20 req/s (19.7 / 19.7 served); missed at 21 | 26 req/s (25.1 served); missed at 27 |
| least-loaded (requests) | 21 req/s (20.6 served); missed at 22 | 26 req/s (25.5 served); missed at 27 |
| least-loaded (tokens) | 20 req/s (19.8 / 19.9 served); missed at 21 | 25 req/s (24.5 / 24.6 served); missed at 26 |
| prefix (1.0, default) | 23 req/s (22.7 served); missed at 24 | 27 req/s (26.4 served); missed at 28 |
| prefix (1.25) | 24 req/s (23.8 served); missed at 25 | 27 req/s (26.2 served); missed at 28 |

**How much to trust a one-step difference.** 20 rates were run twice
(in the first sweep and again in the finer one). Their p99s differed by
a median of 2.7%, and by up to 14% (prefix 1.25, default workload, 80
req/s: 321 vs 282 ms). `bench/slo.py` lists them all. A policy one step
ahead of another is within that noise.

- **Default workload: no policy clearly takes more load.** At p99 ≤
  0.5 s, round-robin and prefix (1.0) both reach 88 req/s and
  least-loaded 86. At ≤ 1 s, prefix reaches 96 against 92–94: one step,
  within noise. Output tokens dominate the cost of these requests, and
  caching doesn't save those.
- **Prefix (1.25) loses at the tight target on the default workload**:
  84 req/s against 86–88 for every other policy. That is the one-shot
  tail problem described above, two steps below the rest.
- **Long context at p99 ≤ 1 s is where prefix routing gains most**: 23
  req/s at load factor 1.0 and 24 at 1.25, against 20–21 for the others,
  9–20% more load. Part of the reason is that 1 s sits just above the
  other policies' p99 even at light load (947–992 ms at 10–20 req/s;
  round-robin missed at 21 req/s with 1002 ms). Prefix routing starts
  lower (900–960 ms at load factor 1.0, 10–20 req/s), so it has room to take more
  load before reaching the target. At 0.94 s, the other policies
  would meet it at no tested rate.
- **Long context at p99 ≤ 2 s**: 27 req/s for both prefix settings
  against 25–26, one or two steps, close to their difference in peak
  throughput.

## Estimated against measured hit rate

The gateway can't see inside the backends. Its prefix index records
which prompt blocks it sent to each backend and assumes they're still
cached. When it routes a request it counts how many of the request's
blocks the index says are already at the chosen backend, and reports
the total as `gateway_prefix_expected_cached_blocks_total` (and in its
shutdown log). `bench/collect.py` puts that estimate in `sweep.csv`
next to what the backends reported, both counted over every request,
warmup included.

From `python3 bench/estimate.py`, over the 28 prefix-routed runs that
have both (the 2026-12-07 sweeps): the estimate is 0.04–0.19 points
*above* the measured rate in every run, e.g. 85.46% vs 85.29% (default
workload, 92 req/s) and 84.36% vs 84.31% (long context, 20 req/s).

- **The whole gap is the last, partial block.** The gateway counts
  whole 16-token blocks; the backends divide by every prompt token,
  including a final partial block that is never cached. Dividing the
  backends' cached tokens by the tokens in whole blocks instead gives
  85.46% and 84.36%, the gateway's figures to two decimals (per-request
  CSVs of those two runs). The gap is bigger on the default workload
  because its prompts are shorter, so the leftover is a larger share.
- **So on the fake backend the index is exact,** which is what one
  would expect: the gateway and the fake backend use the same
  tokenizer, the same block size, the same cache size and the same LRU
  order. It says nothing yet about real backends. vLLM tokenizes
  differently, evicts under memory pressure from running requests, and
  may be restarted, so there the estimate will drift above the measured
  rate. Milestone 6 would measure by how much.

## Failure handling (kill a backend)

`bench/run_failover.sh` kills one backend with SIGKILL partway through a
run; `bench/failover.py` turns the results into a per-second
`timeline.csv` and a `failover.json` summary.

```sh
# failure handling off, then on (the default)
GATEWAY_FLAGS="-health-interval 0 -retries 0" bench/run_failover.sh prefix <out_dir> 50
bench/run_failover.sh prefix <out_dir> 50
```

Results from `bench/results/2026-12-06-failover-*`: default workload at
50 req/s (3 backends can carry it), b1 killed 20 s in, ~909 requests sent
after the kill, one run each. Generated from each `failover.json`;
"after kill" p99 is from 5 s after the kill to the end.

| policy | failure handling | failed: running at kill | failed: sent after kill | TTFT p99 before / after kill (ms) | gateway reaction |
|---|---|---:|---:|---:|---|
| round-robin | off | 8 | 227 | 249 / 261 | none |
| round-robin | on | 8 | 0 | 249 / 228 | circuit breaker opened +0.00 s, backend down +1.80 s |
| prefix | off | 7 | 815 | 233 / 308 | none |
| prefix | on | 8 | 0 | 244 / 254 | circuit breaker opened +0.00 s, backend down +1.80 s |
| prefix | on, b1 restarted at +10 s | 7 | 0 | 256 / 246 | circuit breaker opened +0.00 s, backend down +1.78 s, backend up +11.78 s |

![Share of requests failing each second, before and after b1 is killed, for each policy with failure handling on and off](plots/failover.svg)

- **With failure handling on, no request sent after the kill failed.**
  The only failures were the 7–8 streams already running on b1: once a
  reply has started it can't be moved, so those end with an error event.
- **The circuit breaker did the work.** Those cut-off streams tripped it
  within milliseconds; health checks marked b1 down ~1.8 s later. The
  retry on another backend was never used (no retries in the logs): at
  50 req/s the breaker opened before any new request reached b1. The
  low-load run below is the one that exercises the retry.
- **Without failure handling, prefix routing is far worse than
  round-robin: 90% vs 25% of requests after the kill failed.** A dead
  backend refuses requests instantly, so it always has the fewest
  unfinished requests and passes the load limit; load-aware routing sends
  it nearly everything. Round-robin only loses b1's fixed share. Any
  load-aware policy needs health tracking to be safe.
- **After a restart**, b1 is back 1.7 s later (two passed checks), gets
  an even share again, and has an 86% hit rate on its new requests: the
  shared system prompts refill its cache within seconds.

**At low load, the retry covers the gap.** The same test at 5 req/s
(`bench/results/2026-12-07-failover-prefix-5rps`, b1 killed 15 s in, one
run). b1 was serving a single stream when it died, so the breaker
didn't open at once and the next requests routed to b1 found it gone.
From the gateway log, times after the kill:

| after kill | what happened |
|---:|---|
| +0.00 s | the one stream b1 was serving ends with an error event |
| +0.13 s | a request routed to b1 gets "connection refused" and is retried on another backend |
| +0.43 s | a second one, likewise; the third failure in a row opens the breaker |
| +1.81 s | health checks mark b1 down |

1 of 1943 requests failed, the stream running at the kill; none sent
after the kill failed. Only a request the backend never answered is
retried, so a client can't get two replies; a stream that has started
is never retried. TTFT p99 from 5 s after the kill to the end was 230 ms.

## Overload: the bounded queue

With `-max-running N`, the gateway lets at most N requests run at the
backends; up to `-max-queue` more wait, and beyond that clients get 429
with `Retry-After`. Prefix routing on the default workload, past
saturation (`bench/results/2026-12-06-saturation-prefix-queue*`, max-queue
64, one run per point). TTFT p50 / p99 in ms of accepted requests,
throughput of accepted requests, share refused:

| req/s | no queue | max-running 64 | max-running 80 |
|---:|---:|---:|---:|
| 90 | 115 / 516, 87.2 req/s, 0% 429, 85% hits | 175 / 535, 86.6 req/s, 0% 429, 83% hits | 112 / 490, 87.0 req/s, 0% 429, 85% hits |
| 100 | 1034 / 1757, 88.6 req/s, 0% 429, 85% hits | 673 / 916, 86.3 req/s, 8% 429, 81% hits | 814 / 1114, 86.5 req/s, 6% 429, 82% hits |
| 120 | 2704 / 4843, 87.4 req/s, 0% 429, 85% hits | 730 / 944, 83.8 req/s, 24% 429, 80% hits | 899 / 1196, 83.3 req/s, 23% 429, 80% hits |

- **The queue bounds latency under overload**: p99 at 120 req/s is
  0.9–1.2 s instead of 4.8 s, and it stops growing with the rate. The
  price is refusing 23–24% of requests at 120 req/s, which is the point:
  a quick 429 instead of a reply that comes too late to be useful.
- **Don't set the limit to exactly the backends' total slots** (4 × 16 =
  64). That hurt even before overload: at 90 req/s, with nothing refused,
  p50 was 175 vs 115 ms and fewer requests followed their cache. With the
  gateway at its limit, the load limit leaves only the backend that just
  freed a slot eligible, so requests go there whatever it has cached
  (overruled decisions 961 vs 677). With 80 (25% above) the 90 req/s run
  matches no queue at all.
- **Throughput is a little lower once saturated** (83–86 vs 87–89 req/s
  served): at the limit the same loss of cache affinity happens, so each
  request costs more prefill.
- An idea not yet tried: when a slot frees, let the queue pick the
  waiting request that best matches that backend's cache, instead of the
  oldest.

## Autoscaling on Kubernetes (kind)

`deploy/kind/up.sh` sets up a local cluster with Prometheus and KEDA;
`bench/autoscale.sh` runs a Job that sends 20 req/s for 90 s, 70 req/s
for 150 s, then 20 req/s again, while recording backend replicas every
5 s. KEDA aims for 12 active requests (waiting or running) per backend.
See `deploy/README.md` for how the pieces fit.

Two runs, prefix routing, queue of 20 slots per backend. Run 2
(`bench/results/2026-12-06-autoscale-kind-2`) is complete. Run 1
(`...-autoscale-kind`) lost its last phase to the Mac sleeping (see its
`NOTES.md`), so only its first two phases are shown.

| run: phase | req/s | requests | errors / 429s | TTFT p50 / p99 (ms) | cache hit rate | ready backends |
|---|---:|---:|---:|---:|---:|---:|
| 2: low | 20 | 1800 | 0 / 0 | 35 / 229 | 87% | 2 |
| 2: high | 70 | 10500 | 0 / 0 | 37 / 541 | 84% | 5 |
| 2: low again | 20 | 3000 | 0 / 0 | 36 / 293 | 85% | 2–5 |
| 1: low | 20 | 1800 | 0 / 0 | 35 / 275 | 87% | 2–3 |
| 1: high | 70 | 10500 | 0 / 0 | 37 / 283 | 85% | 3–5 |

![Backends requested and ready, requests in the gateway, and TTFT p99 over the autoscaling run](plots/autoscale.svg)

- **Scale-up was quick, and no request failed.** More backends were
  requested 4 s (run 2) and 9 s (run 1) after the load rose. The
  difference is timing luck: the signal passes through a 5 s Prometheus
  scrape and a 15 s HPA check, and the samples here are 5 s apart. Both
  runs settled at 5 backends (about 50 active requests / 12).
- **The first 10 s of high load are the cost.** In run 2 the new pods
  were ready 4 s in, but the gateway only learns of backends at its next
  DNS lookup (every 5 s). Until then 2 backends took 70 req/s; the sample
  at 4 s shows 42 requests waiting in the gateway's queue. TTFT p99
  was 917 ms in that 10 s window, against 265 ms for the rest of the
  high phase. That
  window alone is why run 2's high-phase p99 (541 ms) is above run 1's
  (283 ms): run 1 entered the high phase with 3 backends, left over from a
  burst, so its first 10 s were milder (p99 387 ms). The queue absorbed it
  without errors or 429s. A shorter DNS interval, or watching the
  Kubernetes API instead of DNS, would shrink that window.
- **Scale-down removed one backend per 15 s, as configured,** reaching
  4, 3 and 2 backends 35, 51 and 67 s after the load dropped, with no errors.
  It began sooner than the 60 s window suggests because the window
  counts from the HPA's last reading that called for 5 backends, not
  from the load drop. Demand in the high phase sat on the 4/5 boundary
  (36–65 active requests), so that reading came shortly before the drop.
  This is inferred: the HPA's own readings aren't recorded here.
- **The hit rate dipped after the load dropped, but not because of the
  removals.** In the second low phase it was 82% before the first
  backend was removed and 86% once the pool was back at 2 (87% in the
  first low phase). Its cause isn't known yet.
- **This flatters scale-up.** A fake backend pod is ready in a second or
  two. A vLLM pod has to load a model first, often minutes, and the queue
  and 429s would have to cover that gap. Worth measuring in milestone 6.
- These are single runs: the low phase's p99 was 229 ms in one and 275
  ms in the other with nothing changed, so treat differences of that
  size as noise.

## Known limitations

- **Fake backend.** Until milestone 6, all numbers come from the fake
  backend's cost model (`prefill_per_token × uncached tokens + decode_per_token
  × output tokens`, with a concurrency cap). It doesn't model batching, so
  concurrent requests don't slow each other's decode; load shows up only as
  queueing for a slot. Absolute numbers aren't GPU numbers. Comparisons
  between policies on the same settings are the point. The tools to
  run the same benchmarks on vLLM and to fit the fake backend to it
  are ready (`bench/VLLM.md`), but no GPU run has been done yet.
- **Fixed conversations.** The trace fixes every turn in advance, assistant
  replies included, so replay can stay open-loop. A real agent waits for a
  reply before sending its next turn. Here, under overload, turn k+1 can
  arrive before turn k has finished.
- **Approximate tokenizer.** The gateway and fake backend share an
  approximate tokenizer, so the fake backend's block boundaries match the
  gateway's exactly. A real vLLM backend tokenizes differently. Milestone 6
  measures how much that costs.
- **Machine sleep.** In idle sleep every process pauses. Three rate points
  ran across a sleep before this was noticed; they were re-run at the same
  commits (originals and notes in each sweep's `slept/` folder). The
  scripts now keep the Mac awake with `caffeinate`, which prevents idle
  sleep but not sleep from closing the lid, and check the power log
  afterwards, writing `SLEPT.txt` if the Mac slept. Two re-runs matched
  within 1%; the third (prefix 1.25, long context, 30 req/s, past
  saturation) moved p99 from 5484 to 6056 ms.
  With the lid closed, macOS also wakes briefly for maintenance
  ("DarkWake": CPU and network, no display), and `caffeinate` can hold
  it there, so a run can happen entirely in DarkWake with no sleep
  during it. That happened to a batch of runs on 2026-12-07; the check
  now flags DarkWake too, and those runs were not used.
- **Single machine.** Generator, gateway and backends share one machine's
  CPUs. Check `max_send_lag_ms` before trusting a high-rate run.
