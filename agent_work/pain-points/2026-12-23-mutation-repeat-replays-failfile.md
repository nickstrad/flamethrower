# `model-mutations.sh --repeat K` counted one draw K times

Reporter: Fable 5.2, strengthening confirm review, 2026-12-23.
Area: tooling
Status: resolved in the same change (the script now passes `-rapid.nofailfile`).

What happened: rapid writes a fail file under `testdata/rapid/` when a case fails and
replays every fail file it finds before drawing anything. The script removed the files it
had created only when it restored the tree, after the last repeat. So run 1 of
`--repeat 3 a2-selffence` drew its own cases, and runs 2 and 3 replayed run 1's saved case
(`[rapid] failed after 0 tests`, no seed line in the script's output, the same "instance
12" in all three failure lines). "CAUGHT 3/3" was one independent catch. The repair
round's 3/3 table for the five agent mutations was produced this way.
Cost: about 15 minutes to notice, fix and rerun.
Fix: `go test … -rapid.nofailfile` in the script. Rerun with it, a2 reverted was caught in
4 of 4 runs with four different seeds, and the drain revert in 2 of 2.
How to tell: a caught run's line should carry `-rapid.seed=…`; one without it was a replay.
