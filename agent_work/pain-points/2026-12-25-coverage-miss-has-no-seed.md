# A model property that passes but misses a required region prints no seed

Reporter: Fable 5.2, completeness chunk n5-flake, 2026-12-25 UTC.
Area: tooling

What happened: `TestAgentAgainstControlPlane` failed its coverage verdict (14/15, `never
reached: attempt reason stopped:collect_timeout`) in one of eight independent runs on the
base. rapid prints `-rapid.seed=…` only for a case that failed, and no case had: the
verdict is over all six cases together, after they passed. So the run could not be
replayed, and "reproduce it with a seed" was not available for the failure the chunk was
about.
Cost: about 20 minutes: the cause had to be read from the code and then forced, instead of
replayed.
Workaround: plant the suspected order with `go test -overlay` on a copy of the test file
(the scenario followed at once by the suspect action, plus a line that prints the attempt
rows), and count with `agent_work/scripts/agentprop-repeat.sh --overlay`. The forcing
files for this one are in
`/root/runs/flamethrower-completeness-build-2026-12-25/n5-flake-evidence/` (`force_test.go`,
`force.json`).
Fix wanted: have the model properties log each case's seed (rapid has no hook for it; a
`-rapid.log`-style line per case from `caseBudget.check` would do) so a coverage miss
names the cases that produced it.
