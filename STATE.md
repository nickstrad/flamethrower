# STATE — Flamethrower

**Goal.** A control plane that sends work to a cluster of Firecracker microVMs, with nodes
joining and leaving, object storage as the durable record and Postgres for live and cached
data. Spec and plan: [PLAN.md](PLAN.md). Standards: [CODING-APPROACH.md](CODING-APPROACH.md).
Agent rules: [AGENTS.md](AGENTS.md).

**Status (2026-12-26): the completeness program is stopped on two decisions that are Nick's (see "Open decisions": `n5-flake` and `n1`); six of its chunks are on `main`, the rest are built or briefed and held.** Slices 0–8, Fable's strengthening plan
(steps 2–6), the follow-up batch and the ARM removal are on `main`: `opus/build`,
`opus/strengthen`, `opus/followups` and `opus/arm-removal` were merged after passing
reviews (`git log --merges -4 main`). The platform is x86_64 only (PLAN.md D26); the full
gate passes and every demo, slice 5 included, prints `VERDICT: PASS`. Slice 9 is planned
and not built. The gate also runs in GitHub Actions (`.github/workflows/gate.yml`) on pushes to `main` and on pull requests; a push to `main` is judged from the commit before it, so it must carry a work log.

## Done

- Plan final (2e4e09f … 30704ed); dispositions in PLAN.md section 12.
- Slice 0 (1156acb): skeleton, compose, gate, slot locks, cgroups, `flame preflight`.
- Slice 1 (1156acb): flame-init, guestio, runners, `flame run-local`, `demo-s1`.
- Slice 2 (6723a49, 13ea891, d04abe7): `flamed`, `flame-agent`, `flame debug audit`,
  `demo-s2`; I4/I11/I12 concurrent families; blob-cache properties.
- Slices 3–4 (10b17fb and the CLI-resend commit): crash points, `demo-s3`, `demo-s4`.
- Slice 5 (d24dec8; rewritten for x86_64 only by the ARM removal, 508288a): env config, systemd
  unit, arch-aware claim, `demo-s5`.
- Slice 6 (9dd9dbc, 444dbb4): live logs, `flame job logs -f`, `/v1/status`, `flame top`,
  `/metrics`, `demo-s6`.
- Slice 7 (f5930e6, 5568068): `flamed rebuild`, `flamed gc`, maintenance lock, I10/I14
  property, `demo-s7`.
- Slice 8 (a7309a8, merge of helper/jailer, and the demo-s8 jailer commit): admission
  control (429s), HTTP fault tests, opt-in jailer for both launchers
  ([docs/knowledge/jailer.md](docs/knowledge/jailer.md)), `demo-s8` with jailed agents.
- Model properties for slices 3–5 (merge 11a29b0): `TestModelControlPlane`, six
  concurrent families, I5 liveness; three control/pgstore bugs fixed.
- Rulings pass (Fable, 2026-12-23): PLAN.md section 11 questions 4, 5 and 10 settled; D24
  (no simulation for power loss), I15 and slice 9 added.
  Report: `/root/runs/flamethrower-2026-12-22/fable-rulings-report.md`.
- Build review (Fable, FAIL) and its repair round (Opus): findings 1–7 fixed with
  catching tests, minors fixed or deferred with reasons. Commits 2d1f6e6 … a98492c;
  report `/root/runs/flamethrower-2026-12-22/build-repair-report.md`; gate `PASS` at
  a98492c; demos rerun on a store emptied by `scripts/clean-demo-store.sh`.
- Re-review (Fable, PASS, 2026-12-23) at 9a1488b: gate `PASS`, the mutation checks for
  findings 1 and 2 rerun, `demo-s3`, `demo-s4` and `demo-s7` `PASS` on an emptied store.
  Report `/root/runs/flamethrower-2026-12-22/build-rereview-report.md`; work log
  `agent_work/worklog/2026-12-23-build-rereview-fable.md`.
- Strengthening plan, steps 2–6 (`/root/runs/flamethrower-2026-12-22/dst-tla-analysis.md`
  section 5), branch `opus/strengthen`, merged: store-fault and crash draws in the control
  model, the agent on an injected clock with a stateful property, coverage verdicts the
  gate reads, demo oracles held to PLAN.md's text, the drift guard. Fable's review found
  two mediums; Opus repaired them (4c6b147 … 3ba1607); Fable's confirm review passed at
  3ba1607 (gate `PASS`; the self-fence revert caught in 4 of 4 independently seeded
  runs). Reports: `strengthen-review-report.md`, `strengthen-repair-report.md` and
  `strengthen-confirm-report.md` under `/root/runs/flamethrower-2026-12-22/`; work log
  `agent_work/worklog/2026-12-23-strengthen-confirm-fable.md`.
