# `model-mutations.sh` names the first `_test.go:` line of a failing log, which can be a log line

Reporter: Fable 5.2, completeness chunk n5-flake second repair, 2026-12-26 UTC.
Area: tooling

What happened: I added an `rt.Logf` to a scenario of the agent property for when its
check passes. rapid prints a failing case's whole output, log lines included, so in a
case that failed later, on something else, that line came first. `model-mutations.sh`
prints as "the failure" the first line that matches `_test.go:[0-9]+: ` and is not rapid's
own, so for `collect-wallclock` it printed
`caught (...): agent_int_test.go:1543: evict: the chosen VM ... was killed 1.5s after ...`:
a sentence about a check that passed. The mutation was caught on the right assertion (the
budget oracle, further down the log); only the summary line was wrong.
Cost: about 40 minutes. I removed the log line and ran the whole evidence chain again, so
that no mutation summary in the evidence names a line that is not the failure.
Workaround: do not log from a scenario or an oracle when it passes; count in `stats`
(printed once per test) and let the witness test log what it wants from outside the
case. When a summary line looks wrong, read rapid's own line in the kept log
(`MUTATION_LOGS=DIR`): `[rapid] failed after N tests: <the assertion>`.
Fix wanted: `model-mutations.sh` takes the failure from rapid's `[rapid] failed after`
line when the log has one, and falls back to the first `_test.go:` line only when it
does not. Not done here: the second repair was fenced to the confirm review's findings.
