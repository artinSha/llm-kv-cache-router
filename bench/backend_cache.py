"""Cache hit rate from the backends' own counters.

run_sweep.sh saves each backend's prefix-cache counters before and after
every rate, in rate-<rate>.backend-metrics/<backend>.{before,after}.txt.
vLLM and the fake backend both count, in Prometheus' text format:

  vllm:prefix_cache_queries_total   prompt tokens looked up in the cache
  vllm:prefix_cache_hits_total      ... and found there

The hit rate is hits / queries over the run, summed over backends. Unlike
loadgen's cache_hit_rate (from each reply's cached_tokens), this includes
the warm-up requests, so the two differ a little. It's the fallback when
a server doesn't report cached_tokens per request. Standard library only.
"""

import glob
import os

QUERIES = "vllm:prefix_cache_queries"
HITS = "vllm:prefix_cache_hits"


def counters(path):
    """Sums of the two counters in one saved file, over all label sets."""
    out = {QUERIES: 0.0, HITS: 0.0}
    for line in open(path):
        if line.startswith("#") or not line.strip():
            continue
        name, value = line.rsplit(None, 1)
        name = name.split("{")[0].removesuffix("_total")
        if name in out:
            out[name] += float(value)
    return out


def hit_rate(metrics_dir):
    """hits / queries during the run, or None if no counters were saved."""
    queries = hits = 0.0
    for before in glob.glob(os.path.join(metrics_dir, "*.before.txt")):
        after = before.removesuffix(".before.txt") + ".after.txt"
        if not os.path.exists(after):
            continue
        b, a = counters(before), counters(after)
        queries += a[QUERIES] - b[QUERIES]
        hits += a[HITS] - b[HITS]
    return round(hits / queries, 4) if queries > 0 else None