- Per-slice records: `/root/runs/flamethrower-2026-12-22/build-progress.md`; how to run each
  demo: README.md.
- Follow-up batch on Nick's rulings of 2026-12-23, branch `opus/followups`, built by Opus
  5.5, merged: SOL-1 fix (a guard per attempt removes its directory and cgroup when the
  agent dies, PLAN.md 2.4), the slice 4 cancel leg (`internal/clustertest`),
  `gc --delete` re-checks its lock, Sol's cases promoted (`make probe-s8` added), the
  rebuild ruling recorded. Fable's review found F1 (the guard left the cgroup when the
  VMM was running); Opus repaired it (ffbc097, dbfe019, e1e3f8d); Fable's confirm review
  passed at e1e3f8d: Sol's `s4-left-down` 12 of 12, red again with the fix reverted, gate
  `PASS` on its first run. Reports: `followups-report.md`, `followups-review-report.md`,
  `followups-repair-report.md` and `followups-confirm-report.md` under
  `/root/runs/flamethrower-2026-12-22/`; work log
  `agent_work/worklog/2026-12-23-followups-confirm-fable.md`.
- ARM removal on Nick's ruling of 2026-12-23 (PLAN.md D26), branch `opus/arm-removal`
  (9ec2184 … d000ed7), built by Opus 5.5, merged: arm64 builds, guest image and pins, the
  emulated and native demo legs, the emulator probe and the ARM-only arch branching are
  gone; non-x86 hosts are refused by explicit guards. Fable's review passed at d000ed7:
  gate `PASS` on its first run (31/31, 15/15, 15/15), `demo-s0` … `demo-s8` and
  `probe-s8` all `PASS` from an emptied store. Reports: `arm-removal-report.md` and
  `arm-removal-review-report.md` under `/root/runs/flamethrower-2026-12-22/`; work log
  `agent_work/worklog/2026-12-23-arm-removal-review-fable.md`.

- UX guide for people submitting work, [docs/ux-work-guide.md](docs/ux-work-guide.md), branch
  `docs/ux-work-guide` (3aaeb99, 0bf80e1), written by Opus 5.5, merged. Fable's review
  passed: every command, flag and spec field checked against the CLI on `main`, the worked
  example followed verbatim on a cluster started as README says, and the flows rerun on
  real VMs; the review fixed four wording nits and added three rough edges (25 now).
  Reports: `ux-doc-report.md` and `ux-doc-review-report.md` under
  `/root/runs/flamethrower-2026-12-22/`; work log
  `agent_work/worklog/2026-12-23-ux-work-guide-review-fable.md`.

- Completeness program, landed so far (2026-12-25): C4 diagrams in `docs/diagram/`
  (context, containers, operator paths, `flamed` and agent components, the commit rule),
  checked by `agent_work/scripts/check-diagrams.py` in the gate, with the standing rule in
  AGENTS.md section 5 and a `## Diagrams` work-log section (merge 9a5ec0a, Opus 5.5 built,
  Fable reviewed); CI, one workflow running the gate as root on a hosted runner, and three
  test helpers that ended themselves fixed (merge 82296c3, Opus 5.5 built, Fable
  reviewed; runner against vm-1 in `agent_work/kb/ci-runner-vs-vm1.md`). Reviews:
  `c4-review.md`, `ci-review.md` in the program's run directory. Chunk `n5-agent`
  (merge 34e5b80, Opus 5.5 built, Fable reviewed, `n5-agent-review.md`): D32 on the node
  (`stage_failed`, `collect_failed`, `artifact_conflict` through a signed HEAD, the guest's
  `invalid` flag giving `output_invalid`), the disk gate subtracting staged drives, the
  session file written before Register, cobra v1.10.2. The guest image was rebuilt.
  Chunk `n4` (merge 1735ffb, Opus 5.5 built, Fable reviewed, `n4-review.md`):
  `flame image build` (`internal/imagebuild`: a directory, a `docker export` tar, a
  `docker save` archive or an OCI layout → ext4 with `flame-init`, no root, nothing from
  the input executed, hostile archives refused), `GET /v1/images` and `flame image ls`,
  `make demo-image`; `images/build-images.sh` stays the base image's bootstrap.
  Chunk `n6` (merge 2ecd55f, Opus 5.5 built, Fable reviewed, `n6-review.md`): exit codes a
  script can read (0 succeeded, 3 cancelled, 4 not terminal yet, 5 failed), `409
  not_terminal`, `job ls --state`, `--attempt` on `job logs` and `job result`, node
  commands by name or ID prefix, `node drain --wait`, cancel resends; D41: a failed
  `result.json` names its final attempt, and GC keeps that attempt's files.

