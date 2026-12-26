# disrupt-coverage (the disruption model's thin coverage margins; test only) — Opus 5.5 — 2026-12-26

Branch / commits: `completeness/disrupt-coverage`, from 1217810 (`main`);
`git log main..completeness/disrupt-coverage`. Generator change: af40254.

## What was done

- Measured first: 40 runs of `TestModelControlPlane` and `TestModelControlPlane_Disruptions`
  on main at 1217810, each with its own seed under the gate lock. Thin in the disruption
  profile: `crash complete.after_charge` (mean 4.6, min 1, miss about 1 in 55) and `fault
  GetStream` (mean 5.1, min 1, about 1 in 170). Base profile: nothing thin (thinnest the
  late success, mean 13.7, min 4).
- Cause: `makeBusy`'s scenario claim seldom got its own job granted (42 of 241 base, 52 of
  305 in Astra's red `n1` run): leases pile up on the one capable node and ungranted
  scenario jobs queue ahead (D23). complete-busy, the call that reads a success's
  output.tar (GetStream) and charges a failure (after_charge), made its call 6 times in
  that run. Fixed by construction in the generator: `makeBusy` takes the node over (a
  register with supersedes) when the model says only an empty node would serve the
  caller; the disruption callers take any fresh grant; `drawOutcome` writes a success
  before a call whose pending fault is on GetStream and a failure before a
  `complete.after_charge` crash. 514113e's after_charge weight is included verbatim.
- After, 40 runs at af40254: every required region in every run; GetStream min 8 (mean
  18), after_charge min 19 (mean 31); thinnest `crash loss.before_charge` min 3 (mean 8.2,
  about 1 in 3,600, unchanged); base thinnest the late success, min 4 (mean 18.4). No
  case-count, required-event or oracle change; run time unchanged within noise.
- Mutation legs (model-mutations.sh, `--repeat 5`, scratch worktree at af40254):
  `finding1`, `orphan-sweep`, `spec-lost-reply`, `outcome-read-fault`, `publish-conflict`,
  `no-scenarios`, `no-crash-draws` each `CAUGHT (5/5 runs)`; `finding1` on main also 5/5.
- Every run now prints `MODEL MARGINS <test>: ...` (required-event counts, thinnest first).
  Evidence: `/root/runs/flamethrower-completeness-build-2026-12-25/disrupt-coverage-evidence/`.

## Model changes

The edits change only the generator (which histories are drawn) and print one more line.
The model's transitions, the comparison and the required-event list are untouched. The
takeover `makeBusy` now makes is the ordinary register with supersedes of
PLAN.md section 2.4 (Membership: a new session for a node ends the old one; its attempts go LOST and the
loss path runs), already modelled by `doRegister`. The outcome preconditions follow PLAN.md
section 2.3 (a success's output is checked before it counts; an attempt is charged only
after its outcome was checked). The claim order the model checks is section 2.4's Claim
(D23), unchanged; `orderWith` is that same order with a given room.

## Pain points

- Added `agent_work/pain-points/2026-12-26-repeat-runs-starve-on-the-gate-lock.md`: 80
  short runs each taking the gate lock waited hours behind other chunks' gates and demos
  (flock is not first come, first served).
- Added, already resolved, `agent_work/pain-points/resolved/2026-12-26-disruption-coverage-red-on-healthy-code.md`:
  Astra's red gate on `n1` (14/15, GetStream).

## Scripts

- Added `agent_work/scripts/model-margins.sh` and `agent_work/scripts/model-margins.py`
  with an index line (driver: runs under the lock, `MARGINS_PAR`, resumable; tabulator:
  per-region reach and miss estimate).
- Reused `agent_work/scripts/model-mutations.sh` (`--tree`, `--repeat 5`, `MUTATION_LOGS`)
  and updated its last-run note.

## Knowledge

- `agent_work/kb/control-model-properties.md`: how to measure a margin, the before and
  after numbers, why makeBusy made regions thin, the lever left for `loss.before_charge`.
  Index hook updated in `agent_work/kb/README.md`.
- `docs/knowledge/`: none — no contract changed; this is test-harness knowledge.

## Questions

none — the brief's room (thin threshold, whether to touch the base profile) is decided in
the chunk report.

## Diagrams

none — test code and workbench only: no process, store, route, trust boundary or package
responsibility moved.
