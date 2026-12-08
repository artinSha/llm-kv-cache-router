#!/usr/bin/env python3
"""Throughput under a latency target, per policy, from the sweeps.

    python3 bench/slo.py

For each workload, policy and target (TTFT p99 at most N ms), reports
the highest tested rate at which that rate and every lower tested rate
met the target with no errors, and the lowest rate that missed it. The
answer lies between the two: nothing is interpolated, so a coarse grid
gives a wide bracket.

A policy's runs come from several sweep directories (the first sweep, a
finer one around saturation, and one extending it to higher rates). Where a rate was run more than once, it
counts as met only if every run met it, and the repeats are listed so
the run-to-run noise is visible.

Prints Markdown tables for bench/README.md.
"""

import csv
import os

from plot import POLICIES, RESULTS

# workload label, directory part, targets (TTFT p99, ms)
WORKLOADS = [
    ("Default workload", "saturation", [500, 1000]),
    ("Long-context workload", "longctx", [1000, 2000]),
]
# the first sweep, a finer one near saturation, and one extending it
# past the old saturation point
SWEEPS = ["2026-12-06-{w}-{p}", "2026-12-07-fine-{w}-{p}", "2026-12-07-ext-{w}-{p}"]


def runs(workload, policy):
    """rate -> list of sweep.csv rows, from every sweep of this policy."""
    out = {}
    for pattern in SWEEPS:
        path = os.path.join(RESULTS, pattern.format(w=workload, p=policy), "sweep.csv")
        if not os.path.exists(path):
            continue
        for r in csv.DictReader(open(path, newline="")):
            out.setdefault(float(r["target_rate"]), []).append(r)
    return dict(sorted(out.items()))


def met(rows, target):
    return all(float(r["ttft_p99_ms"]) <= target and int(r["errors"]) == 0 for r in rows)


def capacity(by_rate, target):
    """(highest rate met with all below it met, its rows; first rate missed)."""
    best, best_rows = None, None
    for rate, rows in by_rate.items():
        if not met(rows, target):
            return best, best_rows, rate
        best, best_rows = rate, rows
    return best, best_rows, None


def rate(r):
    return f"{r:g}"


def main():
    for label, workload, targets in WORKLOADS:
        print(f"**{label}**: highest tested rate meeting the target (and every rate below it), "
              "throughput served there, and the next tested rate, which missed\n")
        print("| policy | " + " | ".join(f"p99 ≤ {t / 1000:g} s" for t in targets) + " |")
        print("|---|" + "---:|" * len(targets))
        repeats = []
        for name, policy in POLICIES:
            by_rate = runs(workload, policy)
            cells = []
            for t in targets:
                best, rows, missed = capacity(by_rate, t)
                if best is None:
                    cells.append(f"none (missed at {rate(missed)})")
                    continue
                served = " / ".join(f"{float(r['throughput_rps']):.1f}" for r in rows)
                after = f"missed at {rate(missed)}" if missed is not None else "met at every rate tested"
                cells.append(f"{rate(best)} req/s ({served} served); {after}")
            print(f"| {name} | " + " | ".join(cells) + " |")
            for rt, rows in by_rate.items():
                if len(rows) > 1:
                    repeats.append(f"{name} at {rate(rt)} req/s: "
                                   + " vs ".join(f"{float(r['ttft_p99_ms']):.0f}" for r in rows) + " ms")
        if repeats:
            print("\nRates run more than once (in the order of SWEEPS), TTFT p99:\n")
            for line in repeats:
                print("- " + line)
        print()


if __name__ == "__main__":
    main()
