# Go coding and testing approach — Flamethrower

Adapted by Fable (2026-12-23) from `lab-tools/GO-CODING-APPROACH.md`, with two changes Nick
directed: this project **leans on proven libraries** instead of preferring the standard
library and hand-written code, and **`pgregory.net/rapid` property tests are the standard
from the first commit**. Deterministic simulation testing is not used here. This document
is complete on its own: build against it without reading lab-tools. The design it serves is
in [PLAN.md](PLAN.md).

## 1. Layout

One Go module, `github.com/nickstrad/flamethrower`. Go version as pinned in `go.mod`.
Generated binaries stay out of git.

```
cmd/flamed/          control plane          cmd/flame/       CLI
cmd/flame-agent/     node agent             cmd/flame-init/  PID 1 inside the guest
internal/domain/     pure values: IDs, specs, states, transitions, bucket keys
internal/guestio/    tar-on-block-device transport, shared by agent and flame-init
internal/control/    control-plane use cases; owns the Store, Objects and Clock interfaces
internal/agent/      agent use cases; owns the ControlPlane, Objects, Runner, BlobCache interfaces
internal/pgstore/    Postgres adapter (pgx, sqlc output, goose migrations)
internal/objstore/   object-store adapter (aws-sdk-go-v2), presigning, in-memory fake,
                     fault wrapper with barriers
internal/vmm/        Runner implementations: firecracker/ (shipped), vmmtest/ (scripted,
                     test-only, linked into no binary)
internal/httpapi/    HTTP server, wire DTOs, typed client
internal/telemetry/  snapshots → OpenTelemetry → Prometheus /metrics
internal/crashpoint/ named exit points for kill-point tests; a no-op unless
                     FLAME_CRASH_AT is set at start
internal/cli/        command parsing and output
images/              kernel and rootfs recipes        deploy/   compose, systemd units
docs/knowledge/      durable contracts and findings   agent_work/   see AGENTS.md
```

Dependencies point inward:

- **`internal/domain`** holds pure values and validation. It imports the standard library
  and `github.com/google/uuid`, nothing else: no adapter, no I/O, no clock. Construct
  validated values; keep their fields private. Copy slices and maps at ownership
  boundaries.
- **`internal/control` and `internal/agent`** hold the rules: what happens on submit, claim,
  heartbeat, complete, expiry, drain. Each declares the interfaces it needs and accepts
  them by injection. They never import an adapter, a driver or an SDK.
- **Adapters** (`pgstore`, `objstore`, `vmm/*`, `httpapi`) implement those interfaces with a
  library. They translate the library's types and errors into domain values and the
  project's error kinds at the boundary, and validate everything that comes back from
  outside before returning it. No library type crosses out of its adapter.
- **`internal/cli`** parses input, calls the typed client and renders output. It contains
  no control-plane behaviour.
- **`cmd/*`** wires configuration, signals, logging and process exit. Behaviour lives in
  testable packages.

`agent_work/scripts/check-imports.sh` (built in slice 0) enforces these edges in the gate.

## 2. Dependencies: use proven libraries

Do not write what a well-maintained library already does well. Database drivers, the S3
protocol, Firecracker's API, retry with jitter, command-line parsing, UUIDs and property
testing are bought, not built.

The approved set and where each may be imported is the table in PLAN.md section 5. To add
one:

1. **Fit and health.** It solves a real need now. Check its latest release date, open
   issue load and licence; record what you found. A library whose last release is years
   old needs a probe and a named fallback (the Firecracker SDK is the standing example).
2. **Behind our interface.** For a service SDK or a driver (Postgres, S3, Firecracker,
   telemetry): the core declares what it needs and one adapter package imports the
   library. If two packages would import it, the interface is in the wrong place. Small
   utilities (`errgroup`, `backoff`, `uuid`, `x/sys`) are imported directly wherever
   PLAN.md section 5 allows; they get no interface and no fake.
3. **Pinned.** Exact version in `go.mod`; `go.sum` committed; no `latest`.
4. **Recorded.** Add a row to PLAN.md section 5 in the same change, with the reason.
5. **Contract-tested.** The adapter passes the same contract suite as its fake (section 8).
6. **Generated code is reproducible.** The `sqlc` version is pinned in the `Makefile`;
   generated files are committed; the gate regenerates them and fails on any difference.

Prefer one library per need. Do not import a library that replaces the thing this project
exists to build: no workflow engine, no job-queue framework, no cluster-membership or
consensus library, no scheduler.

Write it yourself only when it is small, specific to this project and central to its
correctness: the state machines, the commit protocol, the lease rules, the guest transport.

