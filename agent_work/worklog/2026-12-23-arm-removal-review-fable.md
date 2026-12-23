# ARM removal, review — Fable 5.2 (reviewer) — 2026-12-23

Branch / commits: `opus/arm-removal` at d000ed7 (9ec2184 … d000ed7, built by Opus 5.5);
this record commit on top; merged to `main` on PASS.

## What was done

- Searched the repository myself for every ARM, emulator and Pi term and for arch
  branching. Outside the dated work logs the only hits are the decision record (PLAN.md
  D26 with its cross-references, STATE.md) and the `nodes.arch` CHECK in the applied
  migration 00001, which is left as written on purpose.
- Read the whole diff against `main` asking whether anything changes on amd64. Nothing
  does: the removed set matches the builder's inventory, the guards for other hosts are
  explicit, and no migration or schema version change is left.
- Checked scope: lab-tools and `/opt/lab-firecracker` untouched, PLAN.md's slice 9 text
  identical to `main`, the Complete-retry item (A2) and the follow-up batch's code
  untouched.
- Full gate at d000ed7: `GATE: PASS` on the first run (31/31, 15/15, 15/15; 8 allowlisted
  skips). `demo-s0` … `demo-s8` and `probe-s8` from an emptied store: ten of ten
  `VERDICT: PASS`. The rewritten `TestLivenessAfterFaults` passed five more runs on fresh
  seeds.
- Verdict PASS with three low observations; report
  `/root/runs/flamethrower-2026-12-22/arm-removal-review-report.md`. STATE.md updated for
  the merge.

## Pain points

none — the gate, `run-demos.sh` and the diff all behaved as documented; the gate's known
flake (`agent_work/pain-points/2026-12-23-agent-property-gate-flake.md`) did not appear.

## Scripts

Reused `agent_work/scripts/gate.sh` and `agent_work/scripts/run-demos.sh` (the latter with
`probe-s8` as an extra target); both worked as documented and their last-run notes in
`agent_work/scripts/README.md` are updated. The liveness reruns were one `go test -run`
line and stayed in `/tmp`.

## Knowledge

none — the review confirmed the builder's notes and learned nothing new about the code or
the host; the decision itself is PLAN.md D26.

## Questions

none — the two optional points for Nick (a Mac build of the `flame` client, the emulator
package still installed on vm-1) are in STATE.md's open decisions and need no ruling for
work to continue.
