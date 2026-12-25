# Completeness program: rulings and plan — Fable 5.2 (orchestrator) — 2026-12-25

Branch / commits: `main`, the commit that adds PLAN.md section 13.

## What was done

Nick commissioned the completeness survey's items and delegated the open planner
questions. Ruled on all of them and recorded the rulings as PLAN.md section 13 (D27–D41),
with I14 amended and D22 marked amended: drain of a lost node, release after expiry, lock
order, error kind `auth`, failure reasons, the node's own Firecracker install, jailer on by
default, tokens required, versions, the two control-plane layouts, the N1 host split, job
expiry, online GC, failed results naming their final attempt. Five question files moved to
`answered/`. STATE.md now carries the chunk table, the seat rule (Astra reviews
Fable-built chunks) and how to resume. Probed nickstradlab read-only over SSH: x86_64
(AMD-V), `/dev/kvm` is `root:kvm 0660`, the login user is not in `kvm` and has no
passwordless sudo, Docker and a lingering user systemd are available. No code changed; no
gate run (documents only; `check-agent-work.sh` run by hand).

## Pain points

none — a documents-only planning pass; nothing fought back.

## Scripts

none — no command sequence was run twice; the builder and reviewer launchers live in the
run directory, outside the repository, because they are specific to this run.

## Knowledge

none — the rulings are plan text (PLAN.md section 13), not working knowledge; the
nickstradlab facts are in PLAN.md D40 and STATE.md.

## Questions

none new. Answered and moved: `agent_work/questions/answered/2026-12-23-drain-of-lost-node.md`,
`agent_work/questions/answered/2026-12-23-release-after-lease-expiry.md`,
`agent_work/questions/answered/2026-12-23-preflight-info-rows.md`,
`agent_work/questions/answered/2026-12-23-demo-s4-upload-kill.md`,
`agent_work/questions/answered/2026-12-23-followups-open-points.md`.
