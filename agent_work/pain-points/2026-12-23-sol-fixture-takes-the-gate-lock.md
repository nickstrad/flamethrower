# Sol's `cluster.py` takes the gate lock itself: wrapping it in `flock` deadlocks

Reporter: Fable 5.2, follow-up batch review, 2026-12-23 UTC.
Area: tooling

What happened: following `agent_work/kb/clustertest.md` ("run ad-hoc integration tests
under the gate lock") I ran `flock /run/lock/flamethrower-gate.lock python3 cluster.py
s4-left-down`. It printed its header and then sat for ten minutes: `cluster.py` (on
`sol/adversarial`) opens `/run/lock/flamethrower-gate.lock` and takes `LOCK_EX` itself,
on a second open file description, which waits for the outer one for ever
(`/proc/<pid>/stack` showed `locks_lock_inode_wait`). Separately, my cleanup loop
`for id in $IDS` ran once with the whole list as one word: the Bash tool's shell is zsh,
which does not split unquoted variables (a cousin of
`2026-12-23-zsh-env-string-fakes-a-caught-mutation.md`).
Cost: about 12 minutes.
Workaround: run the fixture without an outer `flock`; run loops over word lists in
`bash -c`.
Fix wanted: none in Sol's file (it is not on this branch);
`agent_work/scripts/sol-left-down.sh` now runs the fixture the right way and says so in
its header.