## 3. Configuration and output

- Resolve configuration at the edge (`cmd/*`) and inject it. Fail at startup on invalid
  configuration, before accepting work.
- Secrets (database URL, bucket keys, join and API tokens) come from the environment or a
  file with mode `0600`, never from flags, and are never printed or logged.
- CLI exit codes: 0 success or help; 2 flag or syntax error; 1 validation or runtime
  failure. The commands that wait for or read a job's result add 3 (`CANCELLED`), 4 (not
  terminal yet) and 5 (`FAILED`), so they exit 0 only for `SUCCEEDED` (PLAN.md 13.4, N6;
  the table is `ExitCodesHelp` in `internal/cli/root.go`). Diagnostics go to stderr with
  the tool name as prefix. Help works without credentials.
- `--json` output is machine-readable with no progress chatter; empty collections are `[]`.
  Document each command's output fields in its help text.
- Every outbound request has a finite deadline and honours context cancellation. Bound
  response sizes. Redact transport errors and upstream bodies before showing them.
- Retry only what is safe to retry, with a small bound, jitter and cancellable waits. A
  conditional write that returns 412 after a retry is ambiguous: re-read before deciding
  (PLAN.md section 2.3).
- **One retry owner per request.** The AWS SDK's own retryer is switched off in
  `internal/objstore`; the adapter's bounded backoff is the only retry loop, and it runs
  inside the caller's deadline. Never stack an outer retry on a library's inner one.
- **Wire types are their own types.** HTTP request and response bodies are DTOs in
  `internal/httpapi`, versioned under `/v1/`, decoded with unknown fields rejected, and
  mapped to domain values at the boundary. Errors use the one shape in PLAN.md section
  2.5. Every mutating route states its replay rule there; implement exactly that rule.
- **Platform files.** Anything that needs Linux (`preflight`, `run-local`, cgroups,
  `flock`, the VMM) lives in `_linux.go` files with a stub for other platforms. Every
  binary is built for linux/amd64 only (PLAN.md D26). `cmd/flame-init` imports only the standard library,
  `golang.org/x/sys` and `internal/guestio`.

## 4. Errors, logging, concurrency

- **Errors.** Wrap with operation context using `%w`. Expose sentinel or typed errors for
  callers to test with `errors.Is` / `errors.As`. Handle an error once: return it with
  context, or log it and stop at the boundary, never both. Never discard an error silently,
  including `Close` on writers and cleanup calls. Keep five kinds distinct: validation,
  conflict (lost a race, fenced, already exists), not found, overload, and infrastructure
  (retriable). The HTTP layer maps them to 400, 409, 404, 429/503 and 502/504.
- **Logging.** `log/slog` to stderr, injected as `*slog.Logger`; no global logger. Attach
  bounded, structured fields: `component`, `op`, `job_id`, `attempt_id`, `node_id`,
  `session_id`. Never log secrets, signed URLs, payloads or unbounded strings.
- **Goroutines.** Every goroutine has an explicit way to stop (`ctx.Done()` or a `done`
  channel) and is joined before shutdown returns. No fire-and-forget.
- **Ownership.** Confine mutable state to one owner. Expose receive-only channels; only the
  writer closes a channel.
- **Errors from goroutines.** Return them to the orchestrating code (`errgroup`, or result
  values on a channel). The orchestrator decides whether to retry, cancel or stop.
- **Bounds.** Cap workers, queue depths and in-flight operations with semaphores, fixed
  pools or bounded buffers. Never one goroutine per input item without a cap.
- **Cancellation and liveness.** `context.Context` is the first parameter. Every blocking
  `select` and every backoff sleep also waits on `ctx.Done()`. Long-running loops (reaper,
  claim loop, log shipper) record a heartbeat so a stalled loop is visible.
- **Child processes.** A VMM is born inside its attempt's own cgroup and is killed through
  that cgroup (`cgroup.kill`, then wait for `cgroup.procs` to be empty). Any other child is
  killed only by the exact PID recorded when it was started, after confirming
  `/proc/<pid>/exe` and `cwd` are what you expect. Never by name or pattern. Capacity is
  reclaimed only after the process has actually exited.

## 5. Stability and overload

`flamed` and `flame-agent` are long-running services. For both:

- **Every integration point is hostile.** Postgres, the object store, the control plane as
  seen from the agent, and Firecracker each get connect, read, write and overall deadlines.
  Nothing waits forever. An optional dependency (telemetry export) must never block or fail
  a core path.
