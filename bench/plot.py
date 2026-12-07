#!/usr/bin/env python3
"""Draws the benchmark figures in bench/plots/ from the raw results.

    python3 bench/plot.py

Every figure is regenerated from the CSVs in bench/results; don't edit
the SVGs by hand. Standard library only (charts come from svgchart.py).

  latency.svg    TTFT p50 and p99 and cache hit rate against request
                 rate, per policy, for both workloads (sweep.csv)
  failover.svg   failed requests per second around a backend kill
                 (timeline.csv, failover.json)
  autoscale.svg  backends, requests in the gateway and TTFT p99 over the
                 kind autoscaling run (scaling.csv, timeline.csv)
"""

import csv
import json
import os

from svgchart import Panel, Series, figure

BENCH = os.path.dirname(os.path.abspath(__file__))
RESULTS = os.path.join(BENCH, "results")
PLOTS = os.path.join(BENCH, "plots")

# The sweeps in bench/README.md's main tables: (label, directory suffix).
# Each policy keeps its palette slot (its colour and marker) in every panel.
POLICIES = [
    ("round-robin", "roundrobin"),
    ("least-loaded (requests)", "leastload-requests"),
    ("least-loaded (tokens)", "leastload-tokens"),
    ("prefix (1.0, default)", "prefix"),
    ("prefix (1.25)", "prefix-lf1.25"),
]
WORKLOADS = [("default", "2026-12-06-saturation-"), ("long context", "2026-12-06-longctx-")]


def read_csv(*path):
    with open(os.path.join(RESULTS, *path), newline="") as f:
        return list(csv.DictReader(f))


def ms(v):
    return f"{v / 1000:g} s" if v >= 1000 else f"{v:g} ms"


def latency():
    panels, peaks = [], []
    for workload, prefix in WORKLOADS:
        sweeps = [(label, slot, read_csv(prefix + suffix, "sweep.csv"))
                  for slot, (label, suffix) in enumerate(POLICIES)]
        best = [max(float(r["throughput_rps"]) for r in rows) for _, _, rows in sweeps]
        peaks.append(f"{workload} {min(best):.1f}-{max(best):.1f} req/s")

        def series(column, scale=1.0):
            return [Series(label, slot, [(float(r["target_rate"]), float(r[column]) * scale) for r in rows])
                    for label, slot, rows in sweeps]

        rate_tip = lambda s, x, y, unit: f"{s.name}, {x:g} req/s: {unit(y)}"
        panels += [
            Panel(f"{workload}: TTFT p50 (log scale)", series("ttft_p50_ms"), "offered load (req/s)",
                  y_log=True, y_fmt=ms, point_fmt=lambda s, x, y: rate_tip(s, x, y, lambda v: f"{v:.0f} ms")),
            Panel(f"{workload}: TTFT p99 (log scale)", series("ttft_p99_ms"), "offered load (req/s)",
                  y_log=True, y_fmt=ms, point_fmt=lambda s, x, y: rate_tip(s, x, y, lambda v: f"{v:.0f} ms")),
            Panel(f"{workload}: backend cache hit rate", series("cache_hit_rate", 100), "offered load (req/s)",
                  y_from_zero=False, y_fmt=lambda v: f"{v:g}%",
                  point_fmt=lambda s, x, y: rate_tip(s, x, y, lambda v: f"{v:.1f}%")),
        ]
    return figure(
        "Routing policies: latency and cache hits as load rises",
        "4 fake backends, 16 requests at a time each; one run per point; each point is a whole run at that rate",
        panels, cols=3,
        notes=["Source: bench/results/2026-12-06-{saturation,longctx}-*/sweep.csv. "
               "Peak throughput, lowest and highest policy: " + ", ".join(peaks) + "."])


# Failover runs: (label, directory). Failure handling "off" is
# -health-interval 0 -retries 0.
FAILOVER = [
    ("round-robin, handling on", "2026-12-06-failover-roundrobin"),
    ("round-robin, handling off", "2026-12-06-failover-roundrobin-unprotected"),
    ("prefix, handling off", "2026-12-06-failover-prefix-unprotected"),
    ("prefix, handling on", "2026-12-06-failover-prefix"),
]


