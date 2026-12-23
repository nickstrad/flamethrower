# rapid calls a real-goroutine property "flaky" while shrinking a failure it found

Reporter: Opus 5.5, strengthening step 3 (agent property), 2026-12-23.
Area: tooling

What happened: `TestAgentAgainstControlPlane` (internal/agentprop) runs real goroutines
against a manual clock. With review a2's fix reverted it failed on the self-fence oracle,
then rapid reported `[rapid] flaky test, can not reproduce a failure`: a shrunk case
replays the same draws, but which step a heartbeat timer is re-armed in, or which call
consumes an injected fault, depends on real timing. Once a seed reproduced a different
failure than the one first found (a store fault consumed by Submit instead of an agent
call).
Cost: about 15 minutes of reruns to tell a real failure from a harness flake.
Workaround: rerun with the printed `-rapid.seed` two or three times; a real defect fails
each time with the same oracle message (both mutations in the step 3 work log did). The
test's oracles wait in real time without moving the clock before failing, so a slow host
does not produce false failures; non-reproduction is about the draws' interleaving.
Fix wanted: none in rapid. Keep oracles robust to real-time lateness (see
agent_work/kb/agent-property.md) and report seeds with "reproduced N of M runs".
