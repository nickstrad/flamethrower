# Backlog fixture correction — Codex fresh unit — 2026-12-23

Branch / commits: sol/backlog237; parent base 69ae8e7.

## What was done

Corrected backlog() in the reassigned lane driver to follow PLAN.md D23: an older
eligible job that cannot fit the remaining slot blocks younger small jobs. The
fixture loses the original occupied grant reply, then compares replay identity and
spec across changed capacity reports. It records call and persistence observations,
checks reservation totals, releases without charges, and leaves the real two-slot
agent to drain the eligible backlog before the computed wall-clock bound. Measured
fixture startup contributes to the bound before submissions start.
Python compilation and git diff --check pass. No runtime case or VM was launched;
the parent will run the corrected driver after cherry-pick. No product code changed.

## Pain points

none — the parent had already recorded the DTO/oracle failures; this fresh unit
corrected the settled D23 expectation directly without new tooling trouble.

## Scripts

Updated only backlog() in agent_work/adversarial/sol/lane237.py; reused its existing
Cluster and Proxy. Runtime validation remains pending in the parent lane clone.

## Knowledge

none — D23 is already the durable contract in PLAN.md and the control-plane working
notes; this correction adds no new product or environment claim.

## Questions

none — no plan decision changed; expired-Release semantics remain with the planner.
