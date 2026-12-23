# plan final — Fable 5.2 — 2026-12-23

Branch / commits: main, `plan: revise to final after Astra's critique`.

## What was done

Read Astra's critique (`/root/runs/flamethrower-2026-12-22/critique.md`: 7 blocking, 13
should-fix, 3 nits) and decided every point; Nick's ruling gives Fable last say. All 23
were accepted. Six were accepted with a different mechanism than the one proposed: B2
(retry budget per recovery epoch, not a grant ledger), B3 (the serializer is the job row
lock, with the decision stored before the bucket write), B5 (intent rows make interrupted
steps findable, so no periodic bucket listing), S6 (the SDK keeps first refusal because
Nick named it), S8 (signed URLs from slice 2, not store policies), S9 (multipart is not
used, so not probed). Rewrote PLAN.md to final and brought CODING-APPROACH.md, AGENTS.md,
STATE.md, README.md and the workbench into line.

Plan changes a builder must know: invariants I3, I5, I6, I7, I8, I9 and I10 were reworded
and I11 to I14 added; decisions D3, D8, D9, D10, D11 and D16 changed and D17 to D23 added;
the slices were reordered (slice 2 is now the first distributed job, slice 3 the failure
contract, slice 4 adds cancel); the process runner is gone.

Verified on vm-1 while revising: `/opt/lab-firecracker/bin/firecracker --version` is
v1.19.0; the SDK's upstream main resolves to a 2026-11-10 revision; cgroup v2 with
`cgroup.kill` is present. Not verified, and marked as owed by a slice in the plan: signed
conditional PUTs on SeaweedFS, the launcher qualification, anything on ARM.

## Pain points

none — the round was reading and writing; no tool or environment step fought back. The
three pain points from plan v1 stand unchanged.

## Scripts

none — nothing was run twice. agent_work/scripts/README.md now notes that
agent_work/scripts/kvm-smoke.sh exercises the old v1.17.0 install, not the pair the plan
builds on. agent_work/scripts/check-agent-work.sh reused for this change.

## Knowledge

- agent_work/kb/vm1-firecracker-facts.md — added the v1.19.0 install, the cgroup facts and
  the SDK's upstream revision.

## Questions

none filed here — one owner question was added to PLAN.md section 11 (question 10: host
execution without KVM), and question 4 now also asks about power-pull tests.
