# Completeness chunk n5-flake — Fable 5.2 (builder) — 2026-12-25 UTC

Branch / commits: `completeness/n5-flake`: 1a8f853 (the scenarios wait), 3658881 (gate:
failure output, pinned seed), 70b11c0 (stage-timeout matcher), 5687444, b71c509, 2272f5d
and the commit that completes this file (workbench), a81a3e3 (`--hold`), 0d1ccf0 (docs),
with `main` merged in as chunks landed (97f01db for c4, 56a043d for ci, a8df58b and one
more for the orchestrator's STATE commits, e7197de for n5-agent). The ci merge reconciled
that chunk's `GATE_LOG_DIR` with this chunk's log keeping; the n5-agent merge had a
conflict in `agent_int_test.go` (its `Head` transfer and register-crash bound beside this
chunk's per-VM runner), resolved by keeping both. Not merged. Brief:
`/root/runs/flamethrower-completeness-build-2026-12-25/n5-flake-brief.md`; report:
`n5-flake-report.md` and evidence `n5-flake-evidence/` in the same directory.

## What was done

- Reproduced both failures of `TestAgentAgainstControlPlane` on the base (14582dd, scratch
  worktree) before changing anything. The 14/15 coverage miss: 1 of 8 independent runs,
  2 of 3 with the collect-timeout scenario followed at once by an evict (`go test
  -overlay`), and the new witness test 4 of 4. The `hangGet` failure: seed
  13808450454844790303 failed 5 of 5 runs, with the queue printed at the failure.
- Both were the harness's. The collect-timeout scenario returned with the agent's stop
  report still queued for the next heartbeat; an evict, takeover, restart or crash drawn
  next ended the session first. The stage-timeout scenario waited a fixed 90 s for a job
  that was queued behind hang jobs. Fix (test code only, no product change): every
  scenario waits for the fact it claims; waits for a queued job are bounded by what the
  queue can hold; `prepVM` holds a VM that outlasts the scenario and the fence scenario
  fails a case that did not cross SelfFence with a running VM.
- My first version of the stage-timeout wait was wrong (it waited for the scenario's own
  job; the held fetch can be an earlier job's). The first acceptance run caught it at seed
  15559785370407977450; fixed in 70b11c0 and the twenty runs started again from zero.
- The gate prints a failing test's output and keeps its logs; `make test-seeds` and the
  gate's seed check cover the new pinned seed.
- Verified: twenty independent runs 20/20 at 15/15; the pinned seed fails on the base
  (5 of 5 in all) and passes on the branch (3 of 3, and in `make test-seeds`);
  `a2-selffence` is caught 4 of 4 and the other four agent mutations 2 of 2 each; the
  gate passed twice in a row at a8df58b, each on its first run.
- Then chunk n5-agent landed on `main` (D32: new attempt reasons, the session file
  written before Register) and changed the agent's stage and collect paths. A collect
  timeout is still a stop report there, so the fix stands as built. After merging it the
  twenty runs were done again from zero: 20/20 at 15/15 at e7197de, host load up to 11.9.
  The witness, the seed, the mutations and the two gate runs were repeated on the merged
  code as well; their verdicts, and every log path, are in the report (this file is part
  of the commit the gate checks, so it cannot hold them).
- No demo was run: the change touches test code, the Makefile's `test-seeds` target and
  the gate's scripts, and no file a demo builds or runs.

## Pain points

- `agent_work/pain-points/resolved/2026-12-23-agent-property-gate-flake.md`: resolved and
  moved, with what each failure was.
- `agent_work/pain-points/2026-12-25-coverage-miss-has-no-seed.md`: new. A property that
  passes and misses a region prints no seed, so the miss cannot be replayed.
- `agent_work/pain-points/2026-12-25-gate-lock-queue-starves-short-runs.md`: new. With
  three builders' gates queued, a repeat run that took the lock once per run got one run
  per gate, about nine minutes each.

## Scripts

- `agent_work/scripts/agentprop-repeat.sh`: new (N independent runs of the agent property
  under the gate lock, `--tree`, `--overlay`, `--seed`, `--hold`).
- `agent_work/scripts/gate.sh`, `agent_work/scripts/gate-checks.sh`,
  `agent_work/scripts/gate-selftest.sh`: changed (failing output shown, logs kept, the
  seed list, their negative legs).
- `agent_work/scripts/model-mutations.sh`: reused unchanged, in a scratch worktree; its
  "last run" note is updated.
- `agent_work/scripts/README.md`: index lines for all of the above.

## Knowledge

- `agent_work/kb/agent-property.md`: new section "Scenarios wait for the fact they claim"
  (stop reports reach flamed a heartbeat later; a scenario's job waits behind the queue;
  `prepVM(why, need)`; one group can run alone; a coverage miss has no seed), the entry
  it supersedes marked, the cost line measured again. `agent_work/kb/README.md`: its hook.
- `docs/knowledge/`: none. No contract a caller may rely on changed; the facts above are
  about the test harness.
- `README.md` and `CODING-APPROACH.md` section 9: the gate prints a failing test's output,
  keeps its logs, reruns the pinned seeds; no gate failure is a known flake.

## Questions

- `agent_work/questions/2026-12-25-stop-report-lost-when-session-ends-first.md`
  (`planner`): a queued stop report is dropped when the agent shuts down or its session
  ends first. The attempt is settled the same way; only the recorded reason differs. Not
  fixed here: three of the four orders cannot be fixed from the agent, and the fourth
  (one last heartbeat before Deregister) sits in the drain path another chain is editing.

## Model changes

`internal/agentprop/coverage_test.go` changed. The list of required events is unchanged:
nothing was removed, lowered or renamed, and `stopped:collect_timeout` is still required.
The one change is to `agentCoverageVerdict`: it takes the number of groups that ran and
prints `not judged (k of 3 groups ran)` when a `-run` filter narrowed the test to some
groups, because the requirement is on all groups together and `make test-seeds` replays
one group. The gate reads only an `N/N` line as coverage, so a narrowed run can never
stand in for the whole test.

The scenario actions in `agent_int_test.go` (not one of the model files, described here
because they decide what the coverage list means) follow PLAN.md section 2.4:

- Heartbeat row: "`stopped` names attempts the agent killed on its own … they become
  `LOST` at once". The collect-timeout scenario now waits until flamed holds the attempt
  as `stopped:collect_timeout`, bounded by one heartbeat interval plus two clock steps,
  which is when PLAN.md section 2.4 says the report arrives.
- "The agent enforces the same three phases locally … and reports the attempt as an
  outcome … or in `stopped`": the stage-timeout scenario waits for the `stage_timeout`
  outcome, bounded by two clock steps (the upload and Complete take no clock time).
- Self-fencing ("kills its VMs" after 8 s with no accepted heartbeat): the fence scenario
  must carry a running VM across that line in every case, and fails the case otherwise.
- Claim grants in submission order (PLAN.md section 2.4, Claim; `PendingCandidates`), so a
  scenario's job is bounded by the queue before it (`queueBound`), not by a fixed time.

No invariant in PLAN.md section 7 was added, changed or dropped, and PLAN.md was not
edited.

## Diagrams

none — the change is test code under `internal/agentprop`, the Makefile's `test-seeds`
target and the gate's scripts; no process, store, route, trust boundary or package
responsibility moved.
