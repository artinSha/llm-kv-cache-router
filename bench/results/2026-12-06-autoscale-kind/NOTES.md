# Partly valid run: the scale-down was cut off by the laptop lid closing

Phases (local time): low1 19:33:25-19:34:54, high 19:34:55-19:37:27,
low2 from 19:37:27. The pmset log shows "Clamshell Sleep" at 19:37:49,
22 s into low2, then sleep with only short maintenance wakes. caffeinate
can't prevent sleep when the lid closes.

- low1 and high are valid: no gaps in scaling.csv (5 s samples) before
  19:37:49, and no sleep in the pmset log during them.
- low2 and everything after are NOT valid: scaling.csv has ~15-minute
  gaps, and summary.json's low2 duration (3038 s) and
  "low_start_to_back_at_min" (1992 s) measure the sleep, not the system.
  The scale-down needs a re-run with the lid open.

The re-run with the lid open, 2026-12-06-autoscale-kind-2, measures the
scale-down.
