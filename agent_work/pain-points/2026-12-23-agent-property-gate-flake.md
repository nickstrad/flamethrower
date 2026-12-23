# The gate fails about one run in three on `TestAgentAgainstControlPlane`, on main too

Reporter: Fable 5.2, follow-up batch review, 2026-12-23 UTC.
Area: code | process

What happened: `agent_work/scripts/gate.sh b6cda99` on `opus/followups` (c391876) ended
`GATE: FAIL` on one test the batch does not touch: `TestAgentAgainstControlPlane`
(`internal/agentprop`) printed `MODEL COVERAGE … 14/15`, `never reached: attempt reason
stopped:collect_timeout`. A second gate run on the same commit passed. Rerun alone,
serialized under the gate lock: the branch missed that region in 3 of 6 runs; `main`
(b6cda99, scratch worktree) missed it in 1 of 8 independent runs and failed the property
itself in another (`hangGet: the held transfer had not ended 1m30.25s of clock time in`,
`drain` group, seed 13808450454844790303). Logs:
`/root/runs/flamethrower-2026-12-22/followupsreview-evidence/agentprop-*.log`.
Likely cause of the coverage miss (read from the code, not forced): the collect-timeout
scenario (`budgetScenario("hangPut")`) returns as soon as the held upload is ended by the
budget, but the agent only queues `collect_timeout` for its next heartbeat
(`reportStoppedReason`); when the next drawn action evicts, supersedes or crashes the agent
first, the attempt is recorded under that reason. Both failing tallies show `budget:
hangPut ended by the budget 2` and no `stopped:collect_timeout`. The `hangGet` failure
was not analysed.
Also: after a property failure rapid leaves a fail file under
`internal/agentprop/testdata/rapid/`, and every later run replays it and fails
(`2026-12-23-mutation-repeat-replays-failfile.md`); four of my `main` runs were such
replays before I moved the file away.
Cost: about 40 minutes to show the failure was not the batch's; a gate verdict that needs
a second run to trust.
Workaround: rerun the test alone (`make test-int TESTFLAGS='-v -run
^TestAgentAgainstControlPlane$'`) and compare with `main`; pass `-rapid.nofailfile` for
independent repeats.
Fix wanted: make the collect-timeout scenario wait until the stop report is recorded
(advance until the attempt row shows the reason, as other scenarios wait for their
region) before the next action; find why the `hangGet` hold was never taken at seed
13808450454844790303 and pin it as a regression seed once fixed.
