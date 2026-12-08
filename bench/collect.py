#!/usr/bin/env python3
"""Collect the per-rate summaries of one or more sweeps into a single CSV.

Usage: bench/collect.py <sweep_dir> [<sweep_dir> ...]

Reads <sweep_dir>/rate-*.summary.json (written by loadgen) and writes
<sweep_dir>/sweep.csv, one row per rate, sorted by rate. Also prints the
table. Standard library only.

The summaries themselves are recomputed by loadgen from raw results; this
script only rearranges numbers, it never edits them.
"""

import csv
import glob
import json
import os
import re
import sys

from backend_cache import hit_rate

COLUMNS = [
    ("label", lambda s: s["label"]),
    ("target_rate", lambda s: s["target_rate"]),
    ("throughput_rps", lambda s: round(s["throughput_rps"], 2)),
    ("ok", lambda s: s["ok"]),
    ("errors", lambda s: s["errors"]),
    ("ttft_p50_ms", lambda s: round(s["ttft"]["p50_ms"], 1)),
    ("ttft_p99_ms", lambda s: round(s["ttft"]["p99_ms"], 1)),
    ("ttft_agent_p50_ms", lambda s: round(s["ttft_agent"]["p50_ms"], 1)),
    ("ttft_agent_p99_ms", lambda s: round(s["ttft_agent"]["p99_ms"], 1)),
    ("ttft_oneshot_p50_ms", lambda s: round(s["ttft_oneshot"]["p50_ms"], 1)),
    ("ttft_oneshot_p99_ms", lambda s: round(s["ttft_oneshot"]["p99_ms"], 1)),
    ("e2e_p50_ms", lambda s: round(s["e2e"]["p50_ms"], 1)),
    ("e2e_p99_ms", lambda s: round(s["e2e"]["p99_ms"], 1)),
    ("cache_hit_rate", lambda s: round(s["cache_hit_rate"], 4)),
    # From the backends' counters, warm-up included (see backend_cache.py);
    # empty when they weren't saved.
    ("backend_cache_hit_rate_with_warmup", lambda s: hit_rate(s["_prefix"] + ".backend-metrics")),
    # The prefix policy's own estimate, warm-up included, to set against
    # the column above; empty for other policies and older runs.
    ("estimated_cache_hit_rate_with_warmup", lambda s: estimated_hit_rate(s["_prefix"])),
    ("max_send_lag_ms", lambda s: round(s["max_send_lag_ms"], 1)),
]


def estimated_hit_rate(prefix):
    """estimated_hit_rate from the gateway log's "prefix decisions" line,
    written at shutdown: <dir>/rate-80 -> <dir>/gateway-80.log."""
    d, name = os.path.split(prefix)
    path = os.path.join(d, "gateway-" + name.removeprefix("rate-") + ".log")
    if not os.path.exists(path):
        return ""
    found = re.findall(r"estimated_hit_rate=([0-9.]+)", open(path).read())
    return float(found[-1]) if found else ""


def collect(sweep_dir):
    summaries = []
    for path in glob.glob(os.path.join(sweep_dir, "rate-*.summary.json")):
        with open(path) as f:
            s = json.load(f)
        s["_prefix"] = path.removesuffix(".summary.json")
        summaries.append(s)
    summaries.sort(key=lambda s: s["target_rate"])
    if not summaries:
        sys.exit(f"no rate-*.summary.json files in {sweep_dir}")

    rows = [[fn(s) for _, fn in COLUMNS] for s in summaries]
    out = os.path.join(sweep_dir, "sweep.csv")
    with open(out, "w", newline="") as f:
        w = csv.writer(f)
        w.writerow([name for name, _ in COLUMNS])
        w.writerows(rows)

    # Print a compact table of the headline columns.
    show = ["target_rate", "throughput_rps", "errors", "ttft_p50_ms", "ttft_p99_ms", "cache_hit_rate"]
    idx = [i for i, (name, _) in enumerate(COLUMNS) if name in show]
    print(f"{sweep_dir}:")
    print("  " + "  ".join(f"{COLUMNS[i][0]:>15}" for i in idx))
    for row in rows:
        print("  " + "  ".join(f"{row[i]:>15}" for i in idx))
    print(f"  -> {out}")


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    for d in sys.argv[1:]:
        collect(d)
