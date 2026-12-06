#!/usr/bin/env python3
"""Summarize a kill-a-backend run (see run_failover.sh).

Usage: bench/failover.py <out_dir>

Reads <out_dir>/run.csv, meta.json and gateway.log. Writes
<out_dir>/timeline.csv (one row per second of the run: requests sent,
errors, TTFT p50/p99) and <out_dir>/failover.json, and prints a summary.

Times are seconds from when the load generator started sending; a request
is placed in the second it was scheduled to be sent. Standard library only.
"""

import collections
import csv
import datetime
import json
import math
import os
import re
import sys


def pct(values, p):
    """Nearest-rank percentile, as in the Go summary code."""
    if not values:
        return None
    v = sorted(values)
    return v[max(0, math.ceil(p / 100 * len(v)) - 1)]


def error_kind(msg):
    """Group error messages: drop numbers and addresses so alike ones match."""
    msg = re.sub(r"\d+(\.\d+)*(:\d+)?", "N", msg)
    return msg[:90]


def gateway_events(path, start_unix):
    """Health events from the gateway log, as seconds from load start."""
    events = []
    if not os.path.exists(path):
        return events
    for line in open(path):
        m = re.match(r'time=(\S+) level=\w+ msg="([^"]+)"(.*)', line)
        if not m or m.group(2) not in ("circuit breaker opened", "backend down", "backend up"):
            continue
        t = datetime.datetime.fromisoformat(m.group(1)).timestamp()
        backend = re.search(r"backend=(\S+)", m.group(3))
        events.append({"t": round(t - start_unix, 3), "event": m.group(2),
                       "backend": backend.group(1) if backend else None})
    return events


def main(out):
    meta = json.load(open(os.path.join(out, "meta.json")))
    rows = list(csv.DictReader(open(os.path.join(out, "run.csv"))))
    kill = meta["kill_at_s"]
    for r in rows:
        r["t"] = float(r["scheduled_ms"]) / 1000
        r["failed"] = bool(r["error"]) or r["status"] != "200"

    # Per-second timeline.
    by_sec = collections.defaultdict(list)
    for r in rows:
        by_sec[int(r["t"])].append(r)
    timeline = []
    for sec in range(max(by_sec) + 1):
        rs = by_sec.get(sec, [])
        ttfts = [float(r["ttft_ms"]) for r in rs if not r["failed"] and r["ttft_ms"]]
        timeline.append({
            "second": sec,
            "requests": len(rs),
            "errors": sum(r["failed"] for r in rs),
            "ttft_p50_ms": pct(ttfts, 50),
            "ttft_p99_ms": pct(ttfts, 99),
        })
    with open(os.path.join(out, "timeline.csv"), "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=list(timeline[0]))
        w.writeheader()
        w.writerows(timeline)

    failed = [r for r in rows if r["failed"]]
    measured = [r for r in rows if r["warmup"] == "false" and not r["failed"]]

    def ttft_p99(rs):
        p = pct([float(r["ttft_ms"]) for r in rs], 99)
        return None if p is None else round(p, 1)

    # "In flight" failures were sent before the kill: the crash cut them off.
    # Later ones were sent to a backend that was already dead.
    summary = {
        "policy": meta["policy"],
        "rate": meta["rate"],
        "gateway_flags": meta["gateway_flags"],
        "kill_at_s": kill,
        "restart_at_s": meta["restart_at_s"],
        "requests": len(rows),
        "errors": len(failed),
        "errors_in_flight_at_kill": sum(r["t"] < kill for r in failed),
        "errors_sent_after_kill": sum(r["t"] >= kill for r in failed),
        # When the last failed request was sent, relative to the kill
        # (negative: it was already running when the backend died).
        "last_failed_sent_vs_kill_s": round(max(r["t"] for r in failed) - kill, 3) if failed else None,
        "error_kinds": collections.Counter(error_kind(r["error"] or "status " + r["status"]) for r in failed).most_common(),
        "ttft_p99_ms_before_kill": ttft_p99([r for r in measured if r["t"] < kill]),
        "ttft_p99_ms_first_5s_after_kill": ttft_p99([r for r in measured if kill <= r["t"] < kill + 5]),
        "ttft_p99_ms_after_that": ttft_p99([r for r in measured if r["t"] >= kill + 5]),
        "gateway_events": gateway_events(os.path.join(out, "gateway.log"), meta["load_start_unix"]),
    }
    with open(os.path.join(out, "failover.json"), "w") as f:
        json.dump(summary, f, indent=2)
        f.write("\n")
    print(json.dumps(summary, indent=2))


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    main(sys.argv[1])
