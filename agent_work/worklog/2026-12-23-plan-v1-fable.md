# plan v1 — Fable 5.2 — 2026-12-23

Branch / commits: main (first commits of the repository).

## What was done

Wrote PLAN.md v1, CODING-APPROACH.md, AGENTS.md (with CLAUDE.md symlinked to it), STATE.md,
README.md and this workbench. Verified on vm-1 that KVM works by booting a Firecracker
v1.17.0 microVM (agent_work/scripts/kvm-smoke.sh, VERDICT: PASS). Read the lab-tools Go
standards, the distributed-systems-algorithms agent_work pattern, the object-storage
research in agentic-platforms-ideas and the walfleet SeaweedFS probe. Checked library
versions with `go list -m`. No product code yet. The plan now goes to Astra for critique.

## Pain points

- agent_work/pain-points/2026-12-23-object-storage-book-not-in-kb.md
- agent_work/pain-points/2026-12-23-firecracker-sdk-evidence-gone.md
- agent_work/pain-points/2026-12-23-websearch-generic-results.md

## Scripts

- agent_work/scripts/kvm-smoke.sh — new; run on vm-1, passed.
- agent_work/scripts/check-agent-work.sh — new; run with `--all`, passed; negative cases
  exercised on a scratch copy.

## Knowledge

- agent_work/kb/vm1-firecracker-facts.md — new.
- docs/knowledge/README.md — index only; slice 0 adds the first notes.

## Questions

none filed here — the nine owner questions are PLAN.md section 11.