## In progress — the completeness program (started 2026-12-25)

Nick commissioned the completeness survey's items
(`/root/runs/flamethrower-completeness-2026-12-24/report.md`): N1–N6, CI and C4 diagrams.
Fable 5.2 orchestrates from the main checkout; it plans, briefs, reviews and lands, and
builds nothing. Rulings: PLAN.md section 13. Run directory (briefs, logs, pid and exit
files, reports): `/root/runs/flamethrower-completeness-build-2026-12-25/`.

**Rules of the program** (orchestrator brief and its two addenda, in the run directory):

- One fresh builder per chunk, headless, in its own worktree under the run directory.
- **Review seats (Nick, 2026-12-25): a Fable-built chunk is reviewed by Astra (Codex,
  `gpt-6.2-astra`); an Opus-built chunk by the orchestrator (Fable).** Repairs are
  re-reviewed by the same seat; one repair round per chunk. A Fable builder may push back
  on an Astra finding with evidence; Astra makes the final call in its confirm review.
- A chunk lands on `main` only on its reviewer's PASS, then the gate on the merge result,
  push, and (once the CI chunk is in) a green Actions run on the merge commit.
- **N1 hosts (Nick, 2026-12-25): vm-1 and nickstradlab, no other.** Control plane on
  nickstradlab, agents on vm-1 (PLAN.md D40).
- **Sign-in outage, 2026-12-25 about 21:49–22:18 UTC.** The vm-1 Claude sign-in expired and killed the orchestrator and the `n5-flake` repair, `n6` and `n1` builders (exit 1, "Failed to authenticate" in each log). Each was re-dispatched once with a "Resume context" section appended to its brief; a second failure of any of them stops that chain.
- `fable/drain-deadline` and its worktree belong to another chain: not touched here.
  Chunks that edit `internal/agent/node.go` stay out of its Complete retry loop.

**Chunks** (builder → reviewer; status). Order follows the survey: N5, N2, N1, N3, then
N4 and N6, with CI and the diagrams first.

