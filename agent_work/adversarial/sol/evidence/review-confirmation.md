# Confirmation review of Sol's campaign repair (f728a88..b3d6e47)

Reviewer: new Claude Sonnet seat. Static read of the diff, scripts and committed evidence. No tests, VMs, services or signals. The parent's running replay was not read and is not assumed to pass.

## Verdict: NITS

The earlier material nits are addressed in the scripts and targeted evidence, apart from item 1 below. SOL-1 (major, slice 4 oracle) and L5-1 (lead) still stand as classified.

## Open nits

1. **Replay claim is only partly fixed.** `agent_work/adversarial/FINDINGS-sol.md`, SOL-1 reproduction paragraph, still says "Final replay also returns exit 1 ... after recording evidence and verifying restart cleanup". The same file ("its replay/confirmation are pending") and STATE.md say the final replay has not finished.
   - What exists is the first sequential replay (`evidence/replay-first-pass.tsv`, `s4-left-down` VERIFIED_BREAK_SOL_1). Cite that, or cite the final replay once it completes.
   - The first replay's `replay-s4-left-down.log` will be overwritten by `run-all.sh`. It remains in git at b3d6e47.
2. **New preflight assertions have no run evidence.** No repair log covers `s0-preflight`, and no evidence log prints "published SDK default matches both qualified launchers". Statically, the strings it checks exist and the healthy JSON has 5 PASS rows per launcher. The final replay is their first recorded run, so do not count them as run unless it passes.
3. **Minor, at closeout:** `evidence/versions.md` still lists only opus, piaccess2 and labtools as named runs, and `unrelated-runs.json` is the initial audit without Astra. `review-response.md` says so. Update both from the final replay if it records the broader audit.

Known housekeeping, not counted: the committed `__pycache__` file.

## Confirmed

| Earlier item | Evidence |
|---|---|
| SOL-1 first-run citation | Cites `s4-left-down.log` and `left-down-first-observation.json`; job, attempt and schema match the log. |
| Severity / oracle conflict | FINDINGS states the `demo-s4.sh` exclusion and separates the §8 oracle from startup cleanup. |
| Slot reacquisition, PID departure | `local.py` requires one slot fd held by the owned VMM, reacquires that slot with a non-blocking flock, and bounds PID departure at 5 s. `repair-s1-classify.log` passes both launchers. |
| Preflight wrong row / default | `jq -e` requires FAIL on `guest kernel` and `object store`; default compared with both qualification sets (see nit 2). |
| Extraction | Exact count and bytes, empty tree, and typed rejection with no output on a wrong entry count. |
| Service placement, ARM pending | Unit cgroup asserted for the agent and a live VMM; an x86 job succeeds while ARM stays PENDING with no attempts. |
| Stalled endpoint | Held GET with a LEASED attempt, advancing heartbeat sequence and fixed deadline, then release and a fresh job. |
| Telemetry | Status and metrics sampled with a live attempt (1 RUNNING row) and at quiescence. |
| Below-threshold reports | Waits for new heartbeat and claim reports at 207 MiB before asserting no attempt. |
| Confinement | Sampled after the guest console marker. |
| Named-run audit | `host_runs.py` adds Astra and stdout-log identification. |

Product files are unchanged: outside `agent_work/`, e8d35f8..b3d6e47 touches only STATE.md. Coverage remains x86 only, with no Pi, ARM or DST; expired-Release semantics stay with the planner.
