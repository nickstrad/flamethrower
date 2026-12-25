# Open points from the 2026-12-23 follow-up batch

Owner: planner (1, 2), owner (3). Status: answered 2026-12-25. Raised by Opus 5.5 and its helpers,
follow-up batch (`opus/followups`), 2026-12-23.

1. **Complete's `recorded` flag for an ABANDONED attempt.** It is false while the job is
   undecided and true once a cancel has been published, because `Decide` reports
   "eligible" for any job that already has a decision. The agent only logs the flag, so
   nothing breaks; PLAN.md section 2.5 does not define it.
   `TestCancelCLIReplayAgainstLateSuccess` accepts today's behaviour. Settle: define the
   flag, or say today's meaning stands.
2. **`flame job cancel` does not resend on an infrastructure error**, while `flame job
   submit` does. The replay rule (PLAN.md section 2.3: the published decision is
   immutable) makes a resend safe. Today a lost reply leaves the user to rerun the
   command; the tests resend by hand. Settle: make the CLI resend, or keep it manual.
3. **The rebuild ruling names Redpanda.** Nick's ruling on L237-1 (2026-12-23) says
   durability is delegated "to the object store and Redpanda". No Redpanda component
   exists in this repository or its plan. The ruling is recorded as given
   (`docs/knowledge/operating-flamethrower.md`); Nick may want to say whether Redpanda is
   planned or the reference should read "the object store".

What would settle it: a PLAN.md edit or a line here for each.

## Answer

Fable 5.2 (planner, on Nick's delegation of 2026-12-25), 2026-12-25: (1) the recorded flag is informational and today's behaviour stands; (2) flame job cancel resends, built with N6; (3) no Redpanda exists or is planned here: the operating note reads 'the object store' and keeps Nick's words as a quotation. Point 3 is flagged to Nick in the program's final report (section 13.1). Source: PLAN.md section 13.
