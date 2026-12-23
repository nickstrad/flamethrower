# A stand-in VMM that shows the cgroup-removal race needs care, and a careless one hangs

Reporter: Opus 5.5, F1 repair round, 2026-12-23 UTC.
Area: tests (internal/vmm/cgroup, internal/clustertest)

What happened: to reproduce F1 without booting a VM I re-executed the test binary as a
memory-holding stand-in VMM. Three things cost time:
- The stand-in inherited the helper's environment, so `TestMain` ran it as another guard
  helper instead of the stand-in; that helper's `Create` of the same cgroup name failed,
  the stand-in exited at once, and the parent's "wait until it holds its memory" loop
  spun until I killed the test by PID. Give a re-executed stand-in a clean environment.
- Without `Pdeathsig` the stand-in is still alive when the guard writes `cgroup.kill`, so
  the guard's first `cgroup.procs` read still lists it, it sleeps 50 ms, and by then the
  exit is over: the old guard passed. The race needs the VMM *already dying* when cleanup
  starts, as a real launch is (parent-death signal on the agent's death).
- `sleep` (the old gate stand-in) exits instantly and can never show it.
Cost: about 15 minutes.
Workaround / fix: `hog` in `internal/vmm/cgroup/guard_linux_test.go` and
`internal/clustertest/leftdown_int_test.go`: 256–512 MiB over 8 threads, clean env,
`Pdeathsig: SIGKILL`, readiness gated on VmRSS. The kb note in
`agent_work/kb/harness-gotchas.md` records the recipe.
Status: resolved (the tests are in the gate).
