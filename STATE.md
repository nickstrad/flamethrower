# STATE — Flamethrower

**Goal.** A control plane that sends work to a cluster of Firecracker microVMs, with nodes
joining and leaving, object storage as the durable record and Postgres for live and cached
data. Spec and plan: [PLAN.md](PLAN.md). Standards: [CODING-APPROACH.md](CODING-APPROACH.md).
Agent rules: [AGENTS.md](AGENTS.md).

**Status (2026-12-23, ARM removal merged).** Slices 0–8, Fable's strengthening plan
(steps 2–6), the follow-up batch and the ARM removal are on `main`: `opus/build`,
`opus/strengthen`, `opus/followups` and `opus/arm-removal` were merged after passing
reviews (`git log --merges -4 main`). The platform is x86_64 only (PLAN.md D26); the full
gate passes and every demo, slice 5 included, prints `VERDICT: PASS`. Slice 9 is planned
and not built. The repository has no CI; the gate run is the verification.
**2026-12-25:** the drain-deadline fix (deferred minor A2) is built on
`fable/drain-deadline`, reviewed by Astra (two blocking findings) and repaired; it waits
for Astra's confirm review and is not merged.

## Done

- Plan final (2e4e09f … 30704ed); dispositions in PLAN.md section 12.
- Slice 0 (1156acb): skeleton, compose, gate, slot locks, cgroups, `flame preflight`.
- Slice 1 (1156acb): flame-init, guestio, runners, `flame run-local`, `demo-s1`.
- Slice 2 (6723a49, 13ea891, d04abe7): `flamed`, `flame-agent`, `flame debug audit`,
  `demo-s2`; I4/I11/I12 concurrent families; blob-cache properties.
- Slices 3–4 (10b17fb and the CLI-resend commit): crash points, `demo-s3`, `demo-s4`.
- Slice 5 (d24dec8; rewritten for x86_64 only by the ARM removal, 508288a): env config, systemd
  unit, arch-aware claim, `demo-s5`.
- Slice 6 (9dd9dbc, 444dbb4): live logs, `flame job logs -f`, `/v1/status`, `flame top`,
  `/metrics`, `demo-s6`.
- Slice 7 (f5930e6, 5568068): `flamed rebuild`, `flamed gc`, maintenance lock, I10/I14
  property, `demo-s7`.
- Slice 8 (a7309a8, merge of helper/jailer, and the demo-s8 jailer commit): admission
  control (429s), HTTP fault tests, opt-in jailer for both launchers
  ([docs/knowledge/jailer.md](docs/knowledge/jailer.md)), `demo-s8` with jailed agents.
- Model properties for slices 3–5 (merge 11a29b0): `TestModelControlPlane`, six
  concurrent families, I5 liveness; three control/pgstore bugs fixed.
- Rulings pass (Fable, 2026-12-23): PLAN.md section 11 questions 4, 5 and 10 settled; D24
  (no simulation for power loss), I15 and slice 9 added.
  Report: `/root/runs/flamethrower-2026-12-22/fable-rulings-report.md`.
- Build review (Fable, FAIL) and its repair round (Opus): findings 1–7 fixed with
  catching tests, minors fixed or deferred with reasons. Commits 2d1f6e6 … a98492c;
  report `/root/runs/flamethrower-2026-12-22/build-repair-report.md`; gate `PASS` at
  a98492c; demos rerun on a store emptied by `scripts/clean-demo-store.sh`.
- Re-review (Fable, PASS, 2026-12-23) at 9a1488b: gate `PASS`, the mutation checks for
  findings 1 and 2 rerun, `demo-s3`, `demo-s4` and `demo-s7` `PASS` on an emptied store.
  Report `/root/runs/flamethrower-2026-12-22/build-rereview-report.md`; work log
  `agent_work/worklog/2026-12-23-build-rereview-fable.md`.
- Strengthening plan, steps 2–6 (`/root/runs/flamethrower-2026-12-22/dst-tla-analysis.md`
  section 5), branch `opus/strengthen`, merged: store-fault and crash draws in the control
  model, the agent on an injected clock with a stateful property, coverage verdicts the
  gate reads, demo oracles held to PLAN.md's text, the drift guard. Fable's review found
  two mediums; Opus repaired them (4c6b147 … 3ba1607); Fable's confirm review passed at
  3ba1607 (gate `PASS`; the self-fence revert caught in 4 of 4 independently seeded
  runs). Reports: `strengthen-review-report.md`, `strengthen-repair-report.md` and
  `strengthen-confirm-report.md` under `/root/runs/flamethrower-2026-12-22/`; work log
  `agent_work/worklog/2026-12-23-strengthen-confirm-fable.md`.
