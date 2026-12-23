# `flame preflight` prints INFO rows; slice 0's oracle allows pass, fail or PENDING

Owner: planner. Status: open. Raised by Sonnet 5.6, strengthen step 5, 2026-12-23.

**Question.** PLAN.md slice 0: "each row is pass, fail or `PENDING` with its evidence".
`flame preflight` also emits `INFO` rows (`host`, `firecracker version`), which the verdict
ignores (`internal/preflight/preflight.go`). `demo-s0` accepts them and says so.

**Why it matters.** Little: they carry facts, not checks. But the text and the product
differ.

**What would settle it.** A line in PLAN.md allowing informational rows, or folding the two
into the evidence of other rows.
