# Is losing a late success at a drain deadline acceptable for good, or only for now?

Who can settle it: `owner` (Nick). Status: open. The behaviour below is what the branch
`fable/drain-deadline` ships and documents as accepted; this file asks for that to be
confirmed or replaced. Nothing waits on the answer.
Raised by: Fable 5.2, repair round of the drain-deadline fix, 2026-12-25 UTC, from Astra's
review of the same day (finding 1, with a reproduction against the real Service and
Postgres: `/root/runs/flamethrower-drain-retry-2026-12-24/review-evidence/lease-probe.go`).

The question: `flamed` reads an attempt's `outcome.json` once on the loss path, when it
declares the attempt `LOST`, and after that only at `Complete` (PLAN.md section 2.3,
"When the outcome is read"). An attempt can be declared `LOST` and settled before its
outcome lands while its node is alive: its own lease runs out, or the session is expired,
evicted or superseded. From then on the agent's `Complete` is the only thing that can
make that success count (D11). The drain-deadline fix ends an unanswered `Complete` at
the drain deadline and at the exit after a fence. In this ordering the finished output
then goes unused: the job stays charged once, runs again, and a replacement can fail
where the lost attempt had succeeded. The same loss already existed when the agent died
before `Complete` or the retry ran out of its 52 calls; the fix adds the drain deadline
and the fence exit to the ways it can happen.

Why it matters: D11 says "never throw away finished work". The plan now says in section
2.3 that D11 is an opportunity and not a guarantee, on the strength of the build brief
("a drain must not be held past its deadline") and the review ("the evidence does not
call for extending the retry past the deadline"). That is a reading of D11 the owner has
not signed.

What would settle it: Nick's word that the tradeoff stands, or a plan item for a way to
read a settled `LOST` attempt's outcome again without the agent (for example: the reaper
re-reads settled `LOST` attempts of undecided jobs for a bounded time after they were
lost; or the agent leaves a durable note that a later start replays). Neither is built
and neither belongs in this fix.
