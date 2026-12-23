# STATE — Flamethrower

**Goal.** A control plane that sends work to a cluster of Firecracker microVMs, with nodes
joining and leaving, object storage as the durable record and Postgres for live and cached
data. Spec and plan: [PLAN.md](PLAN.md). Standards: [CODING-APPROACH.md](CODING-APPROACH.md).
Agent rules: [AGENTS.md](AGENTS.md).

**Status (2026-12-23, after the re-review).** Slices 0–8 are on `main`: Fable's re-review
of the repair round passed and `opus/build` was merged (the merge commit is the tip of
`main` at that point; `git log --merges -1 main`). The full gate passes and every demo
prints `VERDICT: PASS` except slice 5 and the slice 1 ARM leg (`PENDING`: ARM legs). Slice
9 is planned and not built. The repository has no CI; the gate run is the verification.

## Done

- Plan final (2e4e09f … 30704ed); dispositions in PLAN.md section 12.
- Slice 0 (1156acb): skeleton, compose, gate, slot locks, cgroups, `flame preflight`.
- Slice 1 (1156acb): flame-init, guestio, runners, `flame run-local`, `demo-s1`.
- Slice 2 (6723a49, 13ea891, d04abe7): `flamed`, `flame-agent`, `flame debug audit`,
  `demo-s2`; I4/I11/I12 concurrent families; blob-cache properties.
- Slices 3–4 (10b17fb and the CLI-resend commit): crash points, `demo-s3`, `demo-s4`.
- Slice 5 (d24dec8): aarch64 image, env config, systemd unit, `demo-s5`.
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
  (no simulation for power loss), D25 (qemu installed), I15 and slice 9 added; the emulated
  ARM profile corrected and booted ([docs/knowledge/arm64-legs.md](docs/knowledge/arm64-legs.md)).
  Report: `/root/runs/flamethrower-2026-12-22/fable-rulings-report.md`.
- Build review (Fable, FAIL) and its repair round (Opus): findings 1–7 fixed with
  catching tests, minors fixed or deferred with reasons. Commits 2d1f6e6 … a98492c;
  report `/root/runs/flamethrower-2026-12-22/build-repair-report.md`; gate `PASS` at
  a98492c; demos rerun on a store emptied by `scripts/clean-demo-store.sh`.
- Re-review (Fable, PASS, 2026-12-23) at 9a1488b: gate `PASS`, the mutation checks for
  findings 1 and 2 rerun, `demo-s3`, `demo-s4` and `demo-s7` `PASS` on an emptied store.
  Report `/root/runs/flamethrower-2026-12-22/build-rereview-report.md`; work log
  `agent_work/worklog/2026-12-23-build-rereview-fable.md`.
- Per-slice records: `/root/runs/flamethrower-2026-12-22/build-progress.md`; how to run each
  demo: README.md.

## In progress

- Nothing.

## Next, in order

1. The minors deferred by the repair round and the re-review's follow-ups, one unit each,
   from `agent_work/questions/2026-12-23-deferred-review-minors.md`. First: the slice 4
   cancel leg with `flamed` killed on both sides of the result write (plan-named, still
   owed), then the Complete retry that can hold a drain past its deadline. Known and
   unbuilt: the blob cache trusts any file named by a digest after a restart (PLAN.md
   slice 9).
2. Make cache entries world-readable so a jailed agent links rather than copies the
   kernel and rootfs into each chroot (docs/knowledge/jailer.md).
3. Write the driver for `make demo-s1-arm64` (attach the job drives under the QEMU profile
   in PLAN.md section 9, check the output and commit record). Small; it turns the emulated
   ARM leg of slices 1 and 5 from `PENDING` into a result.
4. Slice 9 (power loss without pulling power; I15).
5. The native ARM leg, only if Nick provides arm64 hardware with a GIC.

## Open decisions and blockers

- Planner: `agent_work/questions/2026-12-23-deferred-review-minors.md`, part B (stage-failure
  reason, a commit meaning "output invalid", an auth error kind): each needs a plan change.
- Planner: `agent_work/questions/2026-12-23-release-after-lease-expiry.md` (is Release of an
  already-expired lease ABANDONED or LOST?). The code and model say ABANDONED for now.

- Nick: the questions still open in PLAN.md section 11 (4, 5 and 10 are settled). The ones
  that could change the design are 1 (is "work" batch jobs?) and 2 (do guests need
  network?).
- Nick: the Pi cluster is four Pi 3 Model B boards, which cannot run Firecracker, and is
  powered off. The native ARM result stays `PENDING` until he provides arm64 hardware with
  a GIC (PLAN.md section 9). No Pi is power-pulled.
