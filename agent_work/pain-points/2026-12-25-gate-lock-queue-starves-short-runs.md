# With gates queued all day, a job that takes the gate lock once per short run gets one run per gate

Reporter: Fable 5.2, completeness chunk n5-flake, 2026-12-25 UTC.
Area: environment | process

What happened: the chunk's acceptance needed twenty runs of `TestAgentAgainstControlPlane`
alone (60 to 80 s each), "serialized under the gate lock". My script took
`/run/lock/flamethrower-gate.lock` once per run so that a queued gate could get in between
runs. Three other builders and the orchestrator were running gates (eight to twelve
minutes each) back to back, and `flock` hands the lock to whoever is waiting: after every
one of my runs a gate took it. Two runs finished in eighteen minutes; twenty would have
taken about three hours.
Cost: about 25 minutes before I noticed and restarted the count.
Workaround: `agent_work/scripts/agentprop-repeat.sh --hold 5` takes the lock for five runs
at a time (about six minutes, less than one gate) and releases it between holds. Twenty
runs then took four holds.
Fix wanted: nothing in the lock. Anything that repeats a short test under the gate lock
should hold it for about a gate's length per turn, not per run; and a foreground command
that queues on the lock can outlive the tool's ten-minute limit, so run such things
detached with an exit file from the start.

Seen again: Fable 5.2, n5-flake repair round, 2026-12-25 UTC. A chain of eleven short
steps (witness tests of a few seconds each, and `model-mutations.sh` wrapped in `flock`),
each taking the lock by itself, took 55 minutes for about four minutes of test time: one
step per gate or demo that was queued. `--hold` does not help a chain of different
commands. What would: one `flock` around the whole chain, which needs
`agentprop-repeat.sh` to be told the caller already holds the lock (it opens the lock
file itself, so under an outer `flock` it would wait for its own parent). Not built in
the repair round (out of its scope); a `--no-lock` flag for that case is the fix wanted.
