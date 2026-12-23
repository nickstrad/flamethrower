# STATE — Flamethrower

**Goal.** A control plane that sends work to a cluster of Firecracker microVMs, with nodes
joining and leaving, object storage as the durable record and Postgres for live and cached
data. Spec and plan: [PLAN.md](PLAN.md). Standards: [CODING-APPROACH.md](CODING-APPROACH.md).
Agent rules: [AGENTS.md](AGENTS.md).

**Status (2026-12-23).** Planning. Plan v1 written by Fable; waiting for Astra's critique.
No product code exists.

## Done

- Plan v1, coding approach, agent files and `agent_work/` scaffolding (first commits on
  `main`; see `git log`).
- vm-1 reality check: KVM usable, Firecracker v1.17.0 boots a microVM
  (`agent_work/scripts/kvm-smoke.sh`, `VERDICT: PASS`, 2026-12-23).

## In progress

- Critique round. Process (Nick's ruling): Fable wrote the plan → Astra (Codex) critiques
  → Fable revises, accepting or rejecting each point with a one-line reason, and has last
  say. Copy for the critique: `/root/runs/flamethrower-2026-12-22/plan-v1.md`. Fable's
  summary and the decisions Astra is asked to attack:
  `/root/runs/flamethrower-2026-12-22/fable-plan-summary.md`.

## Next, in order

1. Astra's critique lands (expected under `/root/runs/flamethrower-2026-12-22/`).
2. Fable revises PLAN.md to v2 with a disposition table for every critique point.
3. Nick answers PLAN.md section 11, or says to proceed on the plan's defaults.
4. Slice 0 (ground truth and skeleton), one fresh builder agent in its own worktree.

## Open decisions and blockers

- Nick: the nine questions in PLAN.md section 11. The ones that could change the design
  are 1 (is "work" batch jobs?) and 2 (do guests need network?).
- Nick: the Pi cluster (pi-01..pi-04) is offline. Nothing waits on it until slice 5's Pi
  leg; the approach is PLAN.md section 9.
- Slice 0 decides Go SDK versus config-file launcher (PLAN.md 6.1).

## Resume

- Work on a branch per unit of work in a worktree; `main` holds only landed work.
- No background run belongs to this project right now. The plan run's exit file is
  `/root/runs/flamethrower-2026-12-22/fable.exit`; its done marker is `fable.done` there.
- To check the host is still able to run VMs: `agent_work/scripts/kvm-smoke.sh`.