- Per-slice records: `/root/runs/flamethrower-2026-12-22/build-progress.md`; how to run each
  demo: README.md.
- Follow-up batch on Nick's rulings of 2026-12-23, branch `opus/followups`, built by Opus
  5.5, merged: SOL-1 fix (a guard per attempt removes its directory and cgroup when the
  agent dies, PLAN.md 2.4), the slice 4 cancel leg (`internal/clustertest`),
  `gc --delete` re-checks its lock, Sol's cases promoted (`make probe-s8` added), the
  rebuild ruling recorded. Fable's review found F1 (the guard left the cgroup when the
  VMM was running); Opus repaired it (ffbc097, dbfe019, e1e3f8d); Fable's confirm review
  passed at e1e3f8d: Sol's `s4-left-down` 12 of 12, red again with the fix reverted, gate
  `PASS` on its first run. Reports: `followups-report.md`, `followups-review-report.md`,
  `followups-repair-report.md` and `followups-confirm-report.md` under
  `/root/runs/flamethrower-2026-12-22/`; work log
  `agent_work/worklog/2026-12-23-followups-confirm-fable.md`.
- ARM removal on Nick's ruling of 2026-12-23 (PLAN.md D26), branch `opus/arm-removal`
  (9ec2184 … d000ed7), built by Opus 5.5, merged: arm64 builds, guest image and pins, the
  emulated and native demo legs, the emulator probe and the ARM-only arch branching are
  gone; non-x86 hosts are refused by explicit guards. Fable's review passed at d000ed7:
  gate `PASS` on its first run (31/31, 15/15, 15/15), `demo-s0` … `demo-s8` and
  `probe-s8` all `PASS` from an emptied store. Reports: `arm-removal-report.md` and
  `arm-removal-review-report.md` under `/root/runs/flamethrower-2026-12-22/`; work log
  `agent_work/worklog/2026-12-23-arm-removal-review-fable.md`.

- UX guide for people submitting work, [docs/ux-work-guide.md](docs/ux-work-guide.md), branch
  `docs/ux-work-guide` (3aaeb99, 0bf80e1), written by Opus 5.5, merged. Fable's review
  passed: every command, flag and spec field checked against the CLI on `main`, the worked
  example followed verbatim on a cluster started as README says, and the flows rerun on
  real VMs; the review fixed four wording nits and added three rough edges (25 now).
  Reports: `ux-doc-report.md` and `ux-doc-review-report.md` under
  `/root/runs/flamethrower-2026-12-22/`; work log
  `agent_work/worklog/2026-12-23-ux-work-guide-review-fable.md`.

## In progress

