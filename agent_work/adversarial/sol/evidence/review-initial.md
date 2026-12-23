# Review of Sol's campaign artifacts at f728a88

Reviewer: Claude Sonnet 5.6 (cross-family). Static read of scripts, contracts and the committed initial-run evidence. Nothing was run: no fixtures, VMs, services or signals, and no repo edits.

## Verdict: NITS

SOL-1 is real and L5-1 is correctly a lead. No false break was found. Before the report is closed, fix two evidence statements (1, 2) and narrow the coverage wording (3–6).

## SOL-1: supported

- The oracle is explicit at PLAN.md:886-890: no attempt directory or cgroup left on any node, "including the one left down".
- The fixture inventories the paths while the node is still down and restarts it only afterwards (`sol/cluster.py:163-181`).
- Two separate runs show it: `s4-left-down.log` (job ddc4e8c2…, sol_957548aeb5eb) and `s4-left-down-rerun.log` (job 1e32ee80…, sol_975500b7f982).
- **Severity:** Major is defensible under the campaign rubric, since Minor there covers only reporting and diagnostic defects. Practical impact is small: the VMM is gone, the cgroup is empty, and restart sweeps the leftovers. The finding should also say that `scripts/demo-s4.sh:14-15,140` already excludes the left-down node on purpose. This is a known conflict between the PLAN oracle and §2.4, not a newly found runtime failure.

## L5-1: correctly only a lead

`internal/agent/node.go` maps any non-corrupt stage error to `stage_timeout`. PLAN §4.1 row 3 names only budget exhaustion and digest failure, and gives no reason for transient fetch errors. A lead is the conservative call.

## Evidence statements to fix

1. **Wrong artifact cited for the first SOL-1 run.** `FINDINGS-sol.md:27` says job ddc4e8c2… is preserved in `left-down-original.json`. That file holds the rerun (job 1e32ee80…, attempt 01a2a19dcc89…), as do `left-down-first.json`, `left-down.json` and `left-down-sol_975500b7f982.json`. The first run survives only in `s4-left-down.log`.
2. **Unsupported replay claim.** The SOL-1 reproduction paragraph says "Final replay also returns exit 1 …". The same file and STATE.md say the final replay is pending, and the snapshot has no `replay*` evidence. Remove the sentence or cite the parent's replay once it exists. `versions.md` also speaks of "each final replay log".

## False or weak oracles

3. **Slot reacquisition is vacuous** (`sol/local.py`, slot loop). `assert slots` passes if any one of the four slots is free, so a leaked slot would still pass. This run logged "slots available 4", so the observed result holds, but the script does not test the plan's requirement. It should identify the victim's slot, or require all four under the gate.
4. **Reserve thresholds are only partly observed** (`sol/cluster.py:447-461`).
   - Both sides of the raw 128 MiB reserve report `disk_mib=0`, so that boundary cannot be distinguished.
   - At the job threshold, the below side never asserts or records a 207 MiB claim or heartbeat. "No grant within 2.2 s" could pass with a long poll still carrying the earlier value.
   - The above side does show a 208 claim.
5. **Preflight negatives accept any FAIL row** (`sol/preflight.sh`). The committed JSON does show the right rows (`guest kernel`, `object store`), so the result holds but the script would not catch a wrong-row failure.
6. **Smaller gaps:**
   - `TestSolHandoff` checks only that the duplicate Register returns no error, not the session count. The existing register family run alongside it is the only backing.
   - `TestSolLogPrefixDurable` drives `Faulty.CreateIfAbsent` itself, not the agent's uploader. Product retry is covered only by the follower run (the 412 in `follow.json`).
   - `left_down` reads `command_started=false` before the SIGKILL and does not re-read it afterwards, so the barrier is check-then-act.

## Coverage wording that overclaims

"All 13 named cases were exercised" is fine. Several planned variants were not run, and the report should list them. The plan allows "clean" only for completed in-scope cases, so slices 0, 1, 6 and 8 need either these caveats or a partial status.

| Case | Not done |
|---|---|
| s0-preflight | No comparison of the published launcher selection with the qualification rows. |
| s1-drive | Output directory contents are never extracted or compared. |
| s5-placement | Service cgroup is printed, not asserted. No x86 claim is shown happening while the ARM job is pending. |
| s5-endpoints | Only an immediate 503 was tried, not a delayed or stalled object endpoint. Both attempts were already FAILED when "deadline stable" was compared, so attempt-deadline behaviour under outage is untested. |
| s6-follow | Status and metrics were sampled only after quiescence; the plan asks for before and after. |
| s8-reserve | See item 4. |

`unrelated-runs.json` shows `active: []`, but `host_runs.py` looks only at the Opus and lab-tools directories. The concurrent Astra lane (its run files run to about 06:47, during Sol's executions) is not recorded, so the plan's "record unrelated runs alive before the action" was not fully met.

## Safety and boundaries: no problem found

- `git diff e8d35f8 f728a88` outside `agent_work/` touches only STATE.md. Test code and the log tee are applied through Go overlays.
- Signals go to recorded PIDs after a cwd check, plus an exe check in `cluster.py`. No pattern kills.
- No ARM execution and no DST. Each cluster has its own schema and prefix, and the reserve filler is on a private tmpfs.
- The exact-cap trials are sound. They use the real console, an independent MultiWriter tee and a trailing-block barrier, and assert the captured length is exactly cap−1, cap and cap+1.
- The admission refill timing and the no-row/no-spec check before retry match the recorded `admit.json`.
- The follower's 1.2 s hold spans at least two 500 ms polls.
