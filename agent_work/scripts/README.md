# agent_work/scripts

Reusable scripts, probes and harness drivers for agents working on this repository. Check
here before writing a new one. Rules (from `agent_work/README.md`): every file has an index
line below saying what it does, how to run it, what it showed the last time it ran, and
who added it and when. Update the "last run" note when you use one. Broken scripts are
fixed or deleted. Go tools, when there are any, live in their own module in this folder so
the product module's dependency rules are unaffected.

`flame preflight` (slice 0, `make preflight`, `scripts/demo-s0.sh`) replaces `kvm-smoke.sh`
for the v1.19.0 pair; `kvm-smoke.sh` still tests only the old v1.17.0 install. Product demo
drivers live in `scripts/demo-sN.sh`, not here.

## Index

- `kvm-smoke.sh [KERNEL] [ROOTFS] [SECONDS]` — checks `/dev/kvm` from the current execution
  context and boots one throwaway Firecracker microVM with `--no-api --config-file`, on a
  copy of the rootfs; passes when the guest kernel starts and a marker (default `login:`,
  override with `KVM_SMOKE_MARKER`) appears on the serial console. x86_64 hosts only;
  fails on any other. Run from anywhere. Last run: vm-1, 2026-12-23, `VERDICT: PASS`
  (Firecracker v1.17.0, guest Linux 4.14.174 from the shared hello image). Added by Fable 5.2, plan, 2026-12-23.
