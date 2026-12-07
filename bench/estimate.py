#!/usr/bin/env python3
"""The prefix policy's estimated cache hit rate against the backends' own.

    python3 bench/estimate.py

The gateway can't see the backends' caches; it keeps an index of the
prompts it sent each backend and assumes they are still cached. When a
request is routed, it counts how many of its blocks that index says are
already at the chosen backend: the *estimated* hit rate. The backends
report what they actually had cached. Both are counted over every
request, warmup included, since the gateway can't tell warmup apart.

Covers every sweep.csv with both columns. Prints a Markdown table for
bench/README.md.
"""

import csv
import glob
import os

from plot import RESULTS

EST = "estimated_cache_hit_rate_with_warmup"
OBS = "backend_cache_hit_rate_with_warmup"


def main():
    print("| sweep | req/s | estimated | measured | difference (points) |")
    print("|---|---:|---:|---:|---:|")
    diffs = []
    for path in sorted(glob.glob(os.path.join(RESULTS, "*", "sweep.csv"))):
        name = os.path.basename(os.path.dirname(path))
        for r in csv.DictReader(open(path, newline="")):
            if not r.get(EST) or not r.get(OBS):
                continue
            est, obs = float(r[EST]) * 100, float(r[OBS]) * 100
            diffs.append(est - obs)
            print(f"| {name} | {float(r['target_rate']):g} | {est:.2f}% | {obs:.2f}% | {est - obs:+.2f} |")
    if diffs:
        print(f"\n{len(diffs)} runs; estimate minus measured from {min(diffs):+.2f} to {max(diffs):+.2f} points.")


if __name__ == "__main__":
    main()
