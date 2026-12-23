# Sol lane: property-breaking and resiliency

Seat: Sol. Date: 2026-12-23. Base: e8d35f8. Campaign plan: `/root/runs/flamethrower-2026-12-22/adv-plan.md`.

## Pain points

- `agent_work/pain-points/resolved/2026-12-23-sol-fixture-cwd.md`: first launcher-death fixture assumed an attempt cwd; corrected to include the owned clone.
- `agent_work/pain-points/resolved/2026-12-23-sol-overlay-extension.md`: overlay sources use `.go.txt` to avoid normal package discovery.

## Scripts

- Added the selectable executor `agent_work/adversarial/sol/run.sh`, pure package overlays, and real-process `local.py` / `cluster.py` fixtures. Evidence is in the adjacent evidence directory; all product code stays unchanged.
- Reused `agent_work/scripts/check-imports.sh` as the slice 0 control and `agent_work/scripts/check-agent-work.sh` for closeout.

## Knowledge

- Findings and exact coverage live in `agent_work/adversarial/FINDINGS-sol.md`. No VM-wide durable knowledge added: the observations concern this product and fixture assumptions.

## Questions

- The expired-Release ABANDONED/LOST question remains the planner's existing decision. No claim in this lane resolves it.

The later slices add the real-service advertised endpoint outage, exact raw-console cap/outcome fixtures, follower retry isolation, burst/refill admission and private-tmpfs reserve tests for both jailed launchers. Additional pain points: `agent_work/pain-points/resolved/2026-12-23-sol-follow-oracles.md` and `agent_work/pain-points/resolved/2026-12-23-sol-console-boundary.md`. The scripts freeze cluster source into scratch before launch. Named-run completion receipts and runtime versions are retained with evidence. The completed first pass has SOL-1 and diagnostic lead L5-1; final replay and independent review are the remaining checkpoint.

Independent Sonnet review at f728a88 returned NITS. The one repair round strengthens exact slot reacquisition and bounded PID departure, records confinement after a guest marker, adds the requested extraction, cgroup, stalled-endpoint, live telemetry and fresh-threshold observations, and fixes the first-observation artifact citation. `agent_work/pain-points/resolved/2026-12-23-sol-observation-barriers.md` records the replay fixture races. All targeted repair checks passed. Fresh full replay and confirmation review follow.

Final replay at b3d6e47 completed all 13 named cases: twelve PASS and SOL-1 as the expected falsified property. No unexpected failure. The four overlay packages passed -race. Fresh confirmation returned NITS limited to closeout evidence/wording, now resolved by the final replay and audit. No product changes or merge. Owned private services/volumes and recorded scratch fixtures are removed; reports/reproductions remain in git.
