# Real-process tests: internal/clustertest

Added 2026-12-23 by the follow-up batch (Opus 5.5 and its helper). Evidence: the package
doc comment in `internal/clustertest/clustertest.go`, and the three tests in that package.

## What it is for

Tests that need the real binaries as processes: a crash point that exits `flamed`
(`FLAME_CRASH_AT`, exit 86), a CLI resend after a lost reply, an agent SIGKILLed and left
down. It runs on the compose Postgres/SeaweedFS of `make test-int` (fresh schema and
bucket prefix per `New`), skips unless `FLAME_TEST_INT=1`, and is part of the gate through
`make test-int`. Nothing here boots a VM.

## How to use it

- One `clustertest.New` per scenario; `StartFlamed(name, crashPoint)`, then
  `WaitExit`, then `StartFlamed(name2, "")` restarts it unarmed. `Start` runs any binary
  (the left-down test starts the real `flame-agent`); `c.Bin.Path(t, "flame-agent")`
  needs the command in the package's `BuildDir` list (`binaries()` in
  `cancel_crash_int_test.go`).
- Processes are signalled only through their own handle after a `/proc/<pid>/cwd` check
  (the cluster's work directory), never by pattern.
- `Node` is a fake agent on `httpapi.Client`/`Transfer`. It does not heartbeat on its
  own: with a short `FLAME_SESSION_TTL` register it just before it claims (the left-down
  test first failed with `fenced: expired` for exactly that).
- `DropProxy` loses one reply after flamed answered; its `Gate` makes a CLI process and an
  in-process call really race (without it the CLI always arrived second: pain point
  `2026-12-23-cli-process-never-races-an-inprocess-call.md`).
- A VM-free agent: give the real `flame-agent` `--launcher config-file --firecracker
  <script that execs sleep>`. The config-file launcher runs it in a real attempt cgroup
  with the real parent-death signal (it survives `exec`), so agent death, the attempt
  guard and cgroups are all real. The agent still checks `/dev/kvm` at start.

## Facts it relies on

- flamed's start republishes every FINALIZING row before it listens, so after a crash a
  resent call never sees FINALIZING.
- An attempt goes LOST at once when its node re-registers superseding the old session
  (deterministic, no lease wait); a superseded session can still upload a late outcome.
- Cancel and Complete replies carry the result as compact JSON, never byte-equal to
  `result.json`: compare decoded values (pain point
  `2026-12-23-wire-result-is-not-result-json-bytes.md`).
- Run ad-hoc integration tests under the gate lock (`flock
  /run/lock/flamethrower-gate.lock go test …`) and never run `docker compose up` from a
  worktree (pain point `2026-12-23-shared-seaweedfs-recreated-mid-test.md`).

## Since N6 (2026-12-25, Opus 5.5)

- `Node.UploadOutcome(a, o, payload, logs...)` writes any outcome (with an optional
  output.tar and numbered log segments) in the agent's order; `FailureOutcome` builds a
  failed one; `Node.Deregister` ends a session (DRAINING → LEFT); `NewNodeNamed` registers
  a node under an exact name (for name lookups). `cli_exit_int_test.go` shows the pattern
  for a (job state, CLI command) → exit-code table without a VM.
- `flame job cancel` now resends on infrastructure errors for about two minutes, as
  submit does. A test that runs the CLI while flamed is down no longer gets a quick
  failure: run it in a goroutine, restart flamed, and collect it (`backgroundCLI` /
  `resentCLI` in `cancel_crash_int_test.go`); a resend shows `; resending` on stderr.
- `flame job wait` retries infrastructure errors too, for as long as its `--timeout`
  (none by default) allows: never call it on a flamed that will not come back without a
  `--timeout`.
- A `go test` queued on the gate lock compiles the tree when it gets the lock: do not edit
  Go files while one waits (pain point
  `2026-12-25-queued-test-compiles-the-tree-it-finds.md`).

