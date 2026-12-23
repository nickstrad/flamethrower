# Guest contract (init_contract 1): what `flame-init` gives a job

Verified by the runner contract suite on both launchers and `scripts/demo-s1.sh`
(2026-12-23, Opus 5.5).

- Boot args carry `init=/sbin/flame-init flame.attempt=<32-hex> flame.scratch_mib=<n>`.
- `/dev/vdb` (input drive, PLAN.md 4.1 format) holds `.flame/job.json` (the command, env,
  timeout) and `in/<name>` for each input. flame-init extracts it into a tmpfs of
  `scratch_mib` at `/work`, removes `.flame`, and creates `/work/in`, `/work/out`,
  `/work/tmp`. The command runs with cwd `/work`, in its own session, stdout and stderr on
  the serial console (the job log).
- Exit code: the command's; 127 if it could not start; 128+N if killed by signal N.
- When the command exits, every other guest process is SIGKILLed (children left running
  do not delay completion), `/work/out` is packed into `/dev/vdc` with a commit record,
  synced, and the guest reboots (Firecracker exits 0).
- Tar headers carry mtime 0, uid/gid 0, so the output payload SHA-256 is a function of the
  file tree only (`flame debug pack-sha DIR` computes it host-side).
- Guest OOM panics the kernel (`vm.panic_on_oom=1`) and classifies as `guest_crashed`.
- The serial console moves ~21 KB/s; a chatty guest is throttled by it.
