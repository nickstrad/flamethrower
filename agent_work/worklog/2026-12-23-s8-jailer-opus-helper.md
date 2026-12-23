# Slice 8: jailer integration — Opus 5.5 (helper) — 2026-12-23

Branch / commits: `helper/jailer` (cut from `opus/build` c4547a4); SHAs in `git log
origin/opus/build..helper/jailer`.

## What was done

- `internal/vmm/firecracker/jail_linux.go`: opt-in `Config.Jail{Binary, UID, GID}`
  (default uid/gid 64000, no user created). Per-attempt chroot under
  `<attempt dir>/jail/`, drives and log hard-linked and chowned, kernel/rootfs linked or
  copied read-only, chroot removed after the attempt. Jailer launched with
  `--cgroup-version 2` and no `--cgroup`/`--parent-cgroup`, so the clone3-born VMM stays in
  the attempt cgroup; seccomp left at Firecracker's default.
- Parent death: the jailer's uid drop clears Pdeathsig, so a root watchdog `sh` in the
  attempt cgroup writes `cgroup.kill` when the runner's pipe hits EOF; it also holds the
  slot lock (the jailer closes inherited fds).
- Both launchers (config-file, SDK) support it; the SDK dials the in-chroot socket through
  `/proc/self/fd/<dirfd>/fc.sock` and skips its host-path validation.
- Plumbing: `flame run-local --jailer/--jail-uid/--jail-gid`, `flame-agent` same flags with
  `FLAME_JAILER`/`FLAME_JAIL_UID`/`FLAME_JAIL_GID`, `flame preflight --jailed`.
- Verified: `FLAME_TEST_KVM=1 go test -count=1 -p 1 -timeout 30m ./internal/vmm/... ./internal/agent/...`
  all PASS (both jailed contract suites, both unjailed suites, confinement + launcher-kill
  test, chroot-removal test); negative control without the watchdog's kill line failed as
  expected; `FLAME_JAILER=/opt/lab-firecracker/bin/jailer scripts/demo-s1.sh` and plain
  `scripts/demo-s1.sh` `VERDICT: PASS`; `bin/flame preflight --no-services --jailed`
  `VERDICT: PASS`.
- Not done: running the jailed agent under the systemd unit, aarch64, demo-s8 (the rest of
  slice 8: admission control, bombs, disk fill, HTTP fault harness). `make test-int` not
  run by this unit (no control-plane code changed; the shared compose project is another
  agent's, see the gate notes in the report).

## Pain points

- `agent_work/pain-points/2026-12-23-jailer-socket-path-too-long.md` (new).
- `agent_work/pain-points/2026-12-23-jailer-clears-pdeathsig.md` (new).

## Scripts

none — every check is a Go test (`internal/vmm/runnertest/jail_test.go`,
`internal/vmm/firecracker/jail_linux_test.go`) or an existing demo run with
`FLAME_JAILER` set; no new command sequence worth keeping as a script.

## Knowledge

- `docs/knowledge/jailer.md` (new): the contract a caller may rely on with the jailer on.
- `agent_work/kb/jailer-gotchas.md` (new): Pdeathsig, fd closing, cgroup flags, socket
  length, SDK validation, chroot naming, leftovers.
- `docs/knowledge/operating-flamethrower.md`, `docs/knowledge/README.md`,
  `agent_work/kb/README.md` (index and agent variables updated).

## Questions

none — the jailer made nothing in the plan impossible; the remaining unknowns (systemd
unit, aarch64, per-attempt copy cost on the agent path) are listed in
`docs/knowledge/jailer.md` under "Not covered".