- **Admit before you spend.** Apply admission control before expensive parsing, I/O or
  fan-out. Every queue and pool has a finite, documented capacity. Prefer a non-blocking
  enqueue that returns `ErrFull`, so overload fails fast.
- **Full-queue policy follows the workload.** Reject new work for commands and writes
  (submit, complete): an accepted item must never vanish. Drop the oldest, or coalesce,
  only for freshness data (status, metrics). Never return success before the work is
  durably admitted; for submit that means after `spec.json` is written.
- **Order of defences:** rate limit → backpressure → bounded worker pool → circuit breaker
  → bounded retry with jitter → downstream. Each hop carries a deadline no longer than its
  caller's, less a margin.
- **No stale work, no retry storms.** Track queue depth and queue age. Drop work at pickup
  if its caller's deadline has passed. Give retries a budget; do not answer a slow
  dependency with more workers.
- **Steady state.** Bound every result set (all list endpoints paginate), response body,
  log volume and retention footprint, so memory and disk stay flat over long runs. This
  covers `job_events`, the node's blob cache and attempt directories.
- **Lifecycle.** Readiness reports the truth: not ready while starting, draining, or cut
  off from Postgres or the bucket. On SIGINT or SIGTERM, stop taking work and drain within
  a bounded time; the agent hands back what it cannot finish.
- **Fault harnesses.** Beyond clean fakes, test each boundary against real pathologies: slow
  drip-fed responses, hangs past the deadline, resets, refused connections, pool
  exhaustion, bursts of 5xx, oversized bodies, and for the object store a lost response
  after a successful write.

## 6. State snapshots and telemetry

- **Plain values in the core.** `domain`, `control` and `agent` import no telemetry, HTTP or
  export library. Each key component keeps a small, bounded state helper that returns an
  immutable Go struct (`Snapshot()`) of its vital signs: accepted, rejected, running,
  completed, failed, lost, queue depth, queue age, pool use, cache size.
- **Adapters at the edge** read those snapshots and export them: the OpenTelemetry Go SDK to
  a Collector and Prometheus for live monitoring, structured `slog` lines, and read-only
  status endpoints for `flame top`.
- **Offline analysis.** Harnesses and soak runs may write finished `.csv` segments (temp
  file, then rename) and query them with the DuckDB CLI. The Go binaries never link DuckDB.
- **Cardinality.** Metric labels are bounded sets (state, reason, arch). Job IDs, node IDs
  and error strings go in logs and `job_events`, never in labels. Flush exporters before
  exit.

## 7. Postgres

Only `internal/pgstore` imports pgx. Only `flamed` connects.

- **Pool.** One `pgxpool` opened at startup with explicit max connections, acquire timeout
  and statement timeout. Never open a connection per request.
- **Queries.** Written in SQL files, compiled by `sqlc`, parameterized always. No string-built
  SQL; any dynamic identifier comes from an allowlist.
- **Time.** No `now()` in SQL. The caller passes the current time from the injected clock,
  so expiry has one source and tests control it.
- **Transactions.** Short, with no network call or object-store call inside. The order is
  always intent transaction, then the conditional bucket write, then the confirming
  transaction (PLAN.md section 2.3). Every intent a transaction leaves behind
  (`ADMITTING`, `FINALIZING`, a live attempt) has a sweep that finishes or removes it.
  Lock rows in one fixed order (node, then job, then attempt) to avoid deadlocks. Retry
  serialization and deadlock errors with a small bound.
- **State guards in SQL.** Every transition is an `UPDATE … WHERE state = <expected>` (and
  session ID, attempt ID or lease expiry where relevant), and the code checks rows
  affected. A transition that matched no row is a conflict, not a success. Renewal and
  expiry of a lease are guarded on opposite sides of the same comparison, so exactly one
  can match.
- **Schema.** Constraints carry the invariants the database can hold: `CHECK` on state
  values, foreign keys, a partial unique index allowing one live attempt per job, the job
  ID as primary key, unique attempt IDs and claim IDs. Design indexes from the actual
  queries and check plans with `EXPLAIN`.
- **Migrations.** goose, embedded, forward-only, each one safe to run while the previous
  binary is still serving. `flamed migrate` applies them; `flamed` refuses to start on a
  schema it does not know.
- **Disposable by design.** Nothing may exist only in Postgres unless PLAN.md section 3.2
  lists it as acceptable to lose.

## 8. Tests

Property-driven development: state the invariant, write the property, then write the code
that makes it pass. Tests sit beside the code they test. Every `*_test.go` file begins with
a story header above `package`:

```go
// Story: <one-sentence title>
//
// What these tests prove: ...
// How they probe: ...
// What they do not prove: ...
```