- `check-agent-work.sh <base-ref>|--all` — fails unless the change adds a work-log file
  with all four sections filled, every path it names exists, every script here has an
  index line, and every pain point has a `Reporter:` line; a change to the model files
  (`MODEL_FILES`: the two model properties, the control coverage list, the drift guard and
  the agent property's coverage list) needs a `## Model changes` section citing PLAN.md
  section 2.2-2.4; a change to product code or deployment (`cmd/`, `internal/` outside
  tests and `*test` helper packages, `compose.yaml`, `deploy/`, `docs/diagram/`) needs a
  filled `## Diagrams` section (AGENTS.md sections 0 and 5; work logs already in the tree
  are never held to it). Run from anywhere in the repo.
  Last run: 2026-12-25, chunk c4 (Opus 5.5): OK on the branch; its `## Diagrams` cases
  pass in `gate-selftest.sh`. 2026-12-23, `--all` on the first commit: OK; also failed as intended on a work
  log with an empty section, a bare `none`, a dangling path and an unindexed script.
  Added by Fable 5.2, plan, 2026-12-23.
- `gate.sh <base-ref>` — the standard gate (CODING-APPROACH.md section 9): gofmt, vet,
  `go test ./...`, property budget, import check, static linux/amd64 builds, check-agent-work. Takes the
  host-wide flock `/run/lock/flamethrower-gate.lock` so gates serialize. Since the repair
  round it also fails on integration tests that skip outside `gate-skip-allowlist.txt`
  and runs `make test-seeds` and `make test-s3-restart`. It requires full coverage lines
  (`MODEL COVERAGE <test>: N/N`) from `TestModelControlPlane`,
  `TestModelControlPlane_Disruptions` and, since the strengthening repair round,
  `TestAgentAgainstControlPlane`. Since chunk c4 (2026-12-25) it also runs
  `check-diagrams.py`.
  Since the CI chunk (2026-12-25) the fast budget runs `go test -v` into a log and prints
  each test that skipped (`gate: fast-budget skip:`), and `GATE_LOG_DIR=DIR` keeps the
  gate's logs in DIR. It also runs in GitHub Actions on pushes to `main` and on pull
  requests (`.github/workflows/gate.yml`, as root on the hosted runner; differences:
  `agent_work/kb/ci-runner-vs-vm1.md`).
  Since chunk n5-flake (Fable 5.2, 2026-12-25) a failing test of the fast budget, the
  integration budget, a pinned seed or the restart contract has its output printed
  (`gate_show_failures`); a gate that failed without `GATE_LOG_DIR` keeps its full test
  logs under `/tmp/flamethrower-gate-failed/<UTC>-<sha>/` (`GATE_KEEP_DIR` overrides) and
  prints the path; and `make test-seeds` replays two seeds. Last run: vm-1,
  2026-12-25, chunk n5-flake, twice in a row; verdicts and logs in
  `/root/runs/flamethrower-completeness-build-2026-12-25/n5-flake-report.md` (before
  that: 2026-12-25, chunk n5-agent at 1b6901c, `GATE: PASS` on the first run, 31/31,
  15/15, 15/15).
  Added by Opus 5.5, build, 2026-12-23.
- `gate-test-list.sh LOG...` — the tests a `go test -v` log ran, one sorted
  `STATUS name` line each (PASS, FAIL, SKIP; subtests included). Diff two to compare what
  two gate runs exercised: before and after a change, or vm-1 against the CI runner (the
  workflow uploads the gate's logs as the artifact `gate-logs`; `gh run download <id>`).
  Last run: 2026-12-25, CI chunk: vm-1's `test-int` at 14582dd (309 lines) against the
  runner's; see the chunk report. Added by Opus 5.5, CI chunk, 2026-12-25.
- `run-demos.sh OUTDIR [TARGET...]` — runs the slice demos (`make demo-s0` … `demo-s8`)
  one after another from an emptied demo bucket, one log per
  target in OUTDIR and `summary.txt` with each target's exit code and last `VERDICT:`
  line; exit 0 only if every verdict is PASS or PENDING. Run it detached with an exit file;
  it boots VMs, so not beside a gate or another demo. Last run: vm-1, 2026-12-23, Fable's
  review of `opus/arm-removal` at d000ed7, with `probe-s8` named as an extra target: ten
  of ten `VERDICT: PASS`, about 20 minutes. Since then: vm-1, 2026-12-25, chunk n5-agent at 1b6901c:
  nine of ten PASS, demo-s5 FAIL at `docker compose up` while another session had just
  recreated the shared SeaweedFS container; demo-s5 rerun alone under the gate lock: PASS. Added by Opus 5.5, strengthening repair round, 2026-12-23.
- `mutate.sh FILE OLD NEW [go test args...]` — runs `go test` against one textual
  mutation of one file through `go test -overlay` (the tree is not touched, so it is safe
  beside other runs); prints `MUTANT CAUGHT` (tests failed, exit 0) or `MUTANT SURVIVED`
  (exit 1). OLD must occur exactly once. Last run: vm-1, 2026-12-25, chunk n4 (Opus 5.5):
  20 mutants of `internal/imagebuild` and `control/images.go`, results in the n4 work log.
  Added by Opus 5.5, chunk n4, 2026-12-25.
- `check-imports.sh` — package boundary check: `internal/domain`, `control`, `agent`,
  `guestio` import no adapter, driver or SDK; `cmd/flame-init` imports only stdlib,
  `guestio` and `x/sys`; rapid only in tests and `*test` helper packages; OpenTelemetry
  and Prometheus only in `internal/telemetry` and `cmd/`. Fails if `go list` fails. Also
  fails on a direct `time.Now`/`Since`/`Until`/`Sleep`/`After`/`AfterFunc`/`Tick`/
  `NewTimer`/`NewTicker` call in `internal/agent` non-test code outside `clock.go` (the
  agent reads time only through its injected `Clock`), and on any `context.WithTimeout`,
  `WithDeadline` or their `Cause` forms in `internal/agent` non-test code other than a
  `WithTimeout` whose duration is `cfg.CallTimeout` or `cfg.ClaimTimeout` (protocol
  budgets go through `budgetContext`). Last run: 2026-12-23, OK; with the stage budget put
  back on `context.WithTimeout(ctx, g.StageBudget)` it failed (exit 1) naming
  `node.go:550`. Added by Opus 5.5, build, 2026-12-23; clock rule by Opus 5.5,
  strengthening step 3; budget rule by Opus 5.5, strengthening repair round.
- `gate-checks.sh` — the gate's verdicts on test logs as shell functions (skip allowlist,
  tests ran, pinned seeds, SeaweedFS restart, model coverage) and `gate_show_failures LOG
  [MAX]`, which prints each failing test's output from a `go test -v` log (also a panic's
  trace and a build error; output over MAX lines loses its passing subtests' lines first,
  their result lines included, and only then the middle of what the failing subtests
  said, so one assertion among long or many passing siblings stays); `gate.sh` sources it, it is
  not run by itself. `GATE_SEED_TESTS` lists the tests `make test-seeds` must pass: add a
  seed to the Makefile target and its test there. Change a check here and add its negative
  case to `gate-selftest.sh`. Last run: 2026-12-25, through `gate-selftest.sh`. Added by
  Sonnet 5.6, strengthen step 5, 2026-12-23; seeds list and `gate_show_failures` by Fable
  5.2, chunk n5-flake, 2026-12-25; failing subtests kept first by Fable 5.2, n5-flake
  repair round after Astra's review, 2026-12-25; passing result lines no longer count
  against the failure's lines, Fable 5.2, second repair after Astra's confirm review,
  2026-12-26 (last run then, through `gate-selftest.sh`).
