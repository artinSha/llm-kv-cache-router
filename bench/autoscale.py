#!/usr/bin/env python3
"""Summarize an autoscaling run (see autoscale.sh).

Usage: bench/autoscale.py <out_dir>

Reads phases.txt, <phase>.csv (loadgen results) and scaling.csv. Writes
timeline.csv (one row per 10 s: target rate, requests, errors, TTFT
p50/p99, backend replicas, active requests) and summary.json, and prints
the summary. Standard library only.
"""

import csv
import json
import math
import os
import sys

WINDOW = 10  # seconds per timeline row


def pct(values, p):
    """Nearest-rank percentile, as in the Go summary code."""
    if not values:
        return None
    v = sorted(values)
    return round(v[max(0, math.ceil(p / 100 * len(v)) - 1)], 1)


def main(out):
    phases = {}  # name -> {"start", "end", "rate"}
    for line in open(os.path.join(out, "phases.txt")):
        f = line.split()
        p = phases.setdefault(f[1], {})
        p[f[2]] = int(f[3])
        if f[2] == "start":
            p["rate"] = float(f[5])
    t0 = min(p["start"] for p in phases.values())

    requests = []
    for name, p in phases.items():
        for r in csv.DictReader(open(os.path.join(out, name + ".csv"))):
            r["phase"] = name
            r["t"] = p["start"] - t0 + float(r["scheduled_ms"]) / 1000
            r["ok"] = r["status"] == "200" and not r["error"]
            requests.append(r)

    scaling = []
    for r in csv.DictReader(open(os.path.join(out, "scaling.csv"))):
        scaling.append({k: float(v) for k, v in r.items()} | {"t": int(r["unix_s"]) - t0})

    def phase_at(t):
        for name, p in phases.items():
            if p["start"] - t0 <= t < p["end"] - t0:
                return name
        return None

    # Timeline.
    end = max(s["t"] for s in scaling)
    rows = []
    for w in range(0, int(end) + 1, WINDOW):
        rs = [r for r in requests if w <= r["t"] < w + WINDOW]
        ok = [float(r["ttft_ms"]) for r in rs if r["ok"]]
        ss = [s for s in scaling if w <= s["t"] < w + WINDOW]
        ph = phase_at(w)
        rows.append({
            "t_s": w,
            "target_rate": phases[ph]["rate"] if ph else 0,
            "requests": len(rs),
            "errors": sum(not r["ok"] for r in rs),
            "ttft_p50_ms": pct(ok, 50),
            "ttft_p99_ms": pct(ok, 99),
            "desired_replicas": int(ss[-1]["desired_replicas"]) if ss else None,
            "ready_replicas": int(ss[-1]["ready_replicas"]) if ss else None,
            "max_active": int(max(s["requests_active"] for s in ss)) if ss else None,
        })
    with open(os.path.join(out, "timeline.csv"), "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=list(rows[0]))
        w.writeheader()
        w.writerows(rows)

    # Per phase.
    summary = {"phases": {}}
    for name, p in phases.items():
        rs = [r for r in requests if r["phase"] == name]
        ok = [r for r in rs if r["ok"]]
        ttft = [float(r["ttft_ms"]) for r in ok]
        prompt = sum(int(r["prompt_tokens"] or 0) for r in ok)
        cached = sum(int(r["cached_tokens"] or 0) for r in ok)
        ss = [s for s in scaling if p["start"] - t0 <= s["t"] < p["end"] - t0]
        summary["phases"][name] = {
            "target_rate": p["rate"],
            "seconds": p["end"] - p["start"],
            "requests": len(rs),
            "errors": len(rs) - len(ok),
            "refused_429": sum(r["status"] == "429" for r in rs),
            "ttft_p50_ms": pct(ttft, 50),
            "ttft_p99_ms": pct(ttft, 99),
            "cache_hit_rate": round(cached / prompt, 3) if prompt else None,
            "ready_replicas_min": int(min(s["ready_replicas"] for s in ss)),
            "ready_replicas_max": int(max(s["ready_replicas"] for s in ss)),
        }

    # Reaction times, from the scaling samples (5 s apart, so +-5 s).
    high, low2 = phases["high"], phases["low2"]
    # The baseline is the last sample before the high phase: the first one
    # inside it may already show the scale-up (KEDA can react within 5 s).
    start_desired = [s["desired_replicas"] for s in scaling if s["t"] < high["start"] - t0][-1]
    during_high = [s for s in scaling if high["start"] - t0 <= s["t"] < high["end"] - t0]
    peak = max(s["ready_replicas"] for s in during_high)
    first_up = next((s["t"] for s in during_high if s["desired_replicas"] > start_desired), None)
    at_peak = next((s["t"] for s in during_high if s["ready_replicas"] >= peak), None)
    base = summary["phases"]["low1"]["ready_replicas_min"]
    back = next((s["t"] for s in scaling if s["t"] >= low2["start"] - t0 and s["desired_replicas"] <= base), None)
    summary["reaction_s"] = {
        "high_start_to_scale_up_requested": None if first_up is None else first_up - (high["start"] - t0),
        "high_start_to_peak_ready": None if at_peak is None else at_peak - (high["start"] - t0),
        "peak_ready_replicas": int(peak),
        "low_start_to_back_at_min": None if back is None else back - (low2["start"] - t0),
        "note": "scaling sampled every 5 s",
    }
    with open(os.path.join(out, "summary.json"), "w") as f:
        json.dump(summary, f, indent=2)
        f.write("\n")
    print(json.dumps(summary, indent=2))


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    main(sys.argv[1])
