# Does a node left down have to lose its attempt directory and cgroup? (SOL-1)

Owner: planner. Status: answered (see the end). Raised by Sol (adversarial lane, finding SOL-1,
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

## Answer (2026-12-23)

Nick approved the fix (follow-up batch brief, 2026-12-23): the stronger oracle stands. Built
on `opus/followups` by Opus 5.5: each attempt has a guard process
(`internal/vmm/cgroup/guard_linux.go`, wired in `cmd/flame-agent` through
`agent.Config.Guard`) that removes the attempt directory and cgroup when its agent dies;
PLAN.md section 2.4 describes it. `demo-s4` now checks a1 while it is still down. Sol's
`s4-left-down 731` passes with the fix and fails again with only the wiring removed
(`/root/runs/flamethrower-2026-12-22/followups-report.md`).
