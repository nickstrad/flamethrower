# n5-agent — Opus 5.5 — 2026-12-25

Branch / commits: `completeness/n5-agent`, from 82296c3 (local `main`); the commits are
listed by `git log main..completeness/n5-agent`.

## What was done

- D32 reasons: `stage_failed` / `collect_failed` for a step that fails before its budget,
  `stage_timeout` / `collect_timeout` only when the budget ran out (read from the budget
  context's cause), `artifact_conflict` after a 412 whose HEAD shows a different size.
  Domain constants, `Classify` rows, telemetry labels (`control/snapshot.go`), the UX
  guide and PLAN.md section 4.1 row 3.
- The HEAD needs a URL: `Uploads` signs a HEAD beside each create-if-absent PUT
  (`objstore.Store.PresignHead` on S3, the fake, `Faulty`, `ForControl`; `SignedDTO.head`,
  additive; `agent.Transfer.Head`). Contract case `SignedHead` passes on the fake and on
  SeaweedFS. This touched `internal/control` and `internal/httpapi` beyond a reason
  string: the brief's item 2 cannot be built without it (see the report).
- The `invalid` flag (D32): `guestio.WriteDrive` commits `FlagInvalid` with no payload for
  a tree that breaks a tar rule or limit and returns `ErrOutputRejected`; flame-init prints
  the cause; the agent classifies `output_invalid`. The ruling's claim (an old reader
  rejects the unknown flag as `output_invalid`) is true: base's
  `TestDecodeRecordExamples/unknown_flag` pinned bit 2 as `ErrBadRecord`, and on a real VM
  the base `flame run-local` with the new image reads `FAILED output_invalid`, the new one
  with the base image `FAILED guest_crashed`. No question filed.
- Disk gate: `Node.free` subtracts every held attempt's reservation from the free disk
  past the reserve; the claim loop sends nothing while it is zero. `Config.DiskFree`
  injects the reading. probe-s8's under-reserve window now requires zero claims.
- Session file before Register, naming the new session and up to three earlier
  candidates; a restart tries each as `supersedes` while answered `node_busy`. flamed
  already ignores `supersedes` with no live session (`pgstore/membership.go` Register,
  `if n.SessionID != nil`): no control change. The agent property's bound for
  `agent.after_register` went from the session TTL to `tick`; demo-s3 dropped its 13 s
  wait and requires re-registration within 5 s.
- cobra v1.0.0 → v1.10.2, default `completion` command off; `cli-diff.sh` shows the help
  and error surface identical except cobra's hidden `__complete` directive.
- Witnesses, each failing on the base (outputs under
  `/root/runs/flamethrower-completeness-build-2026-12-25/n5-agent-evidence/`): six in
  `reasons_test.go`, two in `diskgate_test.go`, the `after_register` restart in
  `sessionfile_test.go`, the scripted `output_link` contract case, and demo-s1's
  `output_link` row on a real VM (`guest_crashed` on the base image).
- Mutations: the new drive property (`TestWriteDriveCommitsInvalidForABadTree`) fails
  when `WriteDrive` stops committing the invalid record (it is the base behaviour: the
  witness run is that mutation). The tightened agent-property bound is held by the unit
  witness rather than a separate mutation run of the property (about 100 s a run).

## Pain points

- `agent_work/pain-points/resolved/2026-12-25-merge-markers-in-kb-index.md` — conflict
  markers left in the kb index by the ci merge; fixed here.
- Reused, not new: `2026-12-23-go-vcs-stamp-fails-in-scratch-worktree.md` bit again in the
  witness worktree (`-buildvcs=false`).
- Extended `2026-12-23-shared-seaweedfs-recreated-mid-test.md`: demo-s5 in the demo set
  failed at `compose up` after another worktree recreated the shared SeaweedFS; rerun
  under the gate lock passed.

## Scripts

- Added `agent_work/scripts/cli-diff.sh` (two `flame` binaries, same argument lists, diff
  of output and exit status), used for the cobra check.
- Reused: `gate.sh`, `check-agent-work.sh`, `check-diagrams.py`, `check-imports.sh`,
  `run-demos.sh` (index "last run" notes updated; demo-s5 rerun under the gate lock).

## Knowledge

- `docs/knowledge/guest-contract.md`: the invalid flag, the console line, mixed-version
  safety, what pushing a rebuilt image means for a cluster.
- `docs/knowledge/demo-oracles.md`: demo-s1's `output_link` row, demo-s3's tightened
  session-file check, probe-s8's no-claim window.
- `docs/knowledge/operating-flamethrower.md`: the two register crash points now.
- `agent_work/kb/agent-property.md`: the tightened bound and what `failGet` / `losePut`
  reach since D32; `agent_work/kb/README.md`: conflict markers removed.

## Questions

none — the two claims the brief asked to check (old readers reject the new flag;
Register ignores a `supersedes` naming no live session) are both true, with the evidence
above. `agent_work/questions/2026-12-23-deferred-review-minors.md`: items 6, 7, 8 and 10
and the two D32 lines of part B struck.

## Diagrams

`docs/diagram/agent-components.md` (arrows 6 and 7, the Session row),
`docs/diagram/containers.md` (arrows 7 and 9), `docs/diagram/flamed-components.md`
(arrow 9), `docs/diagram/commit-rule.md` (arrow 1): the HEAD after a 412, `PresignHead`,
the session file written before Register. No box or arrow was added or moved: the HEAD
travels the existing agent → object store route.

## Model changes

`internal/control/model_disrupt_int_test.go` lists `objstore.OpPresignHead` among the
operations no modelled call makes (the drift guard requires every `objstore.Op` to be
accounted for). It follows PLAN.md section 2.3's object-store table, row "Create outcome,
output, log segment (agent)": the HEAD is the agent's, through a URL `Uploads` signs, and
`Uploads` is not a modelled call.
