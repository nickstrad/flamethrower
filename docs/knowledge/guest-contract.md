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
- `/work/out` must hold regular files and directories only. A symlink, device, FIFO,
  socket or a tree past the tar limits is not packed: flame-init commits a record with the
  `invalid` flag and no payload (`guestio.FlagInvalid`), prints `flame-init: /work/out not
  published: ...` naming the file on the console, and the host classifies the attempt
  `FAILED` `output_invalid` (PLAN.md D32, section 4.1 row 5; chunk n5-agent, 2026-12-25;
  verified by `TestLinkInWorkOutIsOutputInvalid`, the runner contract's `output_link`
  case and `demo-s1`'s `output_link` row on a real VM). Before that change the guest
  committed nothing and the attempt read `guest_crashed`.
- Mixed versions are safe. An agent that predates the flag reads an `invalid` record as an
  unknown flag (`ErrBadRecord`), which it also classifies `output_invalid` (its
  `TestDecodeRecordExamples/unknown_flag` pinned flag bit 2 as rejected). A new agent with
  an image built before the change gets no commit for such an output and reads
  `guest_crashed`, as before: charged the same, only the label is older. Pushing a rebuilt
  image to an existing cluster (`flame image push`) changes nothing for jobs already
  submitted (their spec pins the old manifest's digests); jobs submitted against the new
  tag get the new `flame-init`. No agent or flamed restart is needed, in either order.
- Tar headers carry mtime 0, uid/gid 0, so the output payload SHA-256 is a function of the
  file tree only (`flame debug pack-sha DIR` computes it host-side).
- Guest OOM panics the kernel (`vm.panic_on_oom=1`) and classifies as `guest_crashed`.
- The serial console moves ~21 KB/s; a chatty guest is throttled by it.
