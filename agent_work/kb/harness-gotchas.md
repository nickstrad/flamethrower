# Writing slice harnesses (scripts/demo-sN.sh): gotchas

Added by Opus 5.5, build, 2026-12-23. Evidence: the runs named below.

- Use `scripts/lib-demo.sh`: a schema and bucket prefix per run, PIDs recorded and killed
  only by recorded PID after a cwd check, every start/kill logged to `$W/logs/procs.log`,
  `DEMO_KEEP=1` keeps the work dir.
- An agent crash or takeover charges every attempt that agent holds (D10). demo-s3's first
  version crashed agents back to back while a 15 s job was on the node; that job was
  charged three times and failed. Run each crash with only its own job on the node.
- `docker compose up --wait seaweedfs` returns before S3 answers (no healthcheck): poll
  the endpoint. Seven submits sent right then were lost until the CLI learned to resend.
- `flame job submit` now resends on infrastructure errors, so "the client died with
  flamed" must be simulated by killing the client (demo-s3 does).
- A submit can print `job_id` and still be refused (e.g. an arch the image lacks): check
  its exit status, or the harness waits on a job that does not exist (demo-s4's first run
  waited ~5 minutes).
- The guest's wall clock tracks the host's; busybox `date` has no `%N`, use
  `adjtimex` (tv_sec/tv_usec) for sub-second guest timestamps (demo-s6).
