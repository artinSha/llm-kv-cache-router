#!/usr/bin/env python3
"""Warn if the Mac slept while a benchmark ran.

Usage: bench/check_sleep.py <out_dir> <start_unix>

The bench scripts keep the Mac awake with caffeinate, but that can't stop
sleep from closing the lid. A sleep pauses every process and clock and
silently distorts the results, so after each run this reads the power
log (pmset) for sleeps since start_unix. If there were any, it writes
them to <out_dir>/SLEPT.txt and prints a warning; the run should be
redone. Elsewhere than macOS it does nothing. Standard library only.
"""

import datetime
import os
import re
import subprocess
import sys

# A pmset log line starts with "2026-12-06 19:37:49 -0700 Sleep ...".
LINE = re.compile(r"^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d [+-]\d{4}) .*Entering Sleep")


def sleeps_since(start, log):
    out = []
    for line in log.splitlines():
        m = LINE.match(line)
        if m and datetime.datetime.strptime(m.group(1), "%Y-%m-%d %H:%M:%S %z").timestamp() >= start:
            out.append(line.strip())
    return out


def main(out, start):
    if sys.platform != "darwin":
        return
    log = subprocess.run(["pmset", "-g", "log"], capture_output=True, text=True).stdout
    found = sleeps_since(start, log)
    if found:
        with open(os.path.join(out, "SLEPT.txt"), "w") as f:
            f.write("The Mac slept during this run; its results are not valid.\n\n")
            f.write("\n".join(found) + "\n")
        print(f"WARNING: the Mac slept {len(found)} time(s) during this run; see {out}/SLEPT.txt", file=sys.stderr)


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    main(sys.argv[1], int(sys.argv[2]))
