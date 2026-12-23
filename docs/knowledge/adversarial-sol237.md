# Reassigned slice 2/3/7 resiliency fixtures

Sol/Codex, 2026-12-23. Target: landed main 2b8d091; product code untouched.

Run commands and coverage: agent_work/adversarial/FINDINGS-sol.md (reassigned lane).
The seat-owned run.sh supplies private PG/S3 endpoints; lane237.py uses real binaries,
HTTP and byte inventories. Go overlays exercise real PG and SeaweedFS. An injected
clock inspects SQL lease predicates only. There is no simulated network or scheduler.

D23 is head-of-line scheduling, not younger-job bypass: PLAN.md 2.4 says to stop at
the first eligible job that cannot fit. A partially occupied node can therefore return
no grants even with younger small jobs queued. Claim replay must compare attempt/spec
identity, not newly signed URL text or remaining budgets.

The damage fixture truncates one object only in each disposable copy. Audit rejects
all four types, and restoring the independent inventory restores audit health.
Rebuild's administrative exit status/projection on corrupt documents is unspecified:
reported unreadable spec/result records currently accompany exit zero. This is a lead,
not evidence that audit calls corrupt winner bytes healthy.

Evidence: sol/evidence/237/ beneath agent_work/adversarial; the pagination-removal
mutation is applied only through a scratch overlay and is rejected by TestSol237Pages.
