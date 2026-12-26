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
  `check-diagrams.py`. Last run: vm-1, 2026-12-23, Fable's review of
  `opus/arm-removal` at d000ed7: `GATE: PASS` on the first run (31/31, 15/15, 15/15), about 6 minutes.
  Since the CI chunk (2026-12-25) the fast budget runs `go test -v` into a log and prints
  each test that skipped (`gate: fast-budget skip:`), and `GATE_LOG_DIR=DIR` keeps the
  gate's logs in DIR. It also runs in GitHub Actions on pushes to `main` and on pull
  requests (`.github/workflows/gate.yml`, as root on the hosted runner; differences:
  `agent_work/kb/ci-runner-vs-vm1.md`). Last run: vm-1, 2026-12-25, chunk n5-agent at 1b6901c:
  `GATE: PASS` on the first run (31/31, 15/15, 15/15).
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
  recreated the shared SeaweedFS container; demo-s5 rerun alone under the gate lock: PASS. Then vm-1, 2026-12-25, chunk n2-code at 23e429c, under the gate lock: nine of ten PASS (every agent jailed but probe-s8's), demo-s0 FAIL at its `--remote` flamed start while the shared SeaweedFS was being recreated; demo-s0 rerun alone: PASS. Added by Opus 5.5, strengthening repair round, 2026-12-23.
- `check-imports.sh` — package boundary check: `internal/domain`, `control`, `agent`,
  `guestio` import no adapter, driver or SDK; `cmd/flame-init` imports only stdlib,
  `guestio`, `internal/version` and `x/sys` (`internal/version`: stdlib only; chunk n2-code); rapid only in tests and `*test` helper packages; OpenTelemetry
  and Prometheus only in `internal/telemetry` and `cmd/`. Fails if `go list` fails. Also
  fails on a direct `time.Now`/`Since`/`Until`/`Sleep`/`After`/`AfterFunc`/`Tick`/
  `NewTimer`/`NewTicker` call in `internal/agent` non-test code outside `clock.go` (the
  agent reads time only through its injected `Clock`), and on any `context.WithTimeout`,
  `WithDeadline` or their `Cause` forms in `internal/agent` non-test code other than a
  `WithTimeout` whose duration is `cfg.CallTimeout` or `cfg.ClaimTimeout` (protocol
  budgets go through `budgetContext`). Last run: vm-1, 2026-12-25, chunk n2-code: OK with flame-init importing `internal/version`. Before: 2026-12-23, OK; with the stage budget put
  back on `context.WithTimeout(ctx, g.StageBudget)` it failed (exit 1) naming
  `node.go:550`. Added by Opus 5.5, build, 2026-12-23; clock rule by Opus 5.5,
  strengthening step 3; budget rule by Opus 5.5, strengthening repair round.
- `gate-checks.sh` — the gate's verdicts on test logs as shell functions (skip allowlist,
  tests ran, pinned seed, SeaweedFS restart); `gate.sh` sources it, it is not run by itself.
  Change a check here and add its negative case to `gate-selftest.sh`. Last run: 2026-12-23,
  through `gate-selftest.sh`. Added by Sonnet 5.6, strengthen step 5, 2026-12-23.
- `gate-selftest.sh` — negative legs for the gate's checks: feeds each function in
  `gate-checks.sh`, and `check-agent-work.sh` in a throwaway repository, input it must
  reject and input it must accept. No services, no VMs, no gate lock; about a second. Last
  run: vm-1, 2026-12-25, chunk c4: `VERDICT: PASS` (38 cases; c4 added five for the
  `## Diagrams` work-log rule and eleven for `check-diagrams.py`). Before that, 2026-12-23:
  22 cases, the coverage-list case added in the strengthening repair round. Added by Sonnet 5.6, strengthen step 5,
  2026-12-23.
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
- `jail-stage-measure.sh BIN_DIR [JOBS]` — what a jailed attempt costs a real agent in bytes
  written: starts `flamed` and one `flame-agent` from BIN_DIR (any checkout's `make build`,
  so an older commit can be measured too) on a throwaway cluster from `scripts/lib-demo.sh`,
  jailed with `/opt/lab-firecracker/bin/jailer`, runs a warm-up job (fills the cache) and
  JOBS small jobs (default 3), and prints each job's `write_bytes` delta of the agent
  process (`/proc/<pid>/io`) and wall time, then the mean. Root, after `make deps-up
  images`; one VM slot; run it under the gate lock (`flock
  /run/lock/flamethrower-gate.lock …`). Last run: 2026-12-25 (n2-code): base 7322804 wrote 110.1 MiB per jailed job, n2-code 3.9 MiB per job; warm-up 216.3 vs 110.1 MiB. Added by Opus 5.5,
  chunk n2-code, 2026-12-25.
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
  `stage-wallclock`, `collect-wallclock` (agent property, `internal/agentprop`);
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
  the intended failure line. Added by Opus 5.5, strengthen, 2026-12-23;
  `outcome-read-fault` and `publish-conflict` by Fable 5.2, review; the six promote-Sol
  mutations by Opus 5.5, 2026-12-23.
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
  prints the real output. Root, after `make deps-up build images`; one VM slot; about a
  minute. Not a pass/fail harness: rerun it and diff against the guide when the CLI
  changes. Last run: vm-1, 2026-12-23, Fable's review, on the branch with `main` merged in
  (x86_64 only): all 45 commands ran with the exit statuses and outputs the guide quotes.
  The review dropped the `--arch arm64` refusal probe (not in the guide; ARM is gone, PLAN.md
  D26). Added by Opus 5.5, UX guide, 2026-12-23.
