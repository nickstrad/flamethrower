# STATE — Flamethrower

**Goal.** A control plane that sends work to a cluster of Firecracker microVMs, with nodes
joining and leaving, object storage as the durable record and Postgres for live and cached
data. Spec and plan: [PLAN.md](PLAN.md). Standards: [CODING-APPROACH.md](CODING-APPROACH.md).
Agent rules: [AGENTS.md](AGENTS.md).

**Status (2026-12-23, Opus build run).** Slices 0–8 built on branch `opus/build`; every
harness `VERDICT: PASS` except slice 5 (`PENDING`: emulated and native ARM legs) and the
slice 1 ARM leg (`PENDING`: qemu is installed, the driver is not written). Not yet reviewed
(Fable reviews Opus builds) or merged to `main`. Nick's rulings on PLAN.md section 11
questions 4, 5 and 10 are in the plan, which gained slice 9 (not built).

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
- Per-slice records: `/root/runs/flamethrower-2026-12-22/build-progress.md`; how to run each
  demo: README.md.

## In progress

- Nothing. The build run (`run-opus-build.sh`) ends after its summary; `opus/build`
  waits for Fable's review.

## Next, in order

1. Fable review of `opus/build`; merge to `main` only on PASS. The review should weigh one
   defect already found by reading: the blob cache trusts any file named by a digest after
   a restart (PLAN.md slice 9, "Built").
2. Make cache entries world-readable so a jailed agent links rather than copies the
   kernel and rootfs into each chroot (docs/knowledge/jailer.md).
3. Write the driver for `make demo-s1-arm64` (attach the job drives under the QEMU profile
   in PLAN.md section 9, check the output and commit record). Small; it turns the emulated
   ARM leg of slices 1 and 5 from `PENDING` into a result.
4. Slice 9 (power loss without pulling power; I15).
5. The native ARM leg, only if Nick provides arm64 hardware with a GIC.

## Open decisions and blockers

- Builder: the gate fails at random on `opus/build`. `TestRebuildAndGCProperty_I10_I14`
  fails from seed 9700381385910583831 (four cancelled running jobs, then a claim that gets
  no grant): `agent_work/questions/2026-12-23-rebuild-property-fails-on-four-cancels.md`.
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
- Build branch `opus/build` in `/root/Software/flamethrower`. The build run is
  `/root/runs/flamethrower-2026-12-22/run-opus-build.sh`; it writes `opus.done` when it ends. Run records for the planning round
  are under `/root/runs/flamethrower-2026-12-22/` (`fablefinal.done` marks this revision).
- To check the host is still able to run VMs: `agent_work/scripts/kvm-smoke.sh`.

## Sol campaign checkpoint

Sol's isolated lane clone `/root/Software/flamethrower-adv-sol`, branch `sol/adversarial`, is based on e8d35f8. All 13 named cases have first-pass execution. One major verified slice 4 cleanup-oracle break (SOL-1), one slice 5 diagnostic lead; see `agent_work/adversarial/FINDINGS-sol.md`. No product files changed. Private Compose project: `flamethrower-adv-sol`, ports 35432/38333.

Initial artifact commit: f728a88. Sonnet independent review returned NITS and supported the verified break and lead. The first sequential replay reproduced SOL-1 and passed 10 other cases; two fixture observations needed stronger barriers. The single repair round corrects those and fills the review's coverage gaps. Targeted repair checks passed: drive extraction, both local launchers with exact slot reacquisition, delegated placement, immediate and stalled endpoints, live/quiescent telemetry and both jailed reserve variants.

Next: replay the repaired lane in order, obtain fresh Sonnet confirmation, then push, external report and DONE. Fixtures start their own binaries and save exact PID files and immutable driver source hashes; no lingering product process is needed to resume. Private dependencies remain on 35432/38333. See the evidence directory for first-pass and repair logs. Named Opus and Pi runs were already independently complete before this campaign.
