# The jailer: what a jailed VMM gets, and what still holds

Verified: 2026-12-23 on vm-1 (x86_64, Linux 6.8.0-139, cgroup v2, Firecracker and jailer
v1.19.0 from `/opt/lab-firecracker`, guest kernel 6.1.155), by Opus 5.5 (helper, slice 8
jailer). Commands: `FLAME_TEST_KVM=1 go test -count=1 -p 1 ./internal/vmm/...` (jailed
contract suites for both launchers, `TestJailedVMMConfinedAndDiesWithLauncher`,
`TestJailedRunRemovesChroot`); `FLAME_JAILER=/opt/lab-firecracker/bin/jailer
scripts/demo-s1.sh` → `VERDICT: PASS`; `bin/flame preflight --no-services --jailed` →
`VERDICT: PASS`.

**Opt-in.** `firecracker.Config.Jail{Binary, UID, GID}`; `Binary == ""` is off (the
default). Exposed as `--jailer PATH` / `FLAME_JAILER` and `--jail-uid` / `--jail-gid`
(`FLAME_JAIL_UID` / `FLAME_JAIL_GID`, 0 = 64000) on `flame run-local` and `flame-agent`, and
`flame preflight --jailed` (default on when `FLAME_JAILER` is set) adds the four
qualification rows for the SDK launcher under the jailer. Both launchers (SDK, config-file)
support it and pass the runner contract with it.

What a caller may rely on when the jailer is on:

- **Process.** The PID the runner starts is the jailer, which execs Firecracker in place
  (no `--daemonize`, no `--new-pid-ns`): that PID is the VMM. It runs as the jail uid/gid
  (all four of real, effective, saved, filesystem; default 64000, which has no passwd
  entry and is never created), with no capabilities, `NoNewPrivs 1`, seccomp mode 2
  (Firecracker's default filter; the runner never passes `--no-seccomp`), in its own mount
  namespace whose root is the chroot.
- **Chroot.** `<attempt dir>/jail/<firecracker binary's real name>/<attempt id>/root`.
  The jailer copies the Firecracker binary in, makes `/dev/kvm`, `/dev/net/tun`,
  `/dev/urandom` and `/dev/userfaultfd` there, writes `firecracker.pid`, and chowns the
  chroot root (0700) to the jail ids (observed during a run). The runner places: `/vmlinux` and `/rootfs.ext4`
  (hard links when the file is world-readable on the same filesystem, else a private 0400
  copy owned by the jail user; never chowned, so a jailed VMM cannot write the shared
  rootfs), `/input.drive`, `/output.drive` and `/firecracker.log` (hard links to the
  attempt directory's own files, chowned to the jail ids), `/vm.json` (config-file
  launcher) and `/run/` (mode 0700, the SDK's API socket `/run/fc.sock`). The runner
  removes the chroot before `Run` returns; the drives and the log stay at their usual
  paths in the attempt directory, so collection is unchanged.
- **Cgroup.** The jailer is born in the per-attempt cgroup by clone3 exactly as an
  unjailed VMM is. No `--cgroup` or `--parent-cgroup` is passed, so the jailer leaves it
  there (`--cgroup-version 2` is passed only so a future `--cgroup` uses v2). Stop,
  timeout and shutdown still kill through `cgroup.kill`, and `Run` still returns only
  after the cgroup is empty.
- **Parent death.** Pdeathsig does not survive the jailer: Linux clears it when the
  process's credentials change (prctl(2)). A watchdog keeps the guarantee: a root
  `/bin/sh` born in the attempt cgroup (so a host needs `/bin/sh`) holds the read end of
  a pipe whose only write end the runner holds; when the runner's process dies, the shell
  reads EOF and writes `cgroup.kill`. SIGKILLing the launcher leaves no VMM and an empty
  attempt cgroup (measured: within the test's 5 s window; the negative control without
  the kill line left the VMM running). The attempt cgroup therefore holds two processes
  while a jailed VM runs: the VMM (`comm` firecracker) and the watchdog (`sh`).
- **Slot.** The jailer closes inherited descriptors above 2, so the VMM cannot hold its
  host-wide slot lock; the watchdog holds it instead, so the slot is held exactly as long
  as the attempt cgroup has a live process.

Not covered: a jailed agent under the systemd unit in `deploy/systemd/` (the unit sets no
device or capability restrictions today, but it has not been run with the jailer), the
aarch64 jailer, and the cost on the agent path: blob-cache files are mode 0600, so a
jailed agent copies the kernel and rootfs (~110 MB for the x86_64 image) into every
chroot.
