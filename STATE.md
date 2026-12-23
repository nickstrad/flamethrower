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

## Sol reassigned slices 2/3/7 checkpoint

In progress in this clone on `sol/adversarial`. Landed product target: origin/main
`2b8d091`; merge checkpoint `97f000c` incorporates it without product edits. Priority
sequence: repair, expiry, GC, pages, decide, store, then submit/backlog/damage.
Case drivers live in `agent_work/adversarial/sol/`; new evidence in `evidence/237/`.
Owned Compose project `flamethrower-adv-sol` uses 35432/38333. First repair trial exposed
a proxy fixture error (GET body decoded as PUT), documented in pain points. No product
finding attributed. Resume from case logs and process pidfiles printed by Cluster.

Priority cases now passed in owned trials: s3-repair, s3-expiry, s7-gc,
s7-pages, s2-decide, s2-store. s2-submit passed with one grant/execution.
Backlog chain stopped after two fixture failures (DTO shape, then oracle wrongly
expected head-of-line bypass; D23 requires stopping). A fresh correction unit is
needed; no product break is asserted. Damage copies are running.

Backlog fixture correction prepared by fresh Codex unit on `sol/backlog237` in
`/tmp/flamethrower-sol237-backlog`. It loses the first occupied grant's reply,
replays its identity while free changes, checks D23 blocking behind the two-slot
job, then releases twice and lets a real agent drain. Syntax and whitespace checks
pass; runtime execution is deliberately left to the parent in the lane clone.

Corrected backlog trial passed at `937c13f`: immutable replay, D23 blocking,
conserved reservations and all four runnable outputs verified within the derived
bound; only ARM-ineligible work remained pending. All nine cases reached in initial
trials. No verified product break; L237-1 tracks administrative damage policy.
Final ordered replay and independent review are next. Standard scoped gate ended
PENDING(test-int); it intentionally avoided the shared-store restart target.

Independent Sonnet review of 6f5306e returned FAIL on three test oracles (not product
findings): stale Complete error identity, cache eviction/cap pressure, exact post-loss
charges. The initial ordered replay completed 8 PASS / 1 LEAD, but those three PASS
claims are withdrawn pending strengthened reruns. Initial review and replay are kept
in evidence/237/review-initial.md and v1-* files. One repair round adds exact oracles,
same-job dual finalization crashes, ADMITTING-window submit, full GC deletion categories,
lock reasons and explicit damage projections. New ordered replay and fresh confirmation
must pass before closeout.

Fresh submit-window fixture unit prepared on `sol/submit237-window` in
`/tmp/flamethrower-sol237-submit`: the real binary's first spec PUT is held after
persistence while SQL says ADMITTING, the tag moves, and normalized/conflicting
resends race. Only the original API acknowledgement is then lost; one real agent
executes that same job. Syntax/diff checks pass. Runtime validation belongs to the
parent in the lane clone; no services or VMs were launched by this unit.
