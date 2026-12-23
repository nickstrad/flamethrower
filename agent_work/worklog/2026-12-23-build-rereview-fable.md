# Re-review of the build repair round — Fable 5.2 — 2026-12-23

Branch / commits: reviewed `opus/build` at 9a1488b (repair commits 2d1f6e6 … 9a1488b);
this record commit on top; merged to `main`. Report:
`/root/runs/flamethrower-2026-12-22/build-rereview-report.md`.

## What was done

- Verdict PASS. Read the whole repair diff (48 files, +1,639 lines) against findings 1–7.
- `agent_work/scripts/gate.sh main` at 9a1488b: `GATE: PASS` (8 skips, all allowlisted;
  the pinned seed and the SeaweedFS restart contract ran).
- Mutation checks rerun in a separate worktree. Finding 1: with the read-fault branches
  removed from `settleLost` and `Complete`, both regression tests fail. Finding 2: with the
  stop heartbeat removed, the named seed test and the property at seed
  9700381385910583831 fail with `Claim: 0 grants`. Both pass restored.
- `scripts/clean-demo-store.sh`, then `make demo-s3`, `demo-s4`, `demo-s7`: all
  `VERDICT: PASS`; the demo bucket was at 0 bytes after each.
- Not rerun by me: `flame preflight --remote` against a live flamed (its four Go tests
  ran and I read the code), and demos s0, s1, s2, s6, s8.
- Changed in this commit: STATE.md, one wrong Makefile comment (it said `demo-s2` runs
  `test-s3-restart`; only the gate does), and the files named below. No product code.
- No plan invariant changed. The repair's change to the `/v1/blobs/uploads` row of PLAN.md
  section 2.5 is accepted and recorded in the question file.

## Pain points

- `agent_work/pain-points/2026-12-23-empty-agent-cgroups-accumulate.md` (new).

## Scripts

- Reused `agent_work/scripts/gate.sh`, `agent_work/scripts/check-agent-work.sh` and
  `scripts/clean-demo-store.sh`; all three worked as their index lines say. None added:
  the mutation checks were one-off edits in a scratch worktree.

## Knowledge

- none — the re-review confirmed the repair round's entries in
  `docs/knowledge/operating-flamethrower.md` and `agent_work/kb/harness-gotchas.md` and
  found nothing to add to them.

## Questions

- `agent_work/questions/2026-12-23-deferred-review-minors.md` (new): the deferred minors
  and three follow-ups from this pass, which until now were listed only outside the
  repository.
