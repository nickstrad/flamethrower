# The gate throws away the output of a failed integration test

Reporter: Fable 5.2, drain-deadline repair round (`fable/drain-deadline`), 2026-12-25 UTC.
Area: tooling (`agent_work/scripts/gate.sh`)

What happened: `make gate` failed at `make test-int` on
`--- FAIL: TestLeftDownNodeKeepsNoAttemptState (4.49s)` in `internal/clustertest`. The
gate writes the full `go test -v` output to `$TMPB/test-int.log`, prints only the lines
that match `^(ok|FAIL|---|panic)` and removes `$TMPB` on exit, so the test's `Fatalf`
text was gone when the gate ended. I could not tell which of its failure sites fired
(the agent exited early, an invalid trial, the survivor's grant, or the 15 s cleanup
wait). The test then passed 3 of 3 runs alone and passed in the next two gate runs (which
failed on the known agent-property coverage flake instead), so the cause is unknown. The host's load average was 6 to 7 on 4 vCPUs at the time, from other
work, and the test's stand-in VMM touches 512 MiB; that is a guess, not a finding. The
test SIGKILLs its agent and never reaches a drain or a Complete retry, so the branch's
change is not on its path.
Cost: about 15 minutes, and a gate failure that cannot be explained.
Workaround: run the failed test alone with the `make test-int` environment and `-v`.
Fix wanted: when `make test-int` fails, have the gate keep `test-int.log` (copy it to a
path it prints) or print each failed test's own output. Not done here: the repair brief
keeps this branch to the drain-deadline fix.
Status: open.
