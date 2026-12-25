# A queued stop report is dropped when the agent shuts down or its session ends first

Asked by: Fable 5.2, completeness chunk n5-flake, 2026-12-25 UTC.
Who can settle it: planner (it touches PLAN.md section 2.4; an owner question only if the
label is wanted in a report or a metric).
Status: open. Nothing waits on it.

**What happens.** When the agent stops an attempt itself (self-fence, a stop request, a
runner failure, a collect budget that ran out) it puts the reason in `n.stopped`
(`reportStoppedReason`, `internal/agent/node.go`) and the next heartbeat carries it, up to
one heartbeat interval (2 s) later. If the session ends before that heartbeat, the report
is never sent and flamed records the attempt under the reason the session ended with:

| What ends the session first | Recorded reason | Seen |
|---|---|---|
| evict | `evicted` | forced on the base: `n5-flake-evidence/base-forced-evict/run-1.log`, the `DIAG` lines |
| takeover | `superseded` | witness on the base: `n5-flake-evidence/witness-collect-base/run-1.log` |
| kill -9, or a crash while registering | `superseded` | same log |
| SIGTERM, or `flame node drain` heard on an earlier beat | `deregistered` | read from the code, not run: `Run` goes from `drain` to `Deregister` with no heartbeat between, and `Deregister` loses every live attempt of the session |

(The evidence directory is `/root/runs/flamethrower-completeness-build-2026-12-25/n5-flake-evidence/`.)

**What it does not change.** The attempt is `LOST` in every row and goes through the same
loss path (`settleLost`: read the outcome, charge if the command started, return the job
to `PENDING` or decide it). No job is lost, none is charged differently. PLAN.md section
2.4 already says stop reports ride the heartbeat and that an attempt whose session ends
takes the loss path, so nothing here breaks the plan. This is why chunk n5-flake fixed the
test (the scenario now waits for the heartbeat) and left the agent alone.

**What is lost.** The label. `stopped:collect_timeout`, `stopped:self_fenced` and
`stopped:runner_failed` say what the node did; `deregistered` and `evicted` say only that
the session ended. An operator reading `flame job get` after a node shutdown cannot tell
that an upload had timed out a second earlier.

**What would settle it.** A ruling on whether the label matters enough to send it. The
first three rows cannot be fixed from the agent (the session is gone or the process is
dead). The fourth can: one last heartbeat before `Deregister` when `n.stopped` is not
empty. That edit sits next to the drain path the `fable/drain-deadline` chain is changing,
so it should wait for that chain to land. Related: D32 (chunk `n5-agent`, landed
2026-12-25) narrowed `collect_timeout` to "the budget ran out" and added `collect_failed`;
both are still stop reports (`runGrant`, `internal/agent/node.go`), so this question
applies to both.
