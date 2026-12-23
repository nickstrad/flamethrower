# UX work guide review — Fable 5.2 — 2026-12-23

Branch / commits: `docs/ux-work-guide` (Opus's 3aaeb99, 0bf80e1; `main` merged in at 6fa62ca;
the review's fixes in the commit after it). Report:
`/root/runs/flamethrower-2026-12-22/ux-doc-review-report.md`.

## What was done

Reviewed `docs/ux-work-guide.md` against `main` after the follow-up batch and the ARM removal
had landed (the branch was cut before both). Read the CLI (`internal/cli`), the validation
rules (`internal/domain/job.go`) and the limits (`internal/control/service.go`): every
command, flag, default and limit the guide names exists as written. Ran
`agent_work/scripts/ux-walkthrough.sh` on a trial merge and again on the branch; started a
cluster exactly as README's "A cluster by hand" says and typed the guide's worked example
verbatim; ran a one-off probe for the cases the writer could not verify (`logs -f` across a
retry, `guest_crashed`, `output_too_large`, exit 127 and 137, cancel latency, paging).
Verdict PASS. Fixed in the branch, each from an observed run: the kernel-noise wording
(only `reboot: Restarting system` is on every log), the token sentence and a `vm_started`
note in the worked example, the pointer from the user guide into `agent_work/`, and three
rough edges the guide lacked (23–25). No product code changed. No gate run: the change is
documentation and one workbench script; `check-agent-work.sh main` passes.

## Pain points

`agent_work/pain-points/resolved/2026-12-23-readme-status-stale.md` — Opus's pain point,
already fixed on `main` by f0c9cc1; marked resolved and moved. None of my own: the scratch
worktree needed `GOFLAGS=-buildvcs=false`, which
`agent_work/pain-points/2026-12-23-go-vcs-stamp-fails-in-scratch-worktree.md` already records.

## Scripts

Changed `agent_work/scripts/ux-walkthrough.sh` (dropped the `--arch arm64` refusal probe) and
its index line in `agent_work/scripts/README.md` (last-run note). Reused `scripts/lib-demo.sh`
and `agent_work/scripts/kvm-smoke.sh`. The probe for the unverified cases was a one-off and
stays out of the repository; its results are in the report.

## Knowledge

none — the review confirmed facts that `docs/knowledge/operating-flamethrower.md` and
`docs/knowledge/guest-contract.md` already state; what it learned about user-facing friction
went into the guide's rough-edges section.

## Questions

none — the rough edges are product behaviour for Nick to weigh, not open questions.
