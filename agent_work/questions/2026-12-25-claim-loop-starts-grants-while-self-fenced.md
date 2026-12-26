# Should the agent refuse to start grants while it is self-fenced?

Asked by: Opus 5.5, completeness chunk fence-oracle, 2026-12-25 UTC.
Who can settle it: planner (PLAN.md section 2.4, self-fencing; a product change in
`internal/agent`).
Status: open. Nothing waits on it: the agent property allows for the window as it is.

**What happens.** The claim loop (`claimLoop`, `internal/agent/node.go`) does not look at
the fence. A `Claim` can succeed while no heartbeat has been accepted for more than
SelfFence: flamed's session lives for the session TTL (10 s), longer than SelfFence (8 s),
and a claim's reply can land after a stall lifts and before the next heartbeat is
accepted. The agent then stages the grant and starts its VM, and `selfFenceWatch`'s
default branch ("attempts started since are killed too") kills it at its next 250 ms tick.
The agent property sees this window (its stats count "a VM started while fenced is given
one more watch tick"), and its self-fence oracle carries an allowance for it
(`fenceAllowance`, `internal/agentprop/agent_int_test.go`); that allowance, counted per
oracle call instead of per clock step, is what made Actions run 51859208543 red
(`agent_work/pain-points/resolved/2026-12-25-selffence-oracle-same-clock-call.md`).

**Why it may matter.** Correctness does not depend on it: PLAN.md 2.4 says self-fencing
only shortens overlap, and the VM lives at most one watch tick. But the attempt is spent
for nothing: it is staged, started, killed `stopped:self_fenced`, and settled through the
loss path, where it is charged if its command had started. A node coming back from a
partition can do this to every grant of its first claim.

**What would settle it.** A ruling on whether `claimLoop` (or `start`) should skip
claiming, or hand its grants back unstarted as a drain does (flamed's `Release`), while
`since > SelfFence` as the watch computes it. If yes: a product chunk in `internal/agent`
with a witness (a grant landing after SelfFence is not started), and the oracle's allowance in the agent property could
then be removed, making `checkSelfFence` tighter by one step.
