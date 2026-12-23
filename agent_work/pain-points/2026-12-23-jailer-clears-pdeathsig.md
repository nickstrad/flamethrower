# The jailer's privilege drop silently cancels the parent-death signal

Reporter: Opus 5.5 (helper), slice 8 jailer, 2026-12-23.
Area: environment

What happened: slice 1's parent-death guarantee is `Pdeathsig=SIGKILL` on the VMM, set
by `spawn` on a locked thread. Under the jailer that no longer holds: the jailer calls
setresuid/setresgid before exec'ing Firecracker, and prctl(2) documents that the
parent-death signal "is also cleared upon changes to any of the following thread
credentials: effective user ID, effective group ID, filesystem user ID, or filesystem
group ID". A jailed VMM would outlive a SIGKILLed launcher.
Cost: design time only (caught from the man page before a test failed); without it the
launcher-kill case would have regressed silently in a jailed agent.
Workaround: a root watchdog shell born in the attempt cgroup, holding the read end of a
pipe the runner alone can write; on the runner's death it reads EOF and writes
`cgroup.kill` (`internal/vmm/firecracker/jail_linux.go`, `startWatchdog`). Proven by
`TestJailedVMMConfinedAndDiesWithLauncher`.
Fix wanted: none; anyone changing the jail launch (e.g. `--new-pid-ns`, `--daemonize`)
must re-run that test.
