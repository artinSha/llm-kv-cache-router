#!/usr/bin/env python3
"""Warn if the Mac slept, or wasn't fully awake, while a benchmark ran.

Usage: bench/check_sleep.py <out_dir> <start_unix>

The bench scripts keep the Mac awake with caffeinate, but that can't stop
sleep from closing the lid. A sleep pauses every process and clock and
silently distorts the results. After a sleep with the lid closed, macOS
also wakes briefly for maintenance ("DarkWake": CPU and network, no
display) and caffeinate can keep it there, so a whole run can happen in
DarkWake with no sleep during it. Neither is a normal state to measure
in.

So after each run this reads the power log (pmset) for sleeps and
DarkWakes since start_unix, and checks whether the Mac is in DarkWake
now. If any, it writes them to <out_dir>/SLEPT.txt and prints a warning;
the run should be redone with the lid open. Elsewhere than macOS it does
nothing. Standard library only.
"""

import datetime
import os
import re
import subprocess
import sys

# A pmset log line starts with "2026-12-06 19:37:49 -0700 Sleep ...".
LINE = re.compile(r"^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d [+-]\d{4}) .*(Entering Sleep|DarkWake from)")


def sleeps_since(start, log):
    out = []
    for line in log.splitlines():
        m = LINE.match(line)
        if m and datetime.datetime.strptime(m.group(1), "%Y-%m-%d %H:%M:%S %z").timestamp() >= start:
            out.append(line.strip())
    return out


def in_dark_wake(systemstate):
    """Whether `pmset -g systemstate` output shows DarkWake: the system is
    up but without the graphics capability a full wake has."""
    caps = re.search(r"Current System Capabilities are:(.*)", systemstate)
    return caps is not None and "Graphics" not in caps.group(1)


def main(out, start):
    if sys.platform != "darwin":
        return
    log = subprocess.run(["pmset", "-g", "log"], capture_output=True, text=True).stdout
    found = sleeps_since(start, log)
    state = subprocess.run(["pmset", "-g", "systemstate"], capture_output=True, text=True).stdout
    if in_dark_wake(state):
        found.append("at the end of the run: in DarkWake (" + state.splitlines()[0].strip() + ")")
    if found:
        with open(os.path.join(out, "SLEPT.txt"), "w") as f:
            f.write("The Mac slept, or wasn't fully awake, during this run; its results are not valid.\n\n")
            f.write("\n".join(found) + "\n")
        print(f"WARNING: the Mac slept or was in DarkWake during this run; see {out}/SLEPT.txt", file=sys.stderr)


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    main(sys.argv[1], int(sys.argv[2]))
