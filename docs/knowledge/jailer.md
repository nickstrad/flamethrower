# The jailer: what a jailed VMM gets, and what still holds

Verified: 2026-12-23 on vm-1 (x86_64, Linux 6.8.0-139, cgroup v2, Firecracker and jailer
v1.19.0 from `/opt/lab-firecracker`, guest kernel 6.1.155), by Opus 5.5 (helper, slice 8
jailer). Commands: `FLAME_TEST_KVM=1 go test -count=1 -p 1 ./internal/vmm/...` (jailed
contract suites for both launchers, `TestJailedVMMConfinedAndDiesWithLauncher`,
`TestJailedRunRemovesChroot`); `FLAME_JAILER=/opt/lab-firecracker/bin/jailer
scripts/demo-s1.sh` → `VERDICT: PASS`; `bin/flame preflight --no-services --jailed` →
`VERDICT: PASS`.

**On by default for the agent (D36, chunk n2-code, 2026-12-25).**
`firecracker.Config.Jail{Binary, UID, GID}`; `Binary == ""` is off. `flame-agent` sets it
unless told `--jailer=off` (`FLAME_JAILER=off`): by default to the `jailer` beside its
`--firecracker` binary, or to `--jailer PATH` / `FLAME_JAILER`. With the jailer on the
agent refuses to start (exit 1, the error naming the fix and `--jailer=off`) when it is not
root, the jailer is missing or not an executable file, or the jailer's SHA-256 is not
`--jailer-sha256` / `FLAME_JAILER_SHA256` (default: `JAILER_BIN_SHA256_X86_64` from
`images/pins.env`, embedded in the binary by package `images`). `--allow-no-vm` runs no
VMM and checks no jailer. `--jail-uid` / `--jail-gid` (`FLAME_JAIL_UID` / `FLAME_JAIL_GID`,
0 = 64000) are unchanged. `flame run-local` keeps the jailer opt-in (`--jailer PATH`), and
`flame preflight --jailed` (default on when `FLAME_JAILER` is set) adds the four
qualification rows for the SDK launcher under the jailer. Both launchers (SDK,
config-file) support it and pass the runner contract with it. Every test, demo and
script that runs an agent unjailed says `--jailer=off` (internal/clustertest's left-down
and startup tests, `DEMO_JAILER=` in demo-s8); every demo agent runs jailed.

**The blob cache is linkable (D36).** A jailed agent calls
`BlobCache.ShareWithGroup(jail gid)`: every cache entry, present and fetched later, is
mode 0440, owner the agent (root), group the jail gid; the mode is set before an entry
gets its name. The cache directory and the state directory stay 0700, so no other host
user can reach an entry by path, and a jailed VMM reaches only the two links in its own
chroot (inputs are packed into the input drive, never linked). An agent started without
the jailer makes every entry 0600 in its own group again. The runner links a kernel or
rootfs when the jail ids can read it by the file's own bits (owner, else group, else
other: `readableBy` in `jail_linux.go`) and it is on the same filesystem; otherwise it
still copies. Measured (`TestJailStagingLinksCacheEntries`, 40 MiB kernel + 64 MiB rootfs,
vm-1, 2026-12-25): a private 0600 entry is copied, 104.0 MiB written in about 150 ms; a
shared 0440 entry is linked, 0 bytes written in about 3 ms. Through real agents
(`agent_work/scripts/jail-stage-measure.sh`), see the chunk's work log for the bytes the
agent wrote per jailed attempt before and after.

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

Not covered: the user systemd unit of D39 (chunk n2-install); a jailer other than the
pinned v1.19.0 release (`FLAME_JAILER_SHA256` admits one; nothing tests it). Covered since
chunk n2-code: the shipped system unit `deploy/systemd/flame-agent.service` runs a jailed
agent (demo-s5 installs it with only its host paths changed and checks the VMM runs as uid
64000 under the unit's cgroup; the unit needs no device or capability changes for it), and
a jailed attempt no longer copies the kernel and rootfs.