- The first grant on a node stages ~110 MB (kernel + rootfs) into the cache, so an attempt
  sits in LEASED long enough to catch it there (demo-s4's kill "during launch").
- A late Complete from an old epoch is hard to time (the agent needs flamed for signed
  upload URLs, and is fenced on return), so demo-s7 replays one with curl.

## demo-s8 (2026-12-23)

- `flame-agent` on SIGTERM drains: it waits for in-flight attempts, including one stuck in
  staging (up to the 120 s stage budget). A harness `stop_proc` can therefore sit for
  ~90 s. If you must interrupt a demo script, SIGTERM to the script runs its EXIT trap but
  that trap waits on the drain; kill the recorded agent PID afterwards if needed.
- The blob cache must hold kernel + rootfs + init (~61 MiB for x86_64): `--cache-mib 64`
  fails every stage with `cache full` and the attempt ends `stage_timeout` after 120 s.
- Submit validation: `scratch_mib >= inputs + output_mib` and `scratch_mib + 64 <= mem_mib`.
  A small-memory job needs `--output-mib` lowered too (default 64).
- A fork bomb in the 256 MiB guest ends `guest_crashed` (kernel OOM panic), not a timeout.

## Repair round (2026-12-23)

- Each demo run now deletes its bucket prefix and its Postgres schema on exit
  (`demo_cleanup` in `scripts/lib-demo.sh`); `DEMO_KEEP=1` keeps both. A demo killed with
  SIGKILL skips the EXIT trap and leaves them: `scripts/clean-demo-store.sh --status`
  shows the volume count, and a full clean (no demo running) frees the bucket's volumes.
  SeaweedFS counts volumes per collection (= bucket); deleting files alone leaves the
  volumes allocated until a vacuum compacts them, while `s3.bucket.delete` drops them at
  once (100/100 → 35/100 on vm-1).
- An HTTP 500 "no writable volumes" from `flame image push` is the store being full,
  not a product failure (Fable's review lost a demo-s7 run to it).
- `make test-s3-restart` restarts the shared SeaweedFS container; the gate runs it after
  test-int and then `docker compose up --wait` (now meaningful: the service has a
  health check).
- A drained node (`flame node drain`) now exits by itself within the drain deadline (60 s
  after the call); demo-s4 waits for that instead of signalling it.
- When a harness terminates the serve lock's backend (`pg_terminate_backend`), find it in
  the `flamed serving` log line (`serve_lock_backend`), not by guessing from `pg_locks`:
  other runs share the database.

## Checks that cannot fail (strengthen step 5, Sonnet 5.6, 2026-12-23)

- A check of an absence passes on an empty set. demo-s4's "the no-VM node was granted
  nothing" held for no reason: that node joined after the last grant. A missing cgroup root
  made "no process left" pass. Put a positive control beside every such check: plant the
  thing (`cg_canary`, `vmm_canary` in `scripts/lib-demo.sh`) or require that there was work.
- A negative leg must fail for the right reason: `expect_fail` takes a pattern the output
  has to match, not only a non-zero exit.
- `preflight --json` statuses are upper case (`PASS`, `FAIL`, `PENDING`, `INFO`), and the
  object-store rows are named `object store: <behaviour>`.
- A submit that must be converged by the reaper needs its client killed with flamed: the
  CLI resends on infrastructure errors and would admit the job itself.
- A late Complete from an old epoch is refused `409 unknown_attempt`, not a fence.
- The audit reads Postgres directly, so a negative leg can tamper one column of one row,
  require the audit to fail, and restore it (`tamper_audit`). Stop flamed first if the
  tampered state is one the reaper sweeps (`ADMITTING`, `FINALIZING`).
- `demo-sN.sh` can be run from a fresh worktree after `make build images` (about a minute).
- In a Go test, `t.Context()` is already cancelled when `t.Cleanup` functions run: a
  cleanup that kills a cgroup with it returns at once and leaves the cgroup behind
  (found writing `internal/vmm/cgroup/guard_linux_test.go`; use a fresh
  `context.WithTimeout(context.Background(), …)`).
- awk's `print` of epoch seconds gives `1.76e+09`; use `printf "%.6f"` (`probe-s8.sh`).
- The `claims` table gets a row for every claim, including ones that grant nothing:
  counting a session's rows shows a "nothing granted" window was not vacuous.
- On tmpfs, `fallocate`/`truncate` set free space to the byte, and the agent advertises
  `(statvfs free − reserve) >> 20` MiB, floored at 0 (`probe-s8.sh`).
- `demo-s4` no longer excuses the left-down a1: each attempt's guard removes its
  directory and cgroup when the agent dies (PLAN.md 2.4), and the check runs while a1 is
  still down.
- An empty `cgroup.procs` does not mean the cgroup can be removed. After `cgroup.kill`, a
  dying process disappears from `cgroup.procs` while its exit is still in progress; until
  it is done `cgroup.events` says `populated 1`, `cgroup.threads` may still list a thread,
  and `rmdir` fails with `Device or resource busy`. A real Firecracker VMM takes long
  enough to exit that a shell which removes the cgroup straight after reading an empty
  `cgroup.procs` usually loses (the attempt guard did, 10 of 15 runs of Sol's
  `s4-left-down`; probe output in
  `/root/runs/flamethrower-2026-12-22/followupsreview-evidence/guard-probe2.log`); a
  stand-in such as `sleep` exits at once and hides it. Wait for `populated 0` in
  `cgroup.events`, or retry the `rmdir`. Added by Fable 5.2, follow-up batch review,
  2026-12-23; `agent_work/scripts/sol-left-down.sh` reproduces it.
  Fixed in the F1 repair (Opus 5.5, 2026-12-23): the guard retries `rmdir` until the
  cgroup is gone; Go's `WaitEmpty` waits for `populated 0` and `Group.Remove`/`Sweep`
  retry `EBUSY`. To reproduce it in a test without a VM, the stand-in must be slow to die
  *and* already dying when the cleanup starts: a Go process holding 256–512 MiB over
  several threads, started with `Pdeathsig` (see `hog` in
  `internal/vmm/cgroup/guard_linux_test.go` and `internal/clustertest/leftdown_int_test.go`).
  Without `Pdeathsig` the guard's own `cgroup.kill` comes first, the first `cgroup.procs`
  read still lists it, the loop sleeps 50 ms and the race is missed.
  The gate case is a strong catcher, not a certain one: with the old cleanup restored,
  `TestLeftDownNodeKeepsNoAttemptState` failed 4 of 5 single runs in Fable's confirm
  review (5 of 5 in the repair's own witness). When using it as a witness, run it several
  times; `TestGuardRemovesCgroupOfASlowDyingVMM` (5 trials a run) failed 3 of 3. Added by
  Fable 5.2, follow-up batch confirm review, 2026-12-23.
