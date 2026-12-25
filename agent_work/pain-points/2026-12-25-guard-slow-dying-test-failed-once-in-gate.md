# `TestGuardRemovesCgroupOfASlowDyingVMM` failed once in a merge gate, cause not captured

Reporter: Fable 5.2 (orchestrator, completeness program), 2026-12-25 UTC.
Area: code | process

What happened: the gate on the merge of `completeness/c4` (documents and scripts only, no
Go change) failed its second run on `--- FAIL: TestGuardRemovesCgroupOfASlowDyingVMM
(0.52s)` in `internal/vmm/cgroup` (the first run had failed on the known agent-property
flake). The gate printed only the `--- FAIL` line, so the assertion is lost. Run alone six
times straight afterwards (`FLAME_TEST_INT=1 go test -count=1 -run
'^TestGuardRemovesCgroupOfASlowDyingVMM$' ./internal/vmm/cgroup/`) it passed six times. The
host was busy: three builders of the program were running tests in other worktrees, load
average about 5.7 on 4 vCPUs, under 1 GiB free. The test starts a 256 MiB stand-in VMM per
trial. Log: `/root/runs/flamethrower-completeness-build-2026-12-25/c4-merge-gate-run2.log`.
Not established: whether another worktree's cgroup test interfered (the cgroup tests of
two worktrees can run at once outside the gate lock), or memory pressure did.
Cost: one extra gate run (about 10 minutes) and no diagnosis.
Workaround: rerun; compare alone.
Fix wanted: the gate should keep a failing test's output (chunk `n5-flake` is asked for
this); then find whether cgroup tests in two worktrees share names under one cgroup root.
