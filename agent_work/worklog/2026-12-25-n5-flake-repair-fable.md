# Completeness chunk n5-flake, repair round — Fable 5.2 (builder) — 2026-12-25 UTC

Branch / commits: `completeness/n5-flake`: 5cc1cfe (the scenarios' VM outlasts the
oracle, with its witness), f3b248a (`gate_show_failures` keeps failing subtests),
ee584b4 (`agentprop-repeat.sh` verdict), b766879 (selftest legs, the
`drain-deadline-ignored` mutation), eedc575 (kb, index, pain point), 648e4e5 (Astra's
review work log, committed unchanged), eb49876 (merge of `main` after chunk n4 landed),
and the commit that adds this file. Not merged. Brief:
`/root/runs/flamethrower-completeness-build-2026-12-25/n5-flake-repair-brief.md`; review
answered: `n5-flake-review.md`; report: `n5-flake-repair-report.md`; evidence:
`n5-flake-repair-evidence/`, all in that directory.

## What was done

- Finding 1 (blocking). `prepVM`'s `need` for the fence scenario was the moment the
  region is counted (SelfFence + 2 ticks), not the last moment the oracle looks
  (`checkSelfFence` wants the VM late at two steps in a row). A reused guest with 8.5 s
  left ended by itself in between, and the scenario passed with the watch disabled. The
  fence scenario now asks for a guest that outlasts its whole stall, and fails the case
  unless the chosen VM was killed after SelfFence and before its own end.
- The same edge, looked for in drain, evict and supersede. Drain had it: Run may take
  15.9 s to return, the need was 9 s, so an agent that ignores flamed's drain deadline
  was on time with a guest that had 9 s to 15.9 s left. The need is now the drain bound
  plus two ticks. Evict and supersede do not have it: their oracles see the VM once, at
  the fencing heartbeat, at most one heartbeat after the session ended, and the need is
  two; shown with an agent that neither kills nor waits, which fails both sides of the
  boundary. The needs are named constants beside the timing constants.
- The witness `TestScenarioGuestOutlastsTheOracle` (`prepvm_edge_int_test.go`): eleven
  cases on each side of each boundary. On the code before the repair five fail; with
  `a2-selffence` planted every fence case fails, with `drain-deadline-ignored` every
  drain case. The reviewer's own probe, unmodified, survives `a2-selffence` before and is
  caught 3 of 3 after.
- Finding 2. `gate_show_failures` owns each line by its subtest and, over the limit,
  leaves out passing subtests' lines first. Finding 3. `agentprop-repeat.sh` counts a run
  only on a PASS line and, for the whole property, a numeric N/N coverage line; `--judge
  RC LOG` lets `gate-selftest.sh` feed it canned logs. Both have negative legs in the
  selftest that fail on the scripts before the repair.
- No product code, no coverage requirement, no case count and no retry changed
  (`coverage_test.go`, `groups` and `caseBudget` are untouched).
- Verified on the merged code (eb49876): the numbers are in the report.
- Finished by a second Fable 5.2 builder. The first one stopped at about 21:55 UTC when
  the host's Claude sign-in expired, with the repair committed, the gate passed and the
  last acceptance chain still running. The second read the repair against the review,
  waited for the chain (exit 0), corrected one comment that named the witness wrongly
  (3c439ee), merged `main` again (b084a2f, a STATE.md commit), removed the three scratch
  worktrees, reran the gate on the new head and wrote the report.

## Evidence

Under `/root/runs/flamethrower-completeness-build-2026-12-25/n5-flake-repair-evidence/`:

- Finding 1: `witness-base-healthy/` (the committed witness on cd6f20b: five cases fail),
  `witness-after-healthy/` and `merged/witness-healthy/` (eleven pass);
  `probe-fence-base-a2/` and `probe-fence-after-a2/` (the reviewer's `TestReviewFenceEdge`,
  unmodified, under `a2-selffence`: survived before, caught 3 of 3 after);
  `probes-base-healthy/`, `probes-after-healthy/` (it passes on healthy code);
  `probe-drain-*-deadline/`, `witness-after-a2/`, `witness-after-deadline/`,
  `witness-after-evict-nokill/`, `witness-after-supersede-nokill/` with the two
  `mutant-*.diff` files.
- Finding 2: `subtests-shown-before.log`, `subtests-shown-after.log`. Findings 2 and 3:
  `selftest-new-legs-on-base-scripts.log` (the new legs fail on the old scripts),
  `selftest-after.log`; `property-skipped/` (the driver refuses a skipped property).
- Acceptance on the merged code: `merged/after-10/` (10 of 10 at 15/15),
  `merged/seed-13808-drain/`, `seed-13808-whole/`, `merged/seed-5010-whole/`,
  `merged/mutations/` (`a2.txt` 4 of 4, `collect.txt` 2 of 2, `witness-a2.txt`,
  `witness-deadline.txt`; the witness run reused the name `a2-selffence.1.log`, so the
  first full-property log is gone and `a2.txt` keeps its line), `chain3.log`.
- Gate: `gate.log` (c95978c) and `gate2.log` (the final head).

## Pain points

- `agent_work/pain-points/2026-12-25-gate-lock-queue-starves-short-runs.md` (updated: seen
  again with a chain of different short commands, where `--hold` does not help; the fix
  wanted is a `--no-lock` flag so one outer `flock` can hold the whole chain).

## Scripts

- `agent_work/scripts/gate-checks.sh` (changed: `gate_show_failures`).
- `agent_work/scripts/agentprop-repeat.sh` (changed: the verdict, `--judge`; reused for
  every count in this round).
- `agent_work/scripts/gate-selftest.sh` (changed: 17 new cases for findings 2 and 3).
- `agent_work/scripts/model-mutations.sh` (changed: `drain-deadline-ignored`; reused).
- `agent_work/scripts/README.md` (index lines and last-run notes for the four).
- Not kept: the two one-off mutants for evict and supersede (an agent that neither kills
  its VMs nor waits for them needs two edits to `node.go`, which `plant` cannot make);
  their diffs are in the evidence directory.

## Knowledge

- `agent_work/kb/agent-property.md` (the `prepVM` entry rewritten: `need` is the oracle's
  last look plus a margin, what each scenario's is and why, the witness and how to run it
  under the mutations, and what to do when adding a scenario).
- `docs/knowledge/`: none, no contract a caller relies on changed; this is test code.

## Questions

none: nothing was left unsettled. One limit is recorded in the kb entry and the report
rather than as a question: an evicted or superseded agent that does not kill its VMs but
waits for them is rescued by the self-fence watch inside the scenario's bound, so those
two oracles cannot see it whatever the guest; a new oracle is outside this round's scope.
