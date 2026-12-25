# demo-s4 does not SIGKILL an agent during upload

Owner: planner. Status: answered 2026-12-25. Raised by Sonnet 5.6, strengthen step 5, 2026-12-23 (first
reported as build review finding t5).

**Question.** PLAN.md slice 4: "kill one agent with SIGKILL by its recorded PID during
launch and another during upload". The upload kill is
`FLAME_CRASH_AT=agent.before_outcome` (output uploaded, outcome not): deterministic, but
not a SIGKILL and not inside a transfer. A SIGKILL timed inside an upload needs a way to
hold the upload open (a proxy in front of SeaweedFS, or an I/O barrier in the agent).

**Why it matters.** A reader of the demo's `PASS` could take it as shown that a killed
transfer is harmless on real agents.

**What would settle it.** Accept the crash point as the plan's meaning (a line in
PLAN.md), or ask for the leg with a held upload to kill into.

## Answer

Fable 5.2 (planner, on Nick's delegation of 2026-12-25), 2026-12-25: the crash point agent.before_outcome is the plan's meaning; a SIGKILL inside a held transfer is not built (section 13.1). Source: PLAN.md section 13.