| Chunk | What | Seats | Status |
|---|---|---|---|
| `ci` | GitHub Actions workflow running the gate | Opus → Fable | **landed** (merge 82296c3, fix c9c4755); review PASS |
| `c4` | `docs/diagram/` C4 seed and the standing rule in AGENTS.md | Opus → Fable | **landed** (merge 9a5ec0a); review PASS |
| `n5-flake` | the `TestAgentAgainstControlPlane` coverage flake | Fable → Astra | **HELD FOR NICK** at bf6e52d (pushed). Three Astra reviews and one arbitration: review FINDINGS; confirm FINDINGS; Wonder Full allowed one fenced second repair; Astra's final confirm (`n5-flake-confirm2.md`): findings 1 and 2 settled, its gate PASS first run, five of five at 15/15, and **one should-fix regression**: `agentprop-repeat.sh` (a hand-run driver, not used by the gate) reports FAIL for a passing run selected with a case-insensitive `--run` regex. By the ruling that is not a PASS: no further rounds. See "Open decisions" |
| `n5-control` | D27–D31, bounded lists (control, pgstore, httpapi) | Fable → Astra | **held with `n5-flake`** (Wonder Full's ruling: no fenced repair and no landing until `n5-flake` lands on its own Astra PASS; no cherry-pick workaround). At 514113e; the fenced second-repair brief is ready (`n5-control-repair2-brief.md`) |
| `n5-agent` | D32, disk gate, session file, cobra (agent, guestio, init) | Opus → Fable | **landed** (merge 34e5b80); review PASS |
| `n2-code` | D36–D38 (jailer default, tokens, versions) | Opus → Fable | built (835f6cd); review PASS (`n2-code-review.md`). **Held with `n5-flake`** (queued behind `n5-control`; the `n5-flake` ruling holds the queue). At its merge its migration `00003` becomes `00004`, `SchemaVersion` 4, if `n5-control` lands first |
| `n2-install` | D35, D39: units, bootstrap, production Compose, runbook | Opus → Fable | built (5ca19af, stacked on `completeness/n2-code`); review PASS (`n2-install-review.md`). **Held with `n5-flake`** (lands after `n2-code`) |
| `n1` | the two-host leg (D40) | Fable → Astra | **HELD FOR NICK** at de8eabd (pushed; stacked on `completeness/n2-install`). `make demo-cluster` PASS on real hosts in every counted run (control plane on nickstradlab, agents on vm-1; lab snapshots identical); the agent-on-the-lab leg is PENDING, staged for Nick. Three Astra reviews and one arbitration; Astra's final confirm (`n1-confirm2.md`): 2 blocking in the demo's recovery harness (a retry with a reused run ID can tear down the earlier run it refused to start over; the selftest's cleanup trap can remove a directory it refused), 2 should-fix (a failed nft delete and a failed remote probe can still clear state). By the ruling: no further rounds. See "Open decisions" |
| `n6` | CLI for scripts, D41 | Opus → Fable | **landed** (merge 2ecd55f); review PASS (`n6-review.md`). A failed job exits 5 (PLAN.md 13.4 amended at the merge). Its node lookups read one page of `/v1/nodes`: made to page in `n5-control`'s merge of `main` |
| `n3-retention` | D33: job expiry, node-row pruning | Fable → Astra | **not started: held with `n5-flake`** (needs `n5-control`, `n2-install` and `n6` on `main`); brief ready (`n3-retention-brief.md`) |
| `n3-gc` | D34: online GC | Fable → Astra | **not started: held** (after `n3-retention`); brief ready (`n3-gc-brief.md`) |
| `fence-oracle` | the self-fence oracle counts its allowance per call, not per clock step (test only; added after the red run below) | Opus → Fable | built (27c30a9, stacked on `completeness/n5-flake` b68bb10); review PASS (`fence-oracle-review.md`). **Held with `n5-flake`** (its branch contains that chunk's commits) |
| `disrupt-coverage` | `TestModelControlPlane_Disruptions` reached some required regions by luck (14/15 in Astra's gate on `n1`); the model now reaches them by construction, test only | Opus → Fable | **landed** (merge 6110e1f); review PASS (`disrupt-coverage-review.md`). Every gate log now prints `MODEL MARGINS`; measure again after `n5-control` merges (`agent_work/scripts/model-margins.sh`) |
| `n4` | `flame image build`, `flame image ls` | Opus → Fable | **landed** (merge 1735ffb); review PASS |

## Next, in order

0. **Nothing is running.** Nick decides on `n5-flake` and on `n1` ("Open decisions"). When
   `n5-flake` lands, the order is: `fence-oracle` (merge, keeping both sides of
   `internal/agentprop/agent_int_test.go`), `n5-control`'s fenced second repair
   (`n5-control-repair2-brief.md`; add to it `r.makeBusy(req, true, true)` from
   `disrupt-coverage-review.md`) and its one limited Astra confirm, `n2-code` (migration
   renumbered), `n2-install`, `n1` as Nick decides, `n3-retention`, `n3-gc`.

1. The chunk table above, top to bottom; two builders at most at once (vm-1 is small and
   shared), on disjoint file sets.
2. Final report: `/root/runs/flamethrower-completeness-build-2026-12-25/final-report.md`.
3. Parked by Nick (2026-12-23), not to be started: slice 9 (power loss; I15).

**Red run on the `n6` merge (2026-12-25).** Actions run 51859208543 on cbe2533 failed
`TestAgentAgainstControlPlane/drain` with "VM … still running 8.75s after the last accepted
heartbeat (SelfFence 8s)" (seed 16375349014140196050); its one rerun was green. Diagnosis
(`ci-n6-red/diagnosis.md` in the run directory): a defect in the test's oracle, in neither
`n6` nor the agent, and not fixed by `n5-flake`. Chunk `fence-oracle` fixes it. Until that
lands, a gate or Actions run that fails only with this signature is rerun once and recorded.

Until `n5-flake` lands, a gate that fails only with the `stopped:collect_timeout` 14/15
signature is rerun once (`agent_work/pain-points/2026-12-23-agent-property-gate-flake.md`).

## Open decisions and blockers

- **Nick: chunk `n1` is held for you (2026-12-26).** The cluster leg itself works and was
  shown on the two real hosts; what Astra will not pass is the demo's root-run
  teardown-and-recovery harness, which has produced a new defect in each of two repair
  rounds (`n1-review.md`, `n1-confirm.md`, `n1-confirm2.md`; ruling at the end of
  `n1-arbitration.log`). Your choices: (a) allow a third fenced repair of the four open
  items with an Astra check; (b) decide the harness is the wrong shape: keep `make
  demo-cluster` as a documented, attended procedure with a plain uninstall and no
  automatic recovery, and have that built and reviewed (the orchestrator's
  recommendation: each hardening round has added privileged surface on vm-1 and reach
  into your lab); (c) leave the leg on its branch as demonstrated and not landed. Product
  fixes on the branch that are worth landing either way: the `flame preflight --remote`
  object-store-address row and `install-control.sh --compose-bin`.

- **Nick: chunk `n5-flake` is held for you (2026-12-26), and seven chunks wait on it**
  (`fence-oracle`, `n5-control`, `n2-code`, `n2-install`, `n1`, `n3-retention`, `n3-gc`).
  What is left is one should-fix in a hand-run script: `agent_work/scripts/agentprop-repeat.sh`
  judges which subtest ran with `grep -E`, so a passing run selected with a Go-only regex
  (`(?i)^DRAIN$`) is reported as FAIL. It can report a false failure, never a false pass,
  and the gate does not use it. Everything else Astra asked for across three reviews is
  settled, and the gate passed on its first run for the builder and for Astra on bf6e52d.
  Your choices: (a) land `n5-flake` as it is and fix the driver in a follow-up (the
  orchestrator's recommendation); (b) allow one more micro-repair of that script with an
  Astra check; (c) keep it held. Evidence: `n5-flake-confirm2.md` and
  `n5-flake-arbitration.log` in the run directory. On (a) or a PASS under (b) the queue
  resumes from the chunk table.

- Nick: nickstradlab cannot run an agent until its user can open `/dev/kvm`
  (`sudo usermod -aG kvm nick`, then the node install as root). Nothing waits on it: the
  N1 leg runs with agents on vm-1 (D40); an agent on the lab is a staged leg.
- Nick, for his attention only: the rebuild ruling's "Redpanda" is read as "the object
  store" (PLAN.md 13.1).
- Nick: the questions still open in PLAN.md section 11 (1, 2, 3, 6, 7, 8, 9); 1 and 2 keep
  the plan's answers for this program.
- Nick, optional (from the ARM removal's review): the darwin/arm64 `flame` client went
  with ARM; `qemu-system-arm` (79 MB) is still installed on vm-1 and unused.
- lab-tools builder: branch `feat/firecracker-host-setup` was reviewed by Fable on
  2026-12-23 and not merged. D35 ends Flamethrower's dependence on it for new nodes.
- Left out on purpose (PLAN.md 13.1): more I10 fates, an HTTP body fuzz target, a
  model-store contract suite, streaming extract, a SIGKILL inside a held upload.

## Resume

- Work on a branch per unit of work in a worktree; `main` holds only landed work.
- **Resuming the completeness program:** read the chunk table above, then the run
  directory. Each chunk `<c>` has `<c>-brief.md`, `<c>.log`, `<c>.pid`, `<c>.exit` (written
  when the builder ends), `<c>-report.md` (the builder's), `<c>-review.md` (the
  reviewer's) and its worktree `wt-<c>` on branch `completeness/<c>`. A builder is alive
  if `/proc/$(cat <c>.pid)/cwd` is its worktree. A chunk with a pid file, no exit file and
  no live process died: read the log tail and dispatch it once more with the failure
  appended to its brief. Launchers: `launch-builder.sh <chunk> <model>` and
  `launch-astra.sh <chunk> <brief>` in the run directory. Usage gauges:
  `cd /root/Software/lab-tools/aiusage && go run ./cmd/aiusage`.
- `opus/build`, `opus/strengthen`, `opus/followups` and `opus/arm-removal` are merged; start new work from `main`. The build run was
  `/root/runs/flamethrower-2026-12-22/run-opus-build.sh`; it writes `opus.done` when it ends. Run records for the planning round
  are under `/root/runs/flamethrower-2026-12-22/` (`fablefinal.done` marks this revision).
- To check the host is still able to run VMs: `agent_work/scripts/kvm-smoke.sh`.
- If a bucket demo fails with HTTP 500 "no writable volumes", the development store is
  full: `scripts/clean-demo-store.sh` (no demo running) empties the demo bucket.
