# The CI runner against vm-1: what differs and what it means for the gate

The gate runs in GitHub Actions (`.github/workflows/gate.yml`) on `ubuntu-24.04`, the
standard hosted runner (the repository is public). Evidence: the CI chunk's runs on the
draft pull request #1, 2026-12-25 (run URLs in
`/root/runs/flamethrower-completeness-build-2026-12-25/ci-report.md`); the "runner facts"
step prints the lines quoted here in every run.

## Facts about the runner (as seen 2026-12-25)

| | vm-1 | hosted runner |
|---|---|---|
| CPU, memory | 4 vCPUs, 7 GiB, shared with other agents | 4 vCPUs, 15 GiB, ours alone |
| Kernel | 6.8.0 | `Linux 7.0.0-1020-azure x86_64` |
| `/dev/kvm` | yes | yes: `runner: /dev/kvm present and usable as root` |
| User | root | `runner`, with passwordless `sudo`; the workflow runs the gate as root (`sudo -E env PATH=…`) |
| cgroup v2 | yes | yes, root `subtree_control: cpuset cpu io memory pids` |
| `/opt/lab-firecracker`, guest images | yes | absent |
| Postgres, SeaweedFS | shared compose project `flamethrower` | the job's own, from the same `compose.yaml` |
| Go | go.mod's version | the same (`actions/setup-go`, `go-version-file: go.mod`) |

## What that means for the gate

- **As root, the runner runs the same tests.** `agent_work/scripts/gate-test-list.sh`
  on vm-1's `make test-int` log and on the runner's (`gate-logs` artifact) lists the same
  tests with the same eight allowlisted skips (`TestFirecracker*`, `TestJailed*`,
  `TestS3WriteSurvivesRestart`, which the gate runs in its own step). The root-only tests
  (`internal/vmm/cgroup`, `TestPrepareJailLayout`, `TestLeftDownNodeKeepsNoAttemptState`)
  run on both. Run as the `runner` user they would skip, and the left-down test would fail
  the skip allowlist.
- **No microVM boots on either host in the gate.** `TestFirecracker*` and `TestJailed*` need
  `FLAME_TEST_KVM=1`, set only by `make test-vm`. The runner has KVM and could boot one,
  but it has no Firecracker pair and no guest images (`images/build-images.sh` assumes
  vm-1's `/opt/lab-firecracker` and shared images). Bringing `test-vm` and the demos to CI
  is the installable-node work (PLAN.md D35), not this workflow.
- **The gate lock is uncontended on the runner.** `/run/lock/flamethrower-gate.lock` is
  created fresh; the lock's only job on vm-1 is to queue gates from different worktrees.
- **Timing differs.** The runner's kernel and idle CPUs exposed two timing assumptions in
  tests that vm-1 hid (fixed in the CI chunk): the slow-dying VMM stand-in (`hog` in
  `internal/vmm/cgroup` and `internal/clustertest`) parked every goroutine on `select {}`
  and was ended by Go's deadlock detector a moment after it filled its memory, so on the
  runner the guard tests failed or hung until `test-int`'s 30-minute timeout (the guard
  helper that plays the agent had the same defect, and once failed vm-1's gate too); and on kernel
  7.0 a killed stand-in can still be exiting (`PF_EXITING`, not yet a zombie) after its
  emptied cgroup was removed. When a runner-only failure appears, suspect timing first and
  reproduce it on vm-1 before calling it an environment difference.
- **`TestAgentAgainstControlPlane` flakes far more on the runner than on vm-1** (chunk
  `n5-flake`). Of the six completed gate attempts on the CI chunk's pull request, four
  failed only on it: three as the coverage miss (`MODEL COVERAGE TestAgentAgainstControlPlane:
  14/15`, `never reached: attempt reason stopped:collect_timeout`) and one as the
  property failure `hangGet: the held transfer had not ended 1m30.25s of clock time in`
  (`drain` group, seed 7091485097653789082). On vm-1 the documented rate is about one
  gate in three or fewer (`agent_work/pain-points/2026-12-23-agent-property-gate-flake.md`).
  The workflow does not retry; until `n5-flake` lands, a red run whose only failure is
  this test is that flake, and the brief allows one rerun of the job.

## Working with it

- Logs: `gh run view <id> --log`; the gate's own test logs: `gh run download <id>` (the
  artifact `gate-logs`: `test-fast.log`, `test-int.log`, `seeds.log`, `s3-restart.log`,
  `selftest.log`). Logs of a run that is still going are not available through `gh`.
- A run takes about 15–20 minutes, most of it `make test-int`.
- A quick experiment on the runner: push a throwaway branch carrying a temporary workflow
  with `on: push: branches: [<that branch>]`; the gate workflow itself only runs for `main`
  and pull requests. Delete the branch afterwards.
- `origin` is SSH, so workflow files can be pushed although the `gh` token has no
  `workflow` scope.
