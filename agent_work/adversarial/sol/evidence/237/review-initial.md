**Verdict: FAIL.** Three oracles for named variants would pass even if the behaviour they claim to test were broken. All three are fixture defects with small repairs. I found no product defect.

`diff origin/main (2b8d091) -- internal cmd` is empty. I ran no tests or services; this comes from reading the code and logs. All paths below are under `agent_work/adversarial/sol/` unless noted.

## Blocking

**1. s7-pages: the old-`Complete` refusal is vacuous** (`control237_test.go.txt:270`, `:301-303`)
- The `stale` attempt never gets an outcome, so `Complete` fails even if rebuild wrongly kept that attempt (`no_outcome`).
- Any error is accepted, including an infrastructure error.
- **Repair:**
  - After the new grant, call `e2.writeOutcome(..., unfinished, stale, n, true)`.
  - Require `codeOf(err) == "unknown_attempt"`, with no `result.json` yet.
  - After the new attempt completes, check that the result's winner and output digest belong to `gs[0]`.

**2. s2-store cache: pin survival and the cap are never put under pressure** (`cache237_test.go.txt:69-137`)
- The sizes are 16 + 40 + 40 against a cap of 96, so everything fits exactly.
- `evict` returns at once when the request fits (`internal/agent/cache.go:189`), so no eviction is ever considered.
- A cache that ignored pins would pass, and so would one with no cap.
- **Repair:**
  - While the two fills are held, `Acquire` another 16-byte blob with a short deadline. It must fail, with `used` still 96.
  - After the retry, release one 40-byte blob and fetch a new one. The released blob must be evicted and the pinned 16 bytes must survive.

**3. s3-repair: a double charge would pass** (`lane237.py:46`, `:68`)
- The "charges stable" check compares 0 with 0. The recorded `charges_stable` is `"0"` in both the initial and replay JSON.
- After recovery, the only bound is `charged <= max_attempts` (3), so charging one loss twice passes.
- Nothing shows that the attempts reached `LOST`, or that the reaper hit a blocked outcome read.
- **Repair:**
  - During the outage, require both attempts to be `LOST` and unsettled.
  - Count the blocked `outcome.json` GETs in the proxy and require at least one.
  - After success, require `charged == 1` and `dispatched == 2` for both `a` and `b`, and check again after a few more reaper ticks.

## Non-blocking gaps (repair or disclose)

- **s7-gc deletion set** (`lane237.py:88`): the only disposable key is one orphan blob. Losing-attempt and old-epoch files are never exercised (the dry run shows 0 of each). Add one losing-attempt file under a terminal job.
- **s7-gc refusals** (`lane237.py:86`, `:100`): any nonzero exit counts as exclusion. Assert the maintenance-lock message.
- **s7-damage** (`lane237.py:230-231`):
  - Audit failure is asserted only for output and outcome, yet `FINDINGS-sol.md` says all four fail. The logs do show that, but the driver doesn't enforce it.
  - "Not accepted as validated" is not asserted either. Require no row for a damaged spec and `PENDING` for a damaged result.
- **s2-submit** (`lane237.py:129-137`): the reply is dropped after confirmation, so both resends take the already-accepted path (`internal/control/service.go:273`). The plan's `ADMITTING`-window barrier is not used. Disclose this.
- **s3-repair result immutability** (`lane237.py:65-66`): read `result.json` after the `decide.after_result` crash and compare it byte for byte after restart.

## Nits

- `run237-all.sh:19` labels any nonzero exit "NOT REACHED (fixture failure)", which would mislabel a real oracle violation. Use `FAIL (triage)`.
- The s3-backlog bound is over 4,000 s, so `elapsed < bound` can hardly fail. The 90 s per-job waits are the effective limit.
- The absolute-deadline leg of s3-expiry sends no duplicate seq, although the plan mentions it.

## What holds up

- **Oracles:** s2-decide, the s3-expiry boundaries, the store restart and call deadline, the s3-backlog replay and D23 blocking, and the s7 pagination mutation are sound for their stated scope.
- **Invalid trials:** none is counted as a product finding.
- **Damage case:** L237-1 is correctly kept as a lead.
- **Gate:** it is correctly reported as `PENDING (test-int)`, not a full pass. The new overlays were also not run with `-race`, and the reassigned findings don't claim they were.

## Replay evidence

When I last read it, the parent's replay at `6f5306e` showed **6 of 9 PASS**: s3-repair, s3-expiry, s7-gc, s7-pages, s2-decide and s2-store. s2-submit, s3-backlog and s7-damage had no row yet, and there was no exit file.

The replayed `s7-gc.json` has the expiry and delete timestamps that the committed initial copy lacks; the first delete came about 2.2 s after expiry. The "final replay pending" wording is unfinished documentation, not a defect.

The PASS rows for s3-repair, s7-pages and s2-store come from the weak oracles above. After the repairs, rerun those three, or the whole lane if you want a single-revision claim.
