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
