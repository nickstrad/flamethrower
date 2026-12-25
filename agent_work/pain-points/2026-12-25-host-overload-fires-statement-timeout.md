# A model property fails with a statement timeout when another project loads vm-1

Reporter: Fable 5.2, chunk n5-control repair, 2026-12-25.
Area: environment

What happened: an ad-hoc `go test ./internal/control` ran while another project on vm-1
was in a `next build` with many workers and another worktree's gate was in `make
test-int`. The load average went to 161 on 4 vCPUs. `TestModelControlPlane` (40/40)
passed in 127 s; `TestModelControlPlane_Disruptions` then failed at step 164 with
`ReaperTick: pgstore: infrastructure: ERROR: canceling statement due to statement timeout
(SQLSTATE 57014)`, and rapid reported `flaky test, can not reproduce a failure`. Nothing
holds a row lock across calls in that property (its calls are sequential), so a 10 s
statement can only be Postgres starved of CPU. The same package passed on the next run
with the host quieter. The whole package took 931 s instead of about 300 s.
Cost: one 15 minute run, and a failure that reads like a product fault (a stuck lock).
Workaround: before a long integration run, look at `uptime`; with a load average far
above the CPU count, wait. Run long things under the gate lock
(`flock /run/lock/flamethrower-gate.lock …`) so at least this repository's runs queue.
When a property fails with 57014 and rapid cannot reproduce it, check the load before
reading the model.
Fix wanted: the gate (and `run-demos.sh`) could print the load average when they start
and when a leg fails, so the log itself says the host was starved. The statement timeout
(10 s) is right for production and should not be raised for tests.
