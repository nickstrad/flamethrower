# agent_work/scripts

Reusable scripts, probes and harness drivers for agents working on this repository. Check
here before writing a new one. Rules (from `agent_work/README.md`): every file has an index
line below saying what it does, how to run it, what it showed the last time it ran, and
who added it and when. Update the "last run" note when you use one. Broken scripts are
fixed or deleted. Go tools, when there are any, live in their own module in this folder so
the product module's dependency rules are unaffected.

Planned by slice 0, not yet present: `gate.sh` (the standard gate) and `check-imports.sh`
(the package boundary check, including `cmd/flame-init`'s allowed imports). See
CODING-APPROACH.md section 9. Slice 0's `flame preflight` wraps and then replaces
`kvm-smoke.sh`; until then that script tests the old v1.17.0 install, not the v1.19.0
pair the plan builds on.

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
