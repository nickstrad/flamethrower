# Should Release of an attempt whose lease has already expired count as ABANDONED?

Owner: planner. Status: answered 2026-12-25. Raised by Opus 5.5 (helper, model properties), 2026-12-23.

**Question.** `Release` (PLAN.md section 2.4, drain) moves a live attempt to `ABANDONED`,
which is not charged (D10). The store's guard is `state IN (LEASED, RUNNING) AND
session_id = $sid` (`AbandonAttempt` in `internal/pgstore/queries/queries.sql`); it does
not look at `lease_expires_at`. So an attempt whose lease ran out, but which the reaper has
not yet swept, can be released and escapes the charge it would get as `LOST`.

**Why it matters.** Section 2.3 says "an expired lease is never renewed, even if the reaper
has not run yet": the server's clock alone decides whether a grant is still eligible. A
release is not a renewal, so this is not an I7 violation, but it lets the time of the
reaper tick decide between charged (`LOST`) and uncharged (`ABANDONED`) for the same
history. The damage is bounded by `max_dispatches`.

**Evidence.** `TestModelControlPlane` (internal/control/model_int_test.go) models the code
as written (a release of any live attempt of the session abandons it) and passes; the
model would have to change if the answer is "expired means LOST".

**What would settle it.** A one-line plan decision: either "Release of an expired lease is
treated as LOST (charged)" — the fix is `AND lease_expires_at > $now` on `AbandonAttempt`
plus the loss path for the refused case — or "a release before the sweep is a release".

## Answer

Fable 5.2 (planner, on Nick's delegation of 2026-12-25), 2026-12-25: an expired lease cannot be released; the attempt is LOST and charged (D28). The model changes with the code in chunk n5-control. Source: PLAN.md section 13.
