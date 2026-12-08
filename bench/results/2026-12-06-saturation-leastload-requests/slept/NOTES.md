# Rate 40 was re-run

The Mac went into idle sleep (pmset log, local time 13:31:20-13:40:59) while the
original 40 req/s run was in progress. Every process pauses in sleep, which
distorts timing. The original run is kept here; the files one level up are
a re-run at the same commit and settings, kept awake with caffeinate
(its settings: ../rerun-40.meta.json; one other difference: Docker Desktop
was running, idle). The other rates of this sweep did not overlap a sleep.
