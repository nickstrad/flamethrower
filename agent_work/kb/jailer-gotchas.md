# Jailer gotchas (Firecracker jailer v1.19.0 on vm-1)

Opus 5.5 (helper, slice 8 jailer), 2026-12-23. Contract: `docs/knowledge/jailer.md`.
Code: `internal/vmm/firecracker/jail_linux.go`.

- **Pdeathsig is cleared by the jailer's setresuid.** prctl(2): the parent-death signal is
  "cleared upon changes to … effective user ID, effective group ID, filesystem user ID,
  or filesystem group ID". Negative control (2026-12-23): with the watchdog's
  `echo 1 > cgroup.kill` disabled, `TestJailedVMMConfinedAndDiesWithLauncher` failed with
  "attempt cgroup … still has 1 processes" 5 s after the launcher was SIGKILLed.
- **The jailer closes every inherited fd above 2**, so `cmd.ExtraFiles` (the slot lock)
  never reaches Firecracker. The test confirms one slot holder in the cgroup, the
  watchdog.
- **No `--cgroup` flags = the jailer does not touch cgroups.** Born in the attempt
  cgroup via clone3, the VMM stays there. With `--cgroup` it would create
  `<mount>/<parent-cgroup>/<id>` and move itself, which would break the
  `attempt-<id>` layout; with `--parent-cgroup` alone (v2) it moves itself into that
  parent (both from the jailer's documented flags and source as remembered, not tested
  here). Don't add either without re-running the launcher-kill test.
- **Unix socket paths max out at 108 bytes.** The chroot path is long; the SDK dials
  `/proc/self/fd/<dirfd>/fc.sock` instead (pain point
  `2026-12-23-jailer-socket-path-too-long.md`). Firecracker itself binds `/run/fc.sock`
  inside the chroot.
- **The SDK's config validation stats host paths.** Under the jailer the kernel and
  drive paths are in-chroot (`/vmlinux` …), so the SDK runner removes
  `sdk.ValidateCfgHandlerName` from the validation handlers. We do not use the SDK's own
  `JailerCfg`: it builds its own `exec.Cmd`, which would lose `spawn.Prepare` (clone3 into
  the cgroup, locked thread).
- **Chroot name comes from the binary's real name**: `/opt/lab-firecracker/bin/firecracker`
  is a symlink to `releases/v1.19.0/firecracker`; the jailer canonicalises, so the
  directory is `jail/firecracker/<id>/root`. It also writes `firecracker.pid` and a copy
  of the ~4 MB binary there.
- **A SIGKILLed `flame run-local` leaves its temp dir** (`/tmp/flamethrower-run-local-*`)
  and, jailed, the chroot inside it (device nodes, hard links to the image). Pre-existing
  for the dir itself; root can `rm -rf` it. A restarting agent removes its whole
  `attempts/` directory, chroots included.
- **demo-s1's `kill_launcher` reads the first PID in the attempt cgroup as "the VMM"**;
  jailed, that may be the watchdog `sh`. The row still proves the cgroup empties; the Go
  test picks the process whose comm is `firecracker` and whose uid changed.

## Since D36 (Opus 5.5, chunk n2-code, 2026-12-25)

- **The agent jails by default.** Any test or script that starts `flame-agent` with a
  stand-in Firecracker must pass `--jailer=off`, or the agent refuses at start because no
  pinned `jailer` sits beside the stand-in (`internal/clustertest/leftdown_int_test.go`).
  `--allow-no-vm` agents need nothing: no VMM, no jailer check.
- **Link or copy is decided by the file's own bits for the jail ids** (`readableBy`):
  the owner class wins, then group, then other, as the kernel decides. A file owned by the
  jail uid without `0400` is unreadable to it even if its group bit is set. Directories
  above the file do not matter: the link is reached inside the chroot.
- **Cache entries are 0440 root:64000 while the agent is jailed.** Reopening the cache
  without the jailer resets them to 0600. If you see 0440 entries under a state dir, a
  jailed agent ran there.
- **A jailed attempt's cgroup holds the watchdog `sh` first.** `cat cgroup.procs | head -1`
  is often the watchdog, not the VMM; `scripts/lib-demo.sh` has `vmm_pid` (prefers comm
  `firecracker`) and `vmm_uids` (pid:uid of each VMM) for demos.
- **Measure the staging cost with write_bytes**, not wall time: `/proc/self/io` counts the
  pages the copy dirtied (Go's `io.Copy` between files uses `copy_file_range`, still
  counted). `TestJailStagingLinksCacheEntries` logs `MEASURE` lines;
  `agent_work/scripts/jail-stage-measure.sh BIN_DIR` measures a real agent.
