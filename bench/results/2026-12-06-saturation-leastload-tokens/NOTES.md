# Why meta.json says "-dirty"

This sweep was built while uncommitted edits to `cmd/tracegen/main.go`
and `internal/trace/generate.go` (the long-context preset, committed
later) were in the working tree. No gateway, backend or loadgen code was
modified.

The trace was checked afterwards: tracegen built from the committed
39d343c and tracegen built from the dirty tree produce byte-identical
traces for this sweep's `trace_flags`
(sha256 30ab9140d4430ec835745ca0541295968b101db3f131210a9ae262974d21ea5d).
The run is therefore equivalent to one at 39d343c.