- `compose-recreate-probe.sh [GIT-REF]` — does `docker compose up` from a second checkout
  recreate the containers the first one created? Copies this checkout's `compose.yaml`
  (and, with a ref, that ref's `compose.yaml` and the file it bind-mounted) into two
  scratch directories and brings the throwaway project `flamethrower-recreate-probe` up
  from each, with random host ports; prints `kept` or `recreated` per file and removes
  the project. Exit 0 when this checkout's file is kept and the old one (the negative
  leg) recreated. Never touches the shared `flamethrower` project. About a minute.
  Last run: vm-1, 2026-12-25, chunk n2-install, against 835f6cd: this checkout's
  `compose.yaml` kept, 835f6cd's (bind-mounted `./deploy/seaweedfs/s3.json`) recreated.
  Added by Opus 5.5, chunk n2-install, 2026-12-25.
- `install-control-system-check.sh` — exercises `install-control.sh --system` as root
  without touching `/etc`: scratch prefix and config directory, runtime units in
  `/run/systemd/system`, its own Compose project and ports (36532, 36433, 36800, 36890).
  Checks both units active, `control.env` 0600, flamed running as a dynamic non-root user,
  a restart after its lock session is terminated, then `--uninstall --purge` leaves
  nothing. Run under the gate lock. About two minutes. `make demo-install` covers the
  user mode; this covers the system mode.
  Last run: see the n2-install work log. Added by Opus 5.5, chunk n2-install, 2026-12-25.
- `run-demo-cluster.sh RUN_DIR TAG [make variables]` — `make demo-cluster` (the two-host
  demo, PLAN.md D40) detached under the gate lock, with `RUN_DIR/demo-cluster-TAG.log`,
  `.pid`, `.exit`, and in `RUN_DIR/demo-cluster-TAG/` the control host's before and after
  snapshots and `lab-mutations.log`, every command of the run that changed the control
  host. Run from the checkout to test; pass
  `CLUSTER_CTL_SSH=user@host CLUSTER_CTL_ADDR=address` for a control host other than
  nickstradlab. Do not edit `scripts/demo-cluster.sh`, `scripts/lib-*.sh` or
  `deploy/install/` while it runs. It gives the demo its run ID (`DEMO_RUN_ID`); when
  `make` returns with that run's state directory still under
  `/var/lib/flamethrower-demo/cluster/` (the demo's shell was killed, or its teardown
  could not finish), it runs `scripts/demo-cluster-recover.sh` for that directory, and
  for no other, into the same log before writing the exit file. Last run: vm-1 against
  nickstradlab, 2026-12-26, n1 repair (Fable 5.2): `VERDICT: PASS`, exit 0, 111 `PASS` lines in
  about 5 minutes after an 18-minute wait for the lock; the acceptance runs on the final
  commit are in the repair reports (`n1-repair-report.md`, `n1-repair2-report.md` in the
  program's run directory).
  Added by Fable 5.2, chunk n1, 2026-12-25; the recovery step in the n1 repair, 2026-12-26;
  scoped to the launched run in the second repair, 2026-12-26.
- `demo-cluster-selftest.sh` — holds the cluster demo's teardown, recovery command and
  judgments (`scripts/lib-cluster.sh`, `scripts/demo-cluster-recover.sh`) to the cases
  they must get right, on vm-1 alone: `ssh`, `scp` and the control host's `docker` are
  stand-ins in a scratch directory, so nothing leaves the host. Cases: a teardown with a
  failing node uninstall, an unreachable control host, a failing control uninstall, a
  leftover volume, a Docker that does not answer, a foreign marker; a shell killed with
  SIGKILL while its nftables drop rule is in place, then the recovery command; the
  cgroup-root lock rule; an empty attempt cgroup; the re-register, cache and inspection
  judgments; the CLI wrapper; foreign state fixtures (another owner, symbolic links, a
  world-writable parent, a command substitution or an unknown key in the file), each
  refused by the listing and by the recovery; the launcher recovering only the run it
  launched; an nft that fails; the claim on the control host's directory; three static
  checks of `scripts/demo-cluster.sh`. As root, about 30 s, boots no VM, takes no gate
  lock (it makes nftables tables, one slice, cgroups and state roots under
  `/var/lib/flamethrower-demo/` of its own names and removes them).
  `SELFTEST_CODE=<another checkout>` holds that checkout's scripts to the same cases,
  which is how a case is shown failing on the code before a fix.
  Run it after any change to `scripts/lib-cluster.sh` or the recovery command, before a
  run against the lab. Prints `SELFTEST: PASS` or `FAIL`.
  Last run: vm-1, 2026-12-26, n1 second repair: `SELFTEST: PASS`, 96 `PASS` lines; the
  same script against `1b3c61f` (`SELFTEST_CODE`): `SELFTEST: FAIL`, 40 `FAIL` lines.
  Added by Fable 5.2, n1 repair, 2026-12-26; cases I to M in the second repair.
- `uninstall-control-failclosed-check.sh [INSTALL_DIR]` — `install-control.sh --uninstall`
  must keep the install when the stores cannot be removed. Runs the installer's uninstall
  path as `nobody` against a scratch prefix with a stand-in `flame-stack` that fails, then
  one that succeeds (and a stand-in `systemctl`); touches no Docker object or unit. Give
  another checkout's `deploy/install` to see the old behaviour. As root, a second or two.
  Prints `CHECK: PASS` or `FAIL`. Last run: vm-1, 2026-12-26, n1 repair: `FAIL` on d5d4e75
  (the install was deleted after a failed purge), `PASS` on the fix.
  Added by Fable 5.2, n1 repair, 2026-12-26.
