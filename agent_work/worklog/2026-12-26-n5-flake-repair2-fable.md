# Completeness chunk n5-flake, second repair — Fable 5.2 (builder) — 2026-12-26 UTC

Branch / commits: `completeness/n5-flake`: cccb249 (Astra's confirm-review work log,
committed unchanged), 43a75ad (merge of `main` at 28495ba, which brings chunk n6),
306665b (evict and supersede see the fencing heartbeat kill the VM they chose; the
witness; the kb correction), f8b5d1e (the confirm review's two probes as mutations),
918d1f0 (`gate_show_failures`), 49a62d0 (`agentprop-repeat.sh`), 50b500b (selftest
legs), 31a2a9d (the fencing look logs nothing when it passes), and the commit that adds
this file. Not merged. Brief, the review it answers, the ruling and the report, all under
`/root/runs/flamethrower-completeness-build-2026-12-25/`: `n5-flake-repair2-brief.md`,
`n5-flake-confirm.md`, the end of `n5-flake-arbitration.log`, `n5-flake-repair2-report.md`;
evidence in `n5-flake-repair2-evidence/`.

## What was done

- Scope: the arbiter's ruling. Exactly the confirm review's three findings, in test code
  and workbench scripts, plus the merge of `main` and the kb, index and work-log changes
  the gate requires. No product code changed. The coverage list, the groups, the case
  counts and the no-retry rule are untouched (`coverage_test.go`, `groups` and
  `caseBudget` are not in the diff). `checkSelfFence` and its `lateBefore` bookkeeping are
  untouched (chunk `fence-oracle`).
- Finding 1 (blocking). The first repair said the evict and supersede scenarios look at
  the VM at the heartbeat that fences the agent. They did not: they waited up to 15.8 s
  for a new session, or for `Run` to return, and looked then. A guest with 4 s left had
  ended by itself by then, and any guest had been killed by the self-fence watch, so a
  fencing path that kills nothing passed. The scenarios now hand the VM `prepVM` chose to
  the action (`evictVM`, `supersedeVM`), and `fencingWatch` looks at it one heartbeat and
  two steps (2.5 s) after the session was ended, waiting in real time first, and fails
  the case unless it is dead: before its guest's own end (at least 4 s away when the
  session ends) and before the self-fence watch is due. The kill's cause is not read,
  because the watch and the fencing path kill with the same one.
- The witness (`TestScenarioGuestOutlastsTheOracle`): its evict and supersede cases now
  require the scenario's count of that evidence, and run guests of 3.75 s, 4 s and 20 s.
  On `b68bb10` all six fail; on this branch all thirteen cases pass; under each of
  Astra's two probes (now the mutations `fenced-no-kill` and `fenced-late-no-kill`) all
  six fail on the look.
- What `b68bb10` said falsely is corrected: the property's header comment, the
  `fencedLook` comment, the witness's header, and the kb entry.
- Finding 2. In `gate_show_failures` the failure has the first call on the line limit,
  then the passing subtests' result lines, then their chatter. Finding 3.
  `agentprop-repeat.sh` rejects go test's "no tests to run" and, for a `--run` that names
  a subtest, needs the PASS line of a subtest it selects. Both have selftest legs made
  from the review's fixtures; they fail on the scripts at `b68bb10`.
- One decision the ruling left open: only the scenario's chosen VM gets the timed look.
  The random `evict` and `supersede` actions keep their old check. The ruling asks for
  the selected VM; a timed oracle on every VM a random action meets is a wider change to
  the property than the fence allows, and those actions run from states the scenario
  does not control.
- The merge of `main` had no conflicts; nothing was resolved by hand.

## Evidence

Under `/root/runs/flamethrower-completeness-build-2026-12-25/n5-flake-repair2-evidence/`,
run by `chain.sh` (kept there) on scratch worktrees pinned to 31a2a9d and `b68bb10`:
`witness-healthy-head.log`, `witness-on-b68bb10.log`, `mut-witness-fenced/`,
`mut-witness-fence-a2/`, `mut-witness-drain-deadline/`, `mut-full-a2-collect/`,
`mut-full-fenced/` (each with its `.log` summary and `.exit`), `ten/`,
`seed-13808-drain/`, `seed-5010-whole/`, `selftest-new-legs-on-b68bb10-scripts.log`, and
the gate's output. `first-chain-50b500b/` holds the same chain's first run, one commit
earlier, stopped by me during its ten runs (see the pain point). The numbers are in the
report.

## Pain points

- Added `agent_work/pain-points/2026-12-26-mutation-driver-first-line-is-a-log-line.md`:
  a log line I added to a passing check was printed by `model-mutations.sh` as a
  mutation's failure line; I removed the line and ran the evidence chain again.
- `agent_work/pain-points/2026-12-25-gate-lock-queue-starves-short-runs.md` applied, not
  changed: the witness and mutation steps ran under one hold of the gate lock, taken by a
  chain script kept with the evidence, so they queued once (about 20 minutes) and not
  once per step.

## Scripts

- Changed `agent_work/scripts/gate-checks.sh` (`gate_show_failures`),
  `agent_work/scripts/agentprop-repeat.sh` (the verdict of a narrowed run),
  `agent_work/scripts/gate-selftest.sh` (ten new legs, and the line-limit leg now counts
  what the limit is on) and `agent_work/scripts/model-mutations.sh` (two mutations;
  `plant` takes several anchors). Index lines and last-run notes updated in
  `agent_work/scripts/README.md`.
- Reused `agent_work/scripts/gate.sh`. The chain that ran the evidence is a one-off and
  stays with the evidence, not in the repository.

## Knowledge

- Updated `agent_work/kb/agent-property.md`: the false statement about what evict and
  supersede observe is replaced by what they did, what they do now and why time, not the
  kill's cause, is the evidence; the two mutations and how to run them; the limits.
- `docs/knowledge/`: none, no contract a caller relies on changed (test code and
  workbench scripts only).

## Questions

none, nothing was left unsettled: the ruling fixed the scope, and the one choice it left
open (which VMs get the timed look) is recorded above and in the report.

## Model changes

`internal/agentprop/agent_int_test.go` and `prepvm_edge_int_test.go` changed;
`internal/agentprop/coverage_test.go` (the coverage list) did not. The change follows
PLAN.md section 2.4: a session that has ended fences the agent at its next heartbeat,
and a fenced agent kills its VMs. The evict and supersede scenarios now hold the agent
to "at its next heartbeat" for the VM they chose; before, they held it only to "before
it holds a new session" or "before Run returns", which the self-fence watch or the
guest's own end satisfy without the fencing path. No invariant of PLAN.md section 7 is
added, changed or dropped.
