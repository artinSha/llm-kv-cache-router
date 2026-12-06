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