### 8.1 Property tests with rapid

`pgregory.net/rapid` is imported in `*_test.go` files only.

- **Start from the invariant list** in PLAN.md section 7. A property test names the
  invariant it pins (`// Pins: I4`). A new invariant is added to that list in the same
  change.
- **Pure properties** for codecs, keys, state transitions and the guest transport: round
  trips, idempotence, ordering, conservation, "never panics, never reads past its limit" on
  arbitrary bytes.
- **Stateful model properties** for anything with a lifecycle. Write a small in-memory model
  that is obviously correct. Use `rapid.T.Repeat` with a map of actions (submit, claim,
  heartbeat, complete, advance clock, join, vanish, drain, restart, and the duplicate,
  replayed and reordered form of each call). After each action, compare the real
  component's observable state to the model's and check every safety invariant. The real
  component is the real code on real Postgres; the injected clock is the only stand-in.
  Draw disruptions inside the model too: a fault on any store operation the call reaches
  (fail, or lose the reply after the store acted) and a crash at any named crash point.
  The call is then retried and the reaper ticks; the state must equal the model that
  applied the call once, undisturbed (`model_disrupt_int_test.go`). A draw that cannot
  fire anything is decoration: show a mutation each new draw class catches
  (`agent_work/scripts/model-mutations.sh`).
- **Coverage is a verdict.** A model property declares the events its cases must reach:
  every state the code declares, and the named events (lease expiry, late success wins
  and loses, dispatch limit, fenced takeover, each fault kind, each crash point). It
  fails when they are not reached, and the gate prints its `MODEL COVERAGE` line. A run
  that never reached a region is not a pass for that region.
- **The model follows the plan, and the code cannot outrun it.** `TestModelDriftGuard`
  reads the code's states, crash points, store operations and `Store` methods from
  source and fails when the model has not accounted for one. A change to the model
  follows the PLAN.md section 2.2-2.4 rows, never the implementation: the work log names
  them under `## Model changes` (check-agent-work enforces it).
- **Concurrent families** for anything two callers can race on. A one-at-a-time history
  cannot show an overwritten winner or an overcommit between two steps. Generate a small
  family (two to four) of calls with distinct IDs; issue them at the same time from real
  clients against the real server; hold them at named I/O boundaries with the barriers in
  the fault-injecting wrappers; record every reply and every durable observation (read
  result bytes more than once); pass only if some sequential order of the calls, run on
  the model, explains all of it. Rerun the critical families against SeaweedFS.
- **Count effects, not rows.** An idempotence property counts specs, results, attempt rows
  and command executions. Check safety after every step, and compare a stable projection
  only after repair has finished.
- **Generators build valid inputs on purpose** and invalid ones on purpose, as separate
  generators. Do not filter heavily; construct. Cover boundaries deliberately: zero, one,
  maximum, empty, exactly-at-limit, one-past-limit.
- **Properties must be able to fail.** For each new property, break the code once on
  purpose (delete the guard, flip the comparison) and confirm the property catches it.
  Record the mutation and the result in the work log. A property that restates the
  implementation is deleted.
- **Failures are kept.** Rapid writes a failing case under `testdata/rapid/`; commit it with
  the fix, and add a plain example test that pins the same case by name.
- **Budgets are separate.** `make test`: no services, rapid's default checks, seconds.
  `make test-prop`: `-rapid.checks=2000` for pure and model properties, at the end of a
  slice. `make test-int`: Postgres and SeaweedFS, each run in its own schema and its own
  bucket prefix, so two worktrees cannot see each other. `make test-vm`: boots VMs, small
  check counts stated in the story, and every launch takes a host-wide slot lock
  (PLAN.md section 2.4).
- **Not simulation.** No simulated network, no virtual scheduler, no engine that owns all
  nondeterminism. A barrier that holds a real goroutine at a real I/O call is allowed; a
  component that decides the order of everything is not. If a test seems to need one, the
  design has a seam missing: add an interface and test the pieces.

### 8.2 The other layers

- **Specification tests.** Derive example cases from contracts: equivalence classes,
  boundaries and each state-machine edge, including the illegal ones.
- **Contracts and assertions.** Guard internal assumptions with explicit pre-conditions,
  post-conditions and invariant checks (attempt numbers increase, leased resources are
  non-negative and within capacity, terminal states do not change). Cheap checks stay on in
  production and fail loudly at the point of violation. Untrusted input gets structured
  validation errors instead.
