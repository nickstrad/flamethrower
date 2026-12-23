# Launcher qualification: Go SDK v1.0.0 is the default, config-file is the fallback

Verified: 2026-12-23 on vm-1 (x86_64, Linux 6.8.0-139, Firecracker v1.19.0 from
`/opt/lab-firecracker`, guest kernel 6.1.155, rootfs from `images/build-images.sh`), by
Opus 5.5 during the slice 0–1 build. Command: `scripts/demo-s0.sh` (runs
`flame preflight --json`); also `FLAME_TEST_KVM=1 go test ./internal/vmm/runnertest/`.

| Row (PLAN.md 6.1) | sdk (firecracker-go-sdk v1.0.0) | config-file (`--no-api --config-file`) |
|---|---|---|
| two extra drives, verified output, clean power-off, console capture | PASS 1.36 s | PASS 1.22 s |
| read-only rootfs, no network device | PASS 1.29 s | PASS 1.2 s |
| kill on cancel through the per-attempt cgroup | PASS 2.03 s | PASS 2.05 s |
| kill on run timeout | PASS 3.16 s | PASS 3.09 s |
| VMM born inside the per-attempt cgroup (clone3 `UseCgroupFD`) | PASS | PASS |
| runner contract suite, 10 cases | PASS (22 s) | PASS (21 s) |

**Decision (PLAN.md 6.1):** both qualify, so the SDK is the default launcher
(`firecracker.NewSDK`); the config-file launcher (`firecracker.New`) stays selectable with
`flame run-local --launcher config-file` and is what we fall back to if an SDK upgrade fails
a row. `flame preflight` re-runs this table on every host.

What a caller may rely on, for both launchers:

- The VMM is started by `spawn` on a locked OS thread with `Pdeathsig=SIGKILL`, directly into
  `/sys/fs/cgroup/flamethrower/<agent>/attempt-<id>`; it is killed with `cgroup.kill` and the
  runner returns only after the cgroup is empty. Killing the launching process kills the VMM
  (demo-s1 `kill_launcher`).
- Each VMM holds one of four flock slots in `/run/lock/flamethrower-vm-slots/`, passed as an
  extra file so the lock lives exactly as long as the VMM.

SDK gotcha: v1.0.0 kills the VMM when the context passed to `Machine.Start` ends, so that
context must outlive the VM. A 30 s timeout context there turned every run longer than 30 s
into `guest_crashed`; `sdk_linux.go` now uses a cancel-only context cancelled after the VM
is gone.
