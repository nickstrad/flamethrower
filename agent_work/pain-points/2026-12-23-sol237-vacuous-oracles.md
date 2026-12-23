# Green resiliency fixtures can omit the condition they claim to test

Reporter: Sol/Codex, 2026-12-23.
Area: reassigned property-case oracles

The first independent Sonnet review returned fixture FAIL, not a product finding.
Three green checks lacked pressure: stale Complete had no valid outcome and accepted
any error; cache entries all fit exactly with no eviction attempt; loss charging was
compared only while both counts were zero under unavailable reads.

The repair supplies a valid stale outcome and requires unknown_attempt/no result;
tries an extra acquisition while all bytes are pinned/reserved and forces eviction
after one release; and requires two LOST/unsettled grants, observed blocked reads,
then exactly one charge/two dispatches per recovered job after repeated ticks.

Evidence: agent_work/adversarial/sol/evidence/237/review-initial.md, repaired replay
at 5a10fbf, cache pin/cap mutation detections. Initial affected PASS claims were
withdrawn and superseded; no product defect was inferred. Fresh confirmation remains
the independent gate for these strengthened fixtures.
