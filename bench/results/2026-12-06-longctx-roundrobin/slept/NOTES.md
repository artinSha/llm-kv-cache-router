# Rate 15 was re-run

The Mac went into idle sleep (pmset log, local time 13:51:58-14:06:24) while the
original 15 req/s run was in progress. Every process pauses in sleep, which
distorts timing. The original run is kept here; the files one level up are
a re-run at the same commit and settings, kept awake with caffeinate
(its settings: ../rerun-15.meta.json; one other difference: Docker Desktop
was running, idle). The other rates of this sweep did not overlap a sleep.
