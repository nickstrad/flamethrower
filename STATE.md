# STATE — Flamethrower

**Goal.** A control plane that sends work to a cluster of Firecracker microVMs, with nodes
joining and leaving, object storage as the durable record and Postgres for live and cached
data. Spec and plan: [PLAN.md](PLAN.md). Standards: [CODING-APPROACH.md](CODING-APPROACH.md).
Agent rules: [AGENTS.md](AGENTS.md).

**Status (2026-12-23, Opus build run).** Slices 0–8 built on branch `opus/build`; every
harness `VERDICT: PASS` except slice 5 (`PENDING`: emulated and native ARM legs) and the
slice 1 ARM leg (`PENDING`: no qemu). Not yet reviewed (Fable reviews Opus builds) or
merged to `main`.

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
- Per-slice records: `/root/runs/flamethrower-2026-12-22/build-progress.md`; how to run each
  demo: README.md.

## In progress

- Nothing. The build run (`run-opus-build.sh`) ends after its summary; `opus/build`
  waits for Fable's review.

## Next, in order

1. Fable review of `opus/build`; merge to `main` only on PASS.
2. Make cache entries world-readable so a jailed agent links rather than copies the
   kernel and rootfs into each chroot (docs/knowledge/jailer.md).
3. ARM legs once Nick answers PLAN.md section 11 q5 and a Pi is back.

## Open decisions and blockers

- Planner: `agent_work/questions/2026-12-23-release-after-lease-expiry.md` (is Release of an
  already-expired lease ABANDONED or LOST?). The code and model say ABANDONED for now.

- Nick: the ten questions in PLAN.md section 11. The ones that could change the design are
  1 (is "work" batch jobs?) and 2 (do guests need network?). Question 5 (install
  `qemu-system-aarch64` on vm-1) gates the emulated ARM leg of slice 1; without it that
  leg reports `PENDING`.
- Nick: the Pi cluster (pi-01..pi-04) is offline. The native ARM result stays `PENDING`
  until one Pi passes the runbook in PLAN.md section 9. Kernel changes and power-pull
  tests on a Pi need his word.
- Fable (reviewer): lab-tools branch `feat/firecracker-host-setup` (33d9482, a5734db) has
  not had its review. Flamethrower uses its install at `/opt/lab-firecracker` read-only by
  path and digest; if the review fails it, slice 0 installs the same pinned release.

## Resume

- Work on a branch per unit of work in a worktree; `main` holds only landed work.
- Build branch `opus/build` in `/root/Software/flamethrower`. The build run is
  `/root/runs/flamethrower-2026-12-22/run-opus-build.sh`; it writes `opus.done` when it ends. Run records for the planning round
  are under `/root/runs/flamethrower-2026-12-22/` (`fablefinal.done` marks this revision).
- To check the host is still able to run VMs: `agent_work/scripts/kvm-smoke.sh`.
