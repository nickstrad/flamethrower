# Many short runs under the gate lock wait hours behind other chunks' gates and demos

Reporter: Opus 5.5, chunk disrupt-coverage, 2026-12-26.
Area: process | tooling

What happened: the chunk measured coverage margins over 40 seeded runs of the two control
model properties (about 2.3 minutes a run), each run taking
`/run/lock/flamethrower-gate.lock` so it would not load the host under someone else's
gate. Two other chunks' gates and a `make demo-cluster` were queued at the same time.
`flock` is not first come, first served: whoever retries at the moment the lock is freed
gets it, so the measurement's runs waited 10 to 20 minutes each, and 40 runs before plus
40 after plus the mutation legs took hours instead of about two.
Cost: most of the chunk's wall-clock time.
Workaround: start the before and after measurements and the mutation legs at once, each
taking the lock per run, and write the documentation while they queue. The model
properties use the in-memory object store (`memoryBackend` in
`internal/control/env_int_test.go`) and their own Postgres schema, so a SeaweedFS
recreation cannot break them; the lock only keeps the host's 4 vCPUs from being shared
with a timing-sensitive gate.
Fix wanted: a measurement mode that needs no lock: run the model properties in a CI job
(GitHub Actions already runs the gate) with a matrix of seeds, or a second, smaller lock
for CPU-only test runs that a gate's timing-sensitive steps take and model runs share.