- Drain-deadline fix, branch `fable/drain-deadline` (worktree
  `/root/runs/flamethrower-drain-retry-2026-12-24/wt`), built by Fable 5.2 on Nick's
  ruling of 2026-12-24 (a seat exception for this one item): the drain deadline and the
  exit after a `superseded` fence abandon a Complete that is still being retried
  (`Node.completeAttempt`, `internal/agent/node.go`); the attempt stays held and
  `flamed`'s loss path settles it from the uploaded outcome (PLAN.md sections 2.3 and
  2.4, edited). Witness: `internal/agent/complete_abandon_test.go`, red on the code
  before the fix. Astra's review asked for one repair round, done 2026-12-25: PLAN.md
  section 2.3 now says when the outcome is read and that an attempt `flamed` had already
  declared `LOST` loses its late success when its Complete is abandoned (accepted;
  owner question
  `agent_work/questions/2026-12-25-abandoned-complete-of-a-settled-lost-attempt.md`),
  and the witness waits on events, with no sleep. **The gate has not passed on the
  repaired branch:** three runs, three `GATE: FAIL`, all at `make test-int`; run 1 on
  `TestLeftDownNodeKeepsNoAttemptState` (unexplained, passes alone 3 of 3, not on this
  change's path; `agent_work/pain-points/2026-12-25-gate-drops-failed-test-output.md`),
  runs 2 and 3 only on the known `TestAgentAgainstControlPlane` coverage flake
  (`stopped:collect_timeout`). Every other gate step passed each time. A green gate is
  still owed before merge. Next: Astra's confirm review
  (dispatched by the coordinator; Astra has the final call on disputed items), then
  merge on PASS. Briefs, reports and evidence:
  `/root/runs/flamethrower-drain-retry-2026-12-24/` (`build-report.md`,
  `review-report.md`, `repair-report.md`, `evidence/`, `review-evidence/`,
  `repair-evidence/`); work logs `agent_work/worklog/2026-12-25-drain-deadline-fable.md`
  and `agent_work/worklog/2026-12-25-drain-deadline-repair-fable.md`.

## Next, in order

0. The gate's flake, its own unit of work on `main`: `TestAgentAgainstControlPlane`
   intermittently ends at coverage 14/15 (`stopped:collect_timeout` never reached);
   `agent_work/pain-points/2026-12-23-agent-property-gate-flake.md`. Until it is fixed, a
   gate that fails only with that signature is rerun once.
1. The minors deferred by the repair round and the re-review's follow-ups, one unit each,
   from `agent_work/questions/2026-12-23-deferred-review-minors.md` (A1 and A3 done in
   the follow-up batch; A2 built on `fable/drain-deadline`, in review). Known and unbuilt: the blob cache trusts any
   file named by a digest after a restart (PLAN.md slice 9).
   Small, from the confirm review: make the agent property's `prepVM` always start its
   own hang job, so the self-fence region is reached in every case and not only in every
   run (`agent_work/kb/agent-property.md`).
2. Make cache entries world-readable so a jailed agent links rather than copies the
   kernel and rootfs into each chroot (docs/knowledge/jailer.md).
3. Parked by Nick (2026-12-23), not to be started: slice 9 (power loss; I15).

## Open decisions and blockers

- Planner: `agent_work/questions/2026-12-23-deferred-review-minors.md`, part B (stage-failure
  reason, a commit meaning "output invalid", an auth error kind): each needs a plan change.
- Planner (from the strengthening work): `agent_work/questions/2026-12-23-drain-of-lost-node.md`,
  `2026-12-23-demo-s4-upload-kill.md`, `2026-12-23-preflight-info-rows.md`.
- Planner / Nick (from the follow-up batch): `agent_work/questions/2026-12-23-followups-open-points.md`
  (Complete's `recorded` flag, `flame job cancel` not resending, the Redpanda reference).
- Decided by Nick, 2026-12-23: rebuild stays best effort on unreadable spec/result
  documents (lead L237-1; durability is delegated to the object store); recorded in
  `docs/knowledge/operating-flamethrower.md`. SOL-1's stronger cleanup oracle stands and
  is built (answered question in `agent_work/questions/answered/`).
- Planner: `agent_work/questions/2026-12-23-release-after-lease-expiry.md` (is Release of an
  already-expired lease ABANDONED or LOST?). The code and model say ABANDONED for now.

- Nick: the questions still open in PLAN.md section 11 (4, 5 and 10 are settled). The ones
  that could change the design are 1 (is "work" batch jobs?) and 2 (do guests need
  network?).
- Decided by Nick, 2026-12-23: **ARM support removed** (PLAN.md D26). The platform is
  x86_64 only. No suitable ARM hardware is expected: the Pi 3 cluster lacks the interrupt
  controller (GIC) Firecracker requires, a replacement cluster is uncertain and possibly
  never, and Apple Silicon cannot run these KVM guests. The arm64 builds, guest image and
  pins, the emulated and native demo legs and the hardware runbook are gone; git history
  keeps them.
- Nick, optional, from the ARM removal's review (nothing waits on either): the
  darwin/arm64 build of the `flame` client went with the rest, and restoring a Mac client
  would be a plan change under D26; the emulator package D25 installed on vm-1
  (`qemu-system-arm`, 79 MB) is still installed and nothing uses it.
- lab-tools builder: branch `feat/firecracker-host-setup` (33d9482, a5734db) was reviewed by
  Fable on 2026-12-23 and not merged: a failed smoke-rootfs build is stamped as done, and
  its README has factual errors. Neither affects the binaries Flamethrower uses at
  `/opt/lab-firecracker`, so nothing here waits on the repair (PLAN.md section 6.1).

## Resume

- Work on a branch per unit of work in a worktree; `main` holds only landed work.
- `opus/build`, `opus/strengthen`, `opus/followups` and `opus/arm-removal` are merged; start new work from `main`. The build run was
  `/root/runs/flamethrower-2026-12-22/run-opus-build.sh`; it writes `opus.done` when it ends. Run records for the planning round
  are under `/root/runs/flamethrower-2026-12-22/` (`fablefinal.done` marks this revision).
- To check the host is still able to run VMs: `agent_work/scripts/kvm-smoke.sh`.
- If a bucket demo fails with HTTP 500 "no writable volumes", the development store is
  full: `scripts/clean-demo-store.sh` (no demo running) empties the demo bucket.
