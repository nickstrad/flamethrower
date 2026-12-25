# n5-control repair (Astra's review of rulings D27 to D31) — Fable 5.2 — 2026-12-25

Branch / commits: `completeness/n5-control`; the merge of `main` (cc396b6), then the
repair commits that follow it, the last of which adds this file. Review:
`/root/runs/flamethrower-completeness-build-2026-12-25/n5-control-review.md`.

## What was done

- Merged `main` (chunks `ci` and `n5-agent` had landed). Two conflicts, both in
  `agent_work/` text; both chunks' lines kept.
- Finding 1: `pgstore.Store.tx` begins every transaction at READ COMMITTED by name; the
  three single-statement writes that ran on the pool (`InsertMeta`, `PruneEvents`,
  `CapEvents`) go through it too. `TestHeartbeatQueuesBehindTheJobLock_D29` runs its six
  interleavings with the store's connections defaulting to READ COMMITTED and to
  REPEATABLE READ. Nothing retries.
- Finding 2: `Store.SettleFailure` returns a `Settlement`; its `EndedAs` is what the
  transaction settled the attempt as, under the job and attempt locks, and it is what
  `Complete` and the loss path count.
- Finding 3: migration 3, `attempts.late_failure_noted`, is the replay marker of a late
  failure report. The reason text is no longer searched.
- Finding 4: the watching `flame top` returns an authentication error on the first
  response; other errors are still drawn and asked again.
- Finding 5 (settled by the planner): `/v1/status` keeps `nodes_truncated`, `GET /v1/gc`
  keeps `truncated`; PLAN.md section 13.1 says exactly that, and both flags are asserted
  on the wire as plain JSON at the bound and one above it.
- Finding 6 (a ruling that arrived with the review): a node that vanishes while
  `DRAINING` returns `DRAINING`, by both doors (the reaper ended the session; a restart
  superseded it first).
- Finding 7: the operator guide names `bytes`, and says the reported exit code of a late
  failure is in `flame job get --json`, not in the table.
- Tests first: every new test was run on the merge commit before any product edit and
  failed there (finding 5's assertions pass there, as the planner's answer expects). An
  existing test, `TestDelayedClaimAfterTakeover`, encoded the old answer to finding 6 (a
  takeover of a drained node was granted work) and was changed to the ruling.
- The gate, the demo and the mutation runs are on the final commit and are in the
  repair report
  (`/root/runs/flamethrower-completeness-build-2026-12-25/n5-control-repair-report.md`).

## Model changes

The model now encodes PLAN.md section 2.4 as amended for D27 ("a drain outlives the
session it was asked of"), edited in the same commit as the code.

- `internal/control/model_int_test.go`: the model's reaper sets `drainRequested` when
  the node whose session it ends was `DRAINING`; `doRegister` starts the session
  `DRAINING` (fresh deadline, checked) when it supersedes a `DRAINING` session. New
  action `drain-vanish` (weight 2): drain a node, then either advance to its session TTL
  and reap (sometimes evict) and register it again, or supersede its session; then claim
  with the returned session. `makeBusy` no longer revives a draining node by taking its
  session over, which the ruling forbids: it deregisters the draining session and
  registers again. `deregister` became `doDeregister(sid, step)` for that.
- `model_coverage_int_test.go`: two new required events, "reaper: a DRAINING node
  vanished, its drain is kept" and "register: a takeover of a DRAINING session stays
  DRAINING". `TestModelControlPlane` goes from 38/38 to 40/40; nothing was removed.
- `TestModelControlPlane_Disruptions` keeps its 15 required events (operations, fault
  modes and crash points; the repair adds none). It reaches both new events too.
- `model_disrupt_int_test.go`, a generator weight only: a Complete's crash-point draw
  lists `complete.after_charge` three times in five (`completePts`). It was the thinnest
  required event of that profile (0 to 7 a run) and one gate run of this round drew none
  and failed 14/15; after the change three runs reached it 5, 8 and 5 times. No oracle
  changed.
- `internal/agentprop`: not changed, 16 required events as before. The agent's side of
  both doors is the path `drain-lost` already forces: a session that starts `DRAINING`,
  heard on the first heartbeat. What changed is which sessions `flamed` starts that way.

## Pain points

- `agent_work/pain-points/2026-12-25-host-overload-fires-statement-timeout.md` (new): a
  load average of 161 from another project's build made the disruptions property fail
  with a statement timeout that rapid could not reproduce.

## Scripts

- `agent_work/scripts/model-mutations.sh`: five mutations added, one per fix that has
  one (`tx-default-isolation`, `complete-counts-stale-read`, `late-failure-noted-twice`,
  `drain-dropped-at-vanish`, `takeover-ends-drain`); index line and last-run note updated
  in `agent_work/scripts/README.md`.
- Reused: `agent_work/scripts/gate.sh`, `agent_work/scripts/run-demos.sh`,
  `agent_work/scripts/check-agent-work.sh`, `agent_work/scripts/check-diagrams.py`.

## Knowledge

- `agent_work/kb/control-model-properties.md`: a section on the repair (the drain that
  outlives its session in the model, `makeBusy`, counting what the settling transaction
  found, the isolation leg and the `%20` in its URL, the marker column, and the thin
  margin of the `complete.after_charge` crash point).
- `agent_work/kb/agent-property.md`: merged with `n5-agent`'s notes.
- `docs/knowledge/operating-flamethrower.md`: the drain across a vanish or a restart,
  where a late failure's exit code is shown, `bytes`, why the two flags differ.
- PLAN.md sections 2.2, 2.4, 2.5, 3.2 and 13.1 (D27's row and the bounded-lists line);
  `CODING-APPROACH.md` (transactions name their isolation level); `README.md`;
  `docs/ux-work-guide.md`.

## Questions

- `agent_work/questions/answered/2026-12-25-draining-node-that-vanishes.md`: answered by
  the planner (Fable 5.2, 2026-12-25) and moved from the open list; `QUESTIONS.md`
  updated.
- none new.

## Diagrams

none — no process, store, route, trust boundary or package responsibility moved. The
repair changes what two routes' callers may rely on (`drain` across a vanish, the
watching `flame top` on a 401) and adds a column to a table the diagrams draw as one
store; `docs/diagram/` cites no symbol that was renamed (`check-diagrams.py` passes).