- `gate-selftest.sh` — negative legs for the gate's checks: feeds each function in
  `gate-checks.sh`, and `check-agent-work.sh` in a throwaway repository, input it must
  reject and input it must accept. No services, no VMs, no gate lock; about a second. Last
  run: vm-1, 2026-12-25, chunk n5-flake on top of c4: `VERDICT: PASS` (53 cases; c4
  added five for the `## Diagrams` work-log rule and eleven for `check-diagrams.py`,
  n5-flake the legs for the second pinned seed and for `gate_show_failures`: a failing
  test's assertion text, a failing parallel test, a panic, a build error and a long
  failure are shown, passing tests' output is not). n5-flake repair round, Fable 5.2,
  2026-12-25: `VERDICT: PASS` (70 cases) with the legs for Astra's findings 2 and 3: a
  failing subtest's only assertion between long passing siblings is shown, and
  `agentprop-repeat.sh --judge` rejects a run in which the property was skipped; on the
  scripts before the repair those legs fail. Second repair, Fable 5.2, 2026-12-26:
  `VERDICT: PASS` (80 cases) with the legs for the confirm review's findings 2 and 3:
  one failing subtest before 200 empty passing ones keeps its assertion, and
  `agentprop-repeat.sh --judge` rejects a group selector that matched no group (the real
  log: the parent's PASS, "0 of 3 groups ran", "no tests to run") while a real
  single-group log is accepted; on the scripts at b68bb10 four of the new legs fail.
  Before that, 2026-12-23: 22 cases.
  Added by Sonnet 5.6, strengthen step 5, 2026-12-23.
- `check-diagrams.py [--update] [REPO_ROOT]` — holds `docs/diagram/` to the code: in each diagram
  file the arrow numbers `(N)` of the Mermaid block, the text block and the Arrows table
  are one set; every bold box in the Boxes table appears in both drawings; every
  backticked repository path exists, every `path:Symbol` names a Go func, type, method,
  const, var or field there, every `METHOD /route` is registered in `internal/httpapi` or
  `cmd`; text blocks fit 100 columns; a block under `<!-- c4-text: SCRIPT -->` is exactly
  what that drawing script in `docs/diagram/diagrams/` prints (`--update` rewrites it);
  the commit-rule Mermaid block equals its `.mmd`
  source and, where the `draw-visual` renderer is installed, its rendered embed is fresh;
  the index links every file. It cannot tell whether a picture is right. The gate runs it;
  about 0.1 s. Last run: vm-1, 2026-12-25, chunk c4: `check-diagrams: OK (6 diagrams)`;
  its first run found two citations naming the wrong file (`Store.GetAttempt`,
  `Store.JobAttempts` live in `pgstore.go`). Added by Opus 5.5, chunk c4, 2026-12-25.
- `github-render-shot.py BRANCH OUTDIR FILE.md...` — after a push, opens each file's page
  on github.com in headless Chromium (web-tools' Playwright on vm-1; the repository is
  public), waits for GitHub's Mermaid iframes, prints each iframe's SVG count and the
  start of its text, and saves one PNG per iframe; exit 1 when a page has no Mermaid
  iframe or one drew nothing. The evidence that a diagram renders on GitHub; look at the
  PNGs. About 15 s a page. Last run: vm-1, 2026-12-25, chunk c4, all six
  `docs/diagram/*.md` files on `completeness/c4`: one rendered SVG diagram each, PNGs
  inspected. Added by Opus 5.5, chunk c4, 2026-12-25.
- `cli-diff.sh OLD_FLAME NEW_FLAME [ARGS-FILE]` — runs two `flame` binaries with the same
  argument lists (help, usage errors, unknown commands and flags; nothing that needs a
  control plane) and diffs stdout, stderr and exit status per list; exit 0 only when all
  are identical. For a CLI dependency bump or a command-tree refactor. No services, no
  VMs; under a second. Last run: vm-1, 2026-12-25, chunk n5-agent, cobra v1.0.0 against
  v1.10.2: 21 invocations, one difference, in cobra's hidden `__complete` directive (the
  default `completion` command is switched off). Added by Opus 5.5, chunk n5-agent,
  2026-12-25.
- `gate-skip-allowlist.txt` — data, not a script: the tests the gate lets skip under
  `make test-int`, one glob and reason per line; anything else that skips fails the gate.
  Added by Opus 5.5, repair round, 2026-12-23.
- `../../scripts/clean-demo-store.sh [--prefix RUNID | --status]` (lives in `scripts/`
  because `demo_cleanup` calls it) — empties the `flamethrower-demo` bucket of the
  development SeaweedFS through `weed shell` (bucket delete frees its volumes) and
  vacuums; `--prefix` deletes one run's prefix; refuses a full clean while a demo's
  recorded PID is alive. Last run: vm-1, 2026-12-23, full clean: volumes 100/100 →
  35/100, ~4.3 GB deleted. Added by Opus 5.5, repair round, 2026-12-23.
- `model-mutations.sh [--tree DIR] [--run REGEX] [--checks N] [--repeat K] NAME... | --list` —
  plants one named mutation (product or test code), runs the property that should catch
  it (K times in a row with `--repeat`, caught only if every run failed), restores the
  file and any rapid failure file it left, and prints each run's first failure line, then
  `CAUGHT <name> (k/K runs)` or `SURVIVED <name>`; exit 0 only if every mutation was
  caught. `MUTATION_LOGS=DIR` keeps each run's log. `--tree` runs it in another checkout (a worktree of `main` shows what the old
  property missed). Mutations: `finding1` (review finding 1 reverted), `orphan-sweep`,
  `spec-lost-reply`, `outcome-read-fault`, `publish-conflict`, `no-scenarios`,
  `no-crash-draws` (control model); `a2-selffence`, `selffence-wallclock`, `drain-ignored`,
  `drain-deadline-ignored` (the agent waits its own DrainTimeout, not flamed's deadline;
  the edge witness's drain cases catch it: `--run
  '^TestScenarioGuestOutlastsTheOracle$/^drain$'`), `fenced-no-kill` (a fenced agent
  kills nothing and waits for its guests) and `fenced-late-no-kill` (it answers 3.5 s
  late and neither kills nor waits), which are the two probes of Astra's confirm review
  of n5-flake and are caught by the edge witness's evict and supersede cases (`--run
  '^TestScenarioGuestOutlastsTheOracle$/^(evict|supersede)$'`) and by the full property,
  `stage-wallclock`,
  `collect-wallclock` (agent property, `internal/agentprop`);
  `abandoned-success-wins`, `lost-success-ineligible`, `takeover-skips-loss` (the promoted
  Sol cases in `internal/control/handoff_cancel_int_test.go`), `blob-key-extra-component`,
  `log-seq-sign` (`internal/domain/keys_paired_test.go`) and `drive-needs-padding`
  (`internal/guestio/drive_boundary_test.go`). Needs the
  compose Postgres. Run it in a scratch worktree, not in a
  tree another test is using. Last run: vm-1, 2026-12-23, Fable's review, in a scratch
  worktree at bb4f9b1: `outcome-read-fault`, `publish-conflict`, `spec-lost-reply` and
  `orphan-sweep` all `CAUGHT` on the first run. Repair round, 2026-12-23, in the main
  checkout with nothing else running: the five agent mutations `CAUGHT (3/3 runs)` each
  (`--repeat 3`; runs 2 and 3 of each replayed run 1's fail file, see below). Confirm
  review, 2026-12-23, Fable, in a scratch worktree: the script now passes
  `-rapid.nofailfile` so every repeat draws its own cases; `a2-selffence` `CAUGHT (4/4
  runs)` with four seeds, `drain-ignored` 2/2, and `stage-wallclock` and
  `collect-wallclock` caught on their independent first runs. Promote-Sol round, Opus 5.5,
  2026-12-23, in its own worktree: the six mutations it added each `CAUGHT (1/1 runs)` with
  the intended failure line. Chunk n5-flake, Fable 5.2, 2026-12-25, in a scratch worktree
  of the branch under the gate lock: `a2-selffence` `CAUGHT (4/4 runs)` with four seeds
  (the self-fence oracle each time), and `selffence-wallclock`, `drain-ignored`,
  `stage-wallclock` and `collect-wallclock` `CAUGHT (2/2 runs)` each;
  `selffence-wallclock` is now caught by the stage-timeout scenario's "ended by the
  budget" check before the liveness bound it used to fail. n5-flake repair round, Fable
  5.2, 2026-12-25, scratch worktrees under the gate lock: Astra's fence probe
  (`TestReviewFenceEdge`, a reused guest with 8.5 s left) `SURVIVED` `a2-selffence` on
  the code before the repair and was `CAUGHT (3/3 runs)` after; a drain probe with a 9 s
  guest likewise `SURVIVED` the new `drain-deadline-ignored` before and was `CAUGHT (3/3
  runs)` after; with `--run '^TestScenarioGuestOutlastsTheOracle$/^fence$' a2-selffence`
  all four fence cases failed, and with `/^drain$' drain-deadline-ignored` all three
  drain cases. The full-property runs of that round are in its report. Second repair,
  Fable 5.2, 2026-12-26, a scratch worktree at 31a2a9d, one hold of the gate lock for the
  whole chain: under `fenced-no-kill` and under `fenced-late-no-kill` all six evict and
  supersede cases of the witness failed, each on "the heartbeat that fenced the agent
  did not kill it", and the full property caught both; the witness's fence cases still
  caught `a2-selffence` and its drain cases `drain-deadline-ignored`; the full property
  caught `a2-selffence` and `collect-wallclock`. A mutation may now replace several
  anchors (`plant FILE OLD NEW [OLD NEW]...`, all or none). The line the script prints
  as the failure is the log's first `_test.go:` line, which is a log line if the test
  logs before it fails
  (`agent_work/pain-points/2026-12-26-mutation-driver-first-line-is-a-log-line.md`).
  Added by Opus 5.5, strengthen, 2026-12-23; `fenced-no-kill` and `fenced-late-no-kill`
  by Fable 5.2, n5-flake second repair;
  `drain-deadline-ignored` by Fable 5.2, n5-flake repair round;
  `outcome-read-fault` and `publish-conflict` by Fable 5.2, review; the six promote-Sol
  mutations by Opus 5.5, 2026-12-23.
- `agentprop-repeat.sh [--tree DIR] [--overlay FILE.json] [--run REGEX] [--seed N]
  [--hold K] RUNS OUTDIR` — runs the agent property alone RUNS times with
  `-rapid.nofailfile` (each run draws its own cases, unless `--seed` pins them) under the
  host-wide gate lock, taken for K runs at a time (default 1; with gates queued all day
  one run per hold means one run per gate, about nine minutes each), and writes `OUTDIR/run-K.log` and `summary.txt` (exit status, the `MODEL
  COVERAGE` lines, the first failure line and its seed per run), then `VERDICT: PASS
  (N/N)` or `VERDICT: FAIL (k of N runs)`. A run counts only on evidence that the test ran and
  passed, never on go test's exit status alone: the whole-property run needs the
  property's PASS line and its numeric `N/N` coverage line, a run narrowed with `--run`
  needs a top-level PASS line, no "no tests to run" from go test, and, when `--run`
  names a subtest (`^Test$/^group$`), the PASS line of a subtest it selects (a group
  selector that matches nothing still gets the parent's PASS from Go); the summary says
  why a run was BAD. `--judge RC LOG`
  applies that verdict to a log without running anything (`gate-selftest.sh` uses it).
  `--tree` runs another checkout (a scratch worktree of a base); `--overlay`
  passes a `go test -overlay` file, which plants a forcing change or a new test file
  without editing that tree; `--run` picks another test or one group. Needs the compose
  Postgres. Run it detached with an exit file and do not edit it while it runs. Last run: vm-1, 2026-12-25, chunk n5-flake. On the base (14582dd, scratch
  worktree): 1 of 8 independent runs missed `stopped:collect_timeout` (14/15), 2 of 3
  with the scenario followed at once by an evict (`--overlay`), and seed
  13808450454844790303 failed 3 of 3 on the drain group. On the branch: `VERDICT: PASS
  (20/20)`, every run 15/15, `--hold 5`, four holds over about 90 minutes of queueing
  behind other gates; the seed passed 3 of 3. Again after merging chunk n5-agent
  (e7197de): `VERDICT: PASS (20/20)`, every run 15/15. The first attempt at twenty failed its
  first run on a mistake in the branch's own stage-timeout wait (seed
  15559785370407977450), fixed before the count started again. Repair round after
  Astra's review, 2026-12-25: `VERDICT: PASS (10/10)`, every run 15/15, `--hold 5`, at
  b766879 and again at eb49876 after merging chunk n4; seeds 13808450454844790303 and
  5010795166676277544 passed; and with `GOFLAGS=-skip=TestAgentAgainstControlPlane` (the
  review's reproduction of a run in which nothing ran) it now prints `BAD (no PASS line
  …)` and `VERDICT: FAIL (1 of 1 runs)`. Second repair after Astra's confirm review,
  Fable 5.2, 2026-12-26, a scratch worktree at 31a2a9d: `--hold 5 10` and the seeds
  13808450454844790303 (drain group) and 5010795166676277544 (whole property); the
  verdicts and logs are named in
  `/root/runs/flamethrower-completeness-build-2026-12-25/n5-flake-repair2-report.md`.
  `--judge` on the review's own log of a group selector that matched nothing
  (`n5-flake-confirm-evidence/no-group/run-1.log`, which the script at b68bb10 judged
  `ok`) prints `BAD (go test says no tests to run …)`.
  Added by Fable 5.2, chunk n5-flake, 2026-12-25; the verdict and `--judge` in the repair
  round; the group selector's own PASS line in the second repair.
- `sol-left-down.sh [RUNS]` — runs Sol's original `s4-left-down` fixture (SOL-1), taken
  unmodified from `origin/sol/adversarial`, against the current tree on this repository's
  compose services: a real agent is SIGKILLed with its VMM running and left down, and the
  run fails if the dead node keeps an attempt directory or cgroup. Boots VMs (x86_64,
  root); about 35 s a run; cleans up the schema, bucket prefix, cgroups and work directory
  of each run by its recorded ID. Do not wrap it in `flock` on the gate lock (the fixture
  takes it). Last run: vm-1, 2026-12-23, Fable's review of `opus/followups` at c391876:
  `VERDICT: PASS (3/3 runs)` and then `VERDICT: FAIL (5 of 6 runs …)`, the attempt cgroup
  left each time (review finding F1; 10 of 15 runs failed in all). Then, after the F1
  repair (Opus 5.5, 2026-12-23, at dbfe019): `VERDICT: PASS (15/15 runs)`, a VMM in the
  cgroup at the kill in every run, about 35 s a run as stated. Fable's confirm review
  (2026-12-23, at e1e3f8d): `VERDICT: PASS (12/12 runs)`; with ffbc097's two product files
  reverted in a scratch worktree, `VERDICT: FAIL (5 of 6 runs …)`. Added by Fable 5.2,
  follow-up batch review, 2026-12-23.
- `ux-walkthrough.sh` — runs every example in `docs/ux-work-guide.md` (image push, submit
  with an input, resubmit and conflict, a failing job, a timeout, refused submits, a job too
  big for any node, `flame top`, `logs -f`, cancel, drain, `flame gc`) against a throwaway
  cluster from `scripts/lib-demo.sh` (own schema and bucket prefix, deleted on exit) and
  prints the real output. Since N6 it is also pass/fail for what scripts rely on: each
  command whose exit status the guide states runs through `xc CODE …` (`PASS`/`FAIL
  exit-code` lines), plus checks on `--attempt` extraction, `job ls --state`, an
  `output_too_large` job that never prints `exit=`, `submit --wait`, `node drain` by prefix
  and by name, and `drain --wait`; it ends `VERDICT: PASS|FAIL`. Root, after `make deps-up
  build images`; one VM slot; about two minutes; run it under the gate lock. Last run:
  vm-1, 2026-12-25, chunk n6 (Opus 5.5): `VERDICT: PASS` (log
  `/root/runs/flamethrower-completeness-build-2026-12-25/n6-ux-walkthrough-1.log`).
  Earlier: 2026-12-23, Fable's review: all 45 commands then ran with the exit statuses and
  outputs the guide quoted. Added by Opus 5.5, UX guide, 2026-12-23.
