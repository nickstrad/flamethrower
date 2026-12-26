# A demo waits behind every gate on the host, in no particular order

Reporter: Fable 5.2, chunk n1, 2026-12-25 UTC.
Area: process | tooling

What happened: `make demo-cluster` was launched under `/run/lock/flamethrower-gate.lock`
as the program's rules ask (any demo holds the gate lock). Two other chunks' gates, a
confirm review's repeat runs and a CI diagnosis were on the same lock; `flock` grants it
to whichever waiter the kernel wakes, not to the oldest. The first run waited 32 minutes
for a 5-minute demo whose only load on vm-1 is a release build and two small VMs, and
which never touches the shared development stores the lock was introduced to protect.
Cost: 32 minutes of the first debugging run; later runs were luckier (seconds).
Workaround: launch detached and do something else
(`agent_work/scripts/run-demo-cluster.sh RUN_DIR TAG`); read
`lsof -t /run/lock/flamethrower-gate.lock` to see who holds it and who waits.
Fix wanted: two locks instead of one: the store lock for anything that runs `compose up`
or writes the shared bucket, and the slot locks (already there) for VMs; or a queueing
wrapper that grants in arrival order and prints the position.

2026-12-26, n1 repair (Fable 5.2): the first cluster run of the repair waited 18 minutes
(01:40 to 01:58 UTC) behind another chunk's gate. What helped: chain everything that needs
the lock into one detached script and take the lock once for the whole chain (the kill
test, both acceptance runs and the two demos), instead of once per run.