def failover():
    series, kills = [], set()
    for slot, (label, d) in enumerate(FAILOVER):
        info = json.load(open(os.path.join(RESULTS, d, "failover.json")))
        kills.add(round(info["kill_at_s"], 1))
        # A second's requests are those *sent* in it, so the streams cut off
        # by the kill count in the second they started. The last second
        # holds only the trace's final request, so it's left out.
        rows = read_csv(d, "timeline.csv")[:-1]
        series.append(Series(label, slot, [(int(r["second"]), 100 * int(r["errors"]) / int(r["requests"]))
                                           for r in rows]))
    (kill,) = kills
    return figure(
        "Killing a backend mid-run: requests that failed",
        "4 fake backends at 50 req/s (default workload); b1 killed with SIGKILL 20 s in; one run each",
        [Panel("failed requests, % of those sent each second", series, "seconds into the run",
               markers=False, vlines=[(kill, "b1 killed")], y_max=100, y_fmt=lambda v: f"{v:g}%",
               end_labels=True, point_fmt=lambda s, x, y: f"{s.name}, second {x:g}: {y:.0f}% failed")],
        cols=1, panel_size=(760, 300),
        notes=["Source: bench/results/2026-12-06-failover-*/timeline.csv. Failure handling off = -health-interval 0 -retries 0.",
               "With it on, the only failures are the streams b1 was serving when killed (the spike at 19-20 s)."])


AUTOSCALE = "2026-12-06-autoscale-kind-2"


def autoscale():
    phases = {}
    for line in open(os.path.join(RESULTS, AUTOSCALE, "phases.txt")):
        f = line.split()
        phases.setdefault(f[1], {})[f[2]] = int(f[3])
    t0 = min(p["start"] for p in phases.values())
    end = max(p["end"] for p in phases.values()) - t0
    band = [(phases["high"]["start"] - t0, phases["high"]["end"] - t0, "70 req/s")]

    samples = [r for r in read_csv(AUTOSCALE, "scaling.csv") if int(r["unix_s"]) - t0 <= end]
    t = lambda r: int(r["unix_s"]) - t0
    col = lambda name, slot, key: Series(name, slot, [(t(r), float(r[key])) for r in samples], step=True)
    p99 = [(int(r["t_s"]) + 5, float(r["ttft_p99_ms"])) for r in read_csv(AUTOSCALE, "timeline.csv")
           if int(r["t_s"]) < end]

    x = "seconds into the run"
    return figure(
        "Autoscaling on queue depth (kind, prefix routing)",
        "20 req/s, then 70 req/s (shaded), then 20 req/s; KEDA targets 12 active requests per backend; "
        "the gateway finds backends by DNS every 5 s; one run",
        [Panel("backends (sampled every 5 s)", [col("requested (HPA desired)", 0, "desired_replicas"),
                                                col("ready", 1, "ready_replicas")],
               x, markers=False, bands=band, end_labels=True),
         Panel("requests in the gateway (sampled every 5 s)", [col("active (running + waiting)", 2, "requests_active"),
                                                               col("waiting in the queue", 3, "queue_waiting")],
               x, markers=False, bands=band, end_labels=True),
         Panel("TTFT p99 per 10 s window", [Series("TTFT p99", 4, p99)], x, markers=False, bands=band,
               y_fmt=ms, end_labels=True, point_fmt=lambda s, x, y: f"{x - 5:g}-{x + 5:g} s: {y:.0f} ms")],
        cols=1, panel_size=(900, 210),
        notes=[f"Source: bench/results/{AUTOSCALE}/scaling.csv and timeline.csv. "
               "Each p99 point sits at the middle of its 10 s window."])


def main():
    os.makedirs(PLOTS, exist_ok=True)
    for name, draw in [("latency", latency), ("failover", failover), ("autoscale", autoscale)]:
        path = os.path.join(PLOTS, name + ".svg")
        with open(path, "w") as f:
            f.write(draw())
        print("wrote", os.path.relpath(path))


if __name__ == "__main__":
    main()
