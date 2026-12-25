# An unanswered Complete can hold the re-register after an `expired` fence for minutes

Reporter: Fable 5.2, drain-deadline fix (`fable/drain-deadline`), 2026-12-25 UTC.
Area: code

What happened: read from the code while fixing the drain (not forced in a test).
`Node.onFenced` (`internal/agent/node.go`), on an `expired` or `unknown_session` fence,
kills the VMs, then calls `n.wg.Wait()` before `register`. It runs on the heartbeat
goroutine. An attempt whose outcome is uploaded and whose Complete keeps failing
retryably stays in `completeAttempt` for up to 52 calls and 51 backoff sleeps (about five minutes),
and nothing abandons it there: the drain-deadline fix ends the retry only at a drain
deadline or at the exit after a fence. Until the retry ends the agent sends no heartbeat
and has no session, so the node stays `LOST` and takes no work. The likely case is
narrow (flamed answers the heartbeat with a fence, so it is reachable, and Complete then
gets its answer on the next try), but a flamed that fences and then drops Complete calls
(a store fault under `readOutcome` is retryable) would do it. The agent property's evict
and supersede bounds allow `2*maxBackoff` for this wait.
Cost: none to this unit; recorded so it is not rediscovered.
Workaround: none needed today.
Fix wanted: a planner's word on what the re-register should wait for. Options: register
at once and let the old session's Complete go on beside the new session (Complete is by
attempt ID and is not fenced by session), or bound the wait. Left alone here: the brief
kept this unit to the drain and the shutdown.
