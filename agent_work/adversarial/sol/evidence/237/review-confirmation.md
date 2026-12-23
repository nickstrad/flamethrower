**Verdict: NITS.** All three blocking gaps are fixed, and so are the smaller repairs you listed. I found no remaining false oracle or material overclaim, and no product defect is claimed.

I only read code, diffs and committed logs, and ran no tests or mutations. `git diff origin/main -- internal cmd` is empty. Paths below are under `agent_work/adversarial/sol/` unless noted.

## The three blocking gaps

1. **s7-pages, fixed.**
   - `control237_test.go.txt:313-318` writes a valid old outcome after the new grant, then requires `unknown_attempt` and no `result.json`.
   - `:325-327` checks the new winner's stored bytes and digest.
   - `replay-s7-pages.log` passes.
2. **s2-store cache, fixed.**
   - `cache237_test.go.txt:111-121` forces an over-cap wait while the pinned entry and both reservations are held.
   - `:152-162` forces an eviction and checks that pinned entries survive.
   - The pin and cap mutation logs both show the oracle rejecting the mutant.
3. **s3-repair, fixed.**
   - `lane237.py:46-47` requires two LOST, unsettled grants and blocked `outcome.json` reads.
   - `:52-54` requires 1 charge and 2 dispatches for each job, unchanged after further reaper ticks.
   - `:58-74` takes the same accepted job through all three crash points and compares the persisted `result.json` bytes after recovery.

## Smaller repairs, all confirmed
- **s7-gc:** the lock reason is asserted in both directions (`lane237.py:94,111`). The exact set of all three disposable kinds is checked (`:96-109`), and the first DELETE comes after the parsed upload expiry (`:131`).
- **s7-damage:** all four audits must fail, with the spec and result row assertions at `lane237.py:264-266`. The restored controls audit clean.
- **s2-submit:** the real binary is held at ADMITTING, the tag moves, resends race, the original reply is lost, and that job gets one grant and execution. The retrieved tar, the independently packed fixture and the result digest match.
- **Expiry and conductor:** the absolute-deadline loop sends duplicate sequence numbers. A nonzero exit is now labelled `FAIL (triage …)`.
- **Revisions:** between `5a10fbf` and `d416533`, the only case-code change is s2-submit (the mutation driver also gained the cache mutants). "Other case code identical" holds.
- **Validation:** the owned integration run reports 8 allowlisted skips, and the standard gate is still disclosed as `PENDING(test-int)`.

## Nits (none blocks closeout)
- **`-race` is not visible in the logs.** `overlay237.sh:19` turns it on only when `SOL237_RACE` is set, and the replay logs don't record it. Neither `run237-all.sh` nor the documented reproduction command sets it. The claim in `FINDINGS-sol.md` therefore rests on how the run was launched, especially for the `d416533` rerun. Adding `SOL237_RACE=1` to the reproduction text would help.
- **Stale revision metadata.** `evidence/237/versions.json` still gives `fixture_sha` as `6f5306e`.
- **Mutation coverage is narrower than the test.** Both cache mutants fail at the first pressure check, so the later eviction leg has no mutation of its own. Reading the code, its assertions are sound.
- **Mutation log provenance.** The cache mutation logs don't record a revision. The pagination log is from `69ae8e7`, before the pages fixture was repaired, though the assertion it trips is still there.
- **Uninformative field.** `charges_stable: "0"` in `s3-repair.json` compares zero with zero during the outage. The real check is the exact counts after recovery.
