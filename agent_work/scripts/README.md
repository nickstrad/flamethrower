# agent_work/scripts

Reusable scripts, probes and harness drivers for agents working on this repository. Check
here before writing a new one. Rules (from `agent_work/README.md`): every file has an index
line below saying what it does, how to run it, what it showed the last time it ran, and
who added it and when. Update the "last run" note when you use one. Broken scripts are
fixed or deleted. Go tools, when there are any, live in their own module in this folder so
the product module's dependency rules are unaffected.

`flame preflight` (slice 0, `make preflight`, `scripts/demo-s0.sh`) replaces `kvm-smoke.sh`
for the v1.19.0 pair; `kvm-smoke.sh` still tests only the old v1.17.0 install. Product demo
drivers live in `scripts/demo-sN.sh`, not here.

## Index

- `kvm-smoke.sh [KERNEL] [ROOTFS] [SECONDS]` — checks `/dev/kvm` from the current execution
  context and boots one throwaway Firecracker microVM with `--no-api --config-file`, on a
  copy of the rootfs; passes when the guest kernel starts and a marker (default `login:`,
  override with `KVM_SMOKE_MARKER`) appears on the serial console. Works on x86_64 and
  aarch64 hosts (picks boot arguments by `uname -m`). Run from anywhere. Last run: vm-1,
  2026-12-23, `VERDICT: PASS` (Firecracker v1.17.0, guest Linux 4.14.174 from the shared
  hello image; aarch64 path not yet run on any device). Added by Fable 5.2, plan, 2026-12-23.
- `check-agent-work.sh <base-ref>|--all` — fails unless the change adds a work-log file
  with all four sections filled, every path it names exists, every script here has an
  index line, and every pain point has a `Reporter:` line. Run from anywhere in the repo.
  Last run: 2026-12-23, `--all` on the first commit: OK; also failed as intended on a work
  log with an empty section, a bare `none`, a dangling path and an unindexed script.
  Added by Fable 5.2, plan, 2026-12-23.
- `gate.sh <base-ref>` — the standard gate (CODING-APPROACH.md section 9): gofmt, vet,
  `go test ./...`, property budget, import check, cross-builds, check-agent-work. Takes the
  host-wide flock `/run/lock/flamethrower-gate.lock` so gates serialize. Since the repair
  round it also fails on integration tests that skip outside `gate-skip-allowlist.txt`
  and runs `make test-seeds` and `make test-s3-restart`. Last run: see the repair-round
  work log. Added by Opus 5.5, build, 2026-12-23.
- `qemu-arm64-probe.sh [IMAGE_DIR] [SECONDS]` — boots the pinned arm64 kernel and rootfs
  under `qemu-system-aarch64` with the profile in PLAN.md section 9 (PCI serial console,
  no network card), holding one VM slot lock, and checks that `flame-init` ran as PID 1 and
  the guest restarted with QEMU exit 0. It attaches no job drives: it checks the profile,
  not the guest protocol. Prints `VERDICT: PENDING` if QEMU is absent. Last run: vm-1,
  2026-12-23, `VERDICT: PASS` in about 3 s (QEMU 8.2.2, image from `opus/build`). Added by
  Fable 5.2, rulings pass, 2026-12-23.
- `check-imports.sh` — package boundary check: `internal/domain`, `control`, `agent`,
  `guestio` import no adapter, driver or SDK; `cmd/flame-init` imports only stdlib,
  `guestio` and `x/sys`; rapid only in tests and `*test` helper packages; OpenTelemetry
  and Prometheus only in `internal/telemetry` and `cmd/`. Fails if `go list` fails. Last
  run: 2026-12-23, OK. Added by Opus 5.5, build, 2026-12-23.
- `../adversarial/sol/run.sh <case-id> [seed]` — Sol's isolated campaign executor: key/drive/classification overlays, qualification and exact-PID/owned-process fixtures. Setup and coverage in `agent_work/adversarial/FINDINGS-sol.md`. Last run: Sol, 2026-12-23, all 13 lane cases reached: 12 PASS, SOL-1 reproduced, L5-1 remains a diagnostic lead. run-all.sh preserves the sequential replay; no CI elevation applied. Sources stay under the assigned seat directory per campaign plan.
- `gate-skip-allowlist.txt` — data, not a script: the tests the gate lets skip under
  `make test-int`, one glob and reason per line; anything else that skips fails the gate.
  Added by Opus 5.5, repair round, 2026-12-23.
- `../../scripts/clean-demo-store.sh [--prefix RUNID | --status]` (lives in `scripts/`
  because `demo_cleanup` calls it) — empties the `flamethrower-demo` bucket of the
  development SeaweedFS through `weed shell` (bucket delete frees its volumes) and
  vacuums; `--prefix` deletes one run's prefix; refuses a full clean while a demo's
  recorded PID is alive. Last run: vm-1, 2026-12-23, full clean: volumes 100/100 →
  35/100, ~4.3 GB deleted. Added by Opus 5.5, repair round, 2026-12-23.
- `../adversarial/sol/overlay237.sh <case> [seed]`, `../adversarial/sol/lane237.py <case>` and `../adversarial/sol/storetool/main.go` — reassigned lane helpers invoked by run.sh; private PG/SeaweedFS and real-process recovery/GC. Last run: Sol, 2026-12-23, repaired nine-case execution: 8 PASS / 1 administrative LEAD; Go overlays also passed -race.
- `../adversarial/sol/run237-all.sh [seed]` — serializes the nine reassigned cases in Fable's priority order, records exit receipts and replay TSV; stops on fixture failure. `../adversarial/sol/mutate237.sh [pages|cache-pin|cache-cap]` mutates one guard only via a scratch Go overlay to check the pages oracle. Last run: Sol, 2026-12-23, repaired ordered replay 8 PASS / 1 LEAD. Mutation probes for pages, cache-pin and cache-cap each detected the intended broken guard.
- `../adversarial/sol/overlay237.sh <case> [seed]`, `../adversarial/sol/lane237.py <case>` and `../adversarial/sol/storetool/main.go` — reassigned lane helpers invoked by run.sh; private PG/SeaweedFS and real-process recovery/GC. Last run: Sol, 2026-12-23, repaired nine-case execution: 8 PASS / 1 administrative LEAD; Go overlays also passed -race. Fresh backlog correction validates syntax and follows D23; parent runtime validation pending.
- `../adversarial/sol/validate237.sh` — runs standard test-int on owned ports 35432/38333, enforces the gate skip allowlist, checks workbench/whitespace and no product edits; avoids the gate's hardcoded shared restart. Last run: Sol, 2026-12-23, owned test-int PASS; 8 allowlisted skips, no unexpected skips; scoped workbench/whitespace/product-diff checks passed.
- `../adversarial/sol/trim237.py LOG...` — trims display padding only from explicitly named completed logs under evidence/237; never use on live logs. Last run: Sol, 2026-12-23, completed trial/replay audit padding normalized for git diff --check; semantic evidence unchanged.

- `../adversarial/sol/verify-submit237.py` — post-case check invoked by run.sh s2-submit: re-read winner tar, independently pack the original expected tree and compare payload/result digests. Last run: Sol, 2026-12-23, all three digests d4b260eb…1065 match (2048 bytes).

- `../adversarial/sol/cleanup237.py` — checks recorded PIDs departed and cgroups empty, verifies private container IDs/labels, removes owned fixtures/services/volumes and audits unrelated runs. Last run: Sol, 2026-12-23, 32 directories and 25 empty cgroups cleaned; unrelated named runs accounted for.
