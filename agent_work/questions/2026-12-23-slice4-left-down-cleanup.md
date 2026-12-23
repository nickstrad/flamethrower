# Does a node left down have to lose its attempt directory and cgroup? (SOL-1)

Owner: planner. Status: open. Raised by Sol (adversarial lane, finding SOL-1,
`agent_work/adversarial/FINDINGS-sol.md` on branch `sol/adversarial`); filed on this branch
by Sonnet 5.6, strengthen step 5, 2026-12-23.

**Question.** PLAN.md slice 4's oracle says no attempt directory or cgroup is left on any
node, "including the one left down". A dead agent cannot clean up: its VMM dies with it,
and the directory and empty cgroup stay until the node's next start (section 2.4).
`scripts/demo-s4.sh` checks the VMM on every node and the directories and cgroups only on
nodes that stopped cleanly.

**Why it matters.** The demo's `PASS` covers a weaker promise than the slice states.

**What would settle it.** Narrow the oracle to what a dead process can deliver (no VMM, an
empty cgroup; the directory goes at restart), or add an independent cleaner. Then
`demo-s4` gets the matching check. See
[demo-oracles.md](../../docs/knowledge/demo-oracles.md), slice 4.