- **Contract suites.** One exported test suite per interface, run against every
  implementation: the in-memory object store and SeaweedFS; the scripted runner and the
  Firecracker runner; the model store and Postgres. A fake that has not passed its suite
  may not be used in another test.
- **Kill-point tests.** Start the real binary with `FLAME_CRASH_AT=<point>`; it exits at
  that point (`internal/crashpoint`). Put a point immediately after every durable write
  and before its paired write or call. After the crash, restart and require convergence
  with no new user request. Adding a durable write adds its crash point and its test.
- **Fuzz targets** (`testing.F`) for every decoder that reads bytes from outside: the
  drive commit record, the tar transport, the JSON documents, HTTP request bodies. A
  decoder's property is: terminates within its bound with a validated value or a typed
  error (PLAN.md I9). Generate valid inputs and each malformed class separately.
- **Integration tests** need Postgres, SeaweedFS or KVM. They read `FLAME_TEST_PG_URL`,
  `FLAME_TEST_S3_ENDPOINT` and `FLAME_TEST_KVM=1`, and skip with a clear message when unset.
  `make deps-up` starts the services; the gate sets the variables, so nothing is skipped
  there silently: the gate prints the count of skipped tests and fails if a required
  group skipped.
- **Harnesses.** Each slice has a `make demo-sN` target that runs the real binaries and ends
  with a verdict computed by the oracle PLAN.md names for that slice (not every slice has
  a database or a bucket). `VERDICT: PASS`, `VERDICT: FAIL`, or `VERDICT: PENDING (<leg>)`
  for a leg that needs hardware that did not run; a pending leg is never reported as a
  pass. A harness is evidence for people; it does not replace properties.
- **Mutation checks** on decision-heavy packages (`domain`, `control`) at the end of each
  slice, scoped to what the slice changed. Surviving mutants become properties or are
  recorded as accepted with a reason.

Offline tests need no credentials and no network beyond localhost.

## 9. The gate

Before handing off any change, from the worktree:

```sh
agent_work/scripts/gate.sh <base-ref>
```

It runs, and must exit 0: `gofmt` check, `go vet ./...`, `go build ./...`,
`go test ./...` (the fast budget), `go test -race ./...` for changed packages and their
dependents, `make test-int`, the import-boundary check (including `cmd/flame-init`'s
allowed imports), the `sqlc` regenerate-and-diff check, `CGO_ENABLED=0` builds for
linux/amd64, `git diff --check`, and
`agent_work/scripts/check-agent-work.sh <base-ref>`. It also prints each model
property's `MODEL COVERAGE` line and fails unless every profile ran and reached all of
its required events, and reruns the pinned regression seeds (`make test-seeds`).
Binaries go to a temporary directory. When a test fails, the gate prints what that test
said, and a gate that failed keeps its full logs under `/tmp/flamethrower-gate-failed/`
(in `GATE_LOG_DIR` when that is set, as CI sets it), so a failure is read from the run
that produced it. No gate failure is a known flake: a failure is diagnosed, not rerun
until it passes.
vm-1 has four shared vCPUs: the gate takes a host-wide lock for its resource-heavy parts,
so two gates in different worktrees queue instead of colliding.
The same gate runs in GitHub Actions (`.github/workflows/gate.yml`) on pushes to `main`
and on pull requests, as root on a hosted x86_64 runner, against the pull request's base
or the commit before the push. It is the same script with the same verdicts; the
differences from vm-1 are in `agent_work/kb/ci-runner-vs-vm1.md`.

At the end of a slice, also: `make test-prop`, `make test-vm`, the slice's `make demo-sN`,
and every earlier slice's demo (they must keep passing). A leg that could not run is
reported as pending, with the reason, in the work log and STATE.md.

## 10. Handoff

- Update `README.md` (what works now, how to run each demo) and `STATE.md` (status, commits,
  what is next, blockers, how to resume) in the same change.
- Put durable contracts and findings in `docs/knowledge/`.
- Update `agent_work/` as AGENTS.md section 0 requires: the work log entry, pain points,
  scripts.
- One logical change per commit; subject `<area>: <imperative summary>`.
- Commit for independent review. Land only on a passing review.

## 11. Checklist for a slice

1. Read STATE.md, PLAN.md (the slice and the invariants it names), this file, and
   `agent_work/` (kb, scripts index, pain points).
2. Write the properties and contract suites for the slice's invariants. Watch them fail.
3. Build inward to outward: domain, use case, adapter, wiring.
4. Build the harness; run it; keep its output as evidence.
5. Run the gate, the property budget and all earlier demos.
6. Update README, STATE, `docs/knowledge/` and `agent_work/`. Commit for review.