- lab-tools builder: branch `feat/firecracker-host-setup` (33d9482, a5734db) was reviewed by
  Fable on 2026-12-23 and not merged: a failed smoke-rootfs build is stamped as done, and
  its README is wrong about the Pis. Neither affects the binaries Flamethrower uses at
  `/opt/lab-firecracker`, so nothing here waits on the repair (PLAN.md section 6.1).

## Resume

- Work on a branch per unit of work in a worktree; `main` holds only landed work.
- `opus/build` is merged; start new work from `main`. The build run was
  `/root/runs/flamethrower-2026-12-22/run-opus-build.sh`; it writes `opus.done` when it ends. Run records for the planning round
  are under `/root/runs/flamethrower-2026-12-22/` (`fablefinal.done` marks this revision).
- To check the host is still able to run VMs: `agent_work/scripts/kvm-smoke.sh`.

## Sol campaign checkpoint

**Complete.** Sol's isolated clone `/root/Software/flamethrower-adv-sol`, branch `sol/adversarial`, tests product base e8d35f8. Fixture commits: 2a15466, f728a88 and b3d6e47; final evidence: c2c2079. Final replay at b3d6e47: all 13 named cases reached; 12 PASS and one major verified slice 4 cleanup-oracle break (SOL-1). One slice 5 diagnostic lead (L5-1). Findings and coverage: `agent_work/adversarial/FINDINGS-sol.md`; evidence: `agent_work/adversarial/sol/evidence/replay.tsv`.

Independent Sonnet review and fresh confirmation returned NITS. Their remaining closeout evidence/wording items are addressed in `evidence/closeout.md`; no independent PASS or product landing is claimed. The overlay tests passed -race. No product source changed.

No work is in flight. Private fixture services/volumes and recorded runtime directories are removed, and both review worktrees are removed. Named Opus and Pi runs were independently complete before this lane; final audit also records Astra complete. Resume a reproduction from FINDINGS setup (private Compose project on 35432/38333), then `bash agent_work/adversarial/sol/run.sh <case> 731`. SOL-1 intentionally exits 1. Nick owns elevation proposals and the cleanup-contract decision; the planner retains expired-Release semantics. Report handoff: `/root/runs/flamethrower-2026-12-22/adv-report-sol.md`; completion marker: `advsol.done` beside it. Next: Nick triages SOL-1/L5-1 and elevation proposals. No automated follow-up is queued.
- If a bucket demo fails with HTTP 500 "no writable volumes", the development store is
  full: `scripts/clean-demo-store.sh` (no demo running) empties the demo bucket.

## Sol reassigned slices 2/3/7 — complete

Goal/spec: the nine cases in /root/runs/flamethrower-2026-12-22/adv-plan.md against
landed product `2b8d091b6e3b6ce64f303e54a8ffedbd39604a6d`, without product edits.

Status: 9 reached; 8 PASS / 1 LEAD / 0 VERIFIED BREAK / 0 NOT REACHED. Final findings:
agent_work/adversarial/FINDINGS-sol.md (reassigned lane section).

Done: main merged at 97f000c; strengthened ordered replay at 5a10fbf, all Go overlays
under -race and rapid families at 10 checks each (lease boundaries separately).
Final same-job ADMITTING/independent fixture-hash s2-submit rerun at d416533 passed.
Effective test revisions: evidence/237/replay.tsv under agent_work/adversarial/sol/;
ordered-replay.tsv preserves the single-revision run. No product source diff.

Validation: owned test-int PASS, 8 allowlisted skips and none unexpected. Scoped standard
gate remains explicitly PENDING(test-int), avoiding its shared restart target. First
Sonnet fixture FAIL was repaired; fresh confirmation returned NITS, with all blocking
gaps and smaller repairs confirmed and no material overclaim. Launch/revision metadata
nits are clarified. Later cache eviction has no separate mutation claim.

Cleanup: owned processes departed; 32 recorded runtime directories, 25 empty owned
cgroups and the private Compose services/volumes removed. Unrelated named runs
accounted for; review/build helper worktrees removed. No background work is in flight.

Open: planner owns L237-1 (administrative rebuild policy on corrupt durable records),
filed in agent_work/questions/2026-12-23-sol237-corrupt-rebuild-policy.md. No product
break is alleged. Original lane SOL-1/L5-1 remain separate and were not rerun here.

Handoff: /root/runs/flamethrower-2026-12-22/adv-report-sol-237.md; completion marker
advsol237.done beside it. Branch sol/adversarial, this clone. No main merge. Resume only
for triage/reproduction: README owned Compose/build setup, then SOL237_RACE=1 run.sh CASE
731 from the seat directory path. No automated follow-up is queued.
