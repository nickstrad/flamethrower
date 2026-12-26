# n1 repair round — Fable 5.2 — 2026-12-26 UTC

Branch / commits: `completeness/n1`, on top of d5d4e75; the commits are listed in
`/root/runs/flamethrower-completeness-build-2026-12-25/n1-repair-report.md`.

## What was done

Answered Astra's review of chunk n1 (`n1-review.md` in the run directory), findings 1 to 9
and note 11; finding 10 belongs to chunk `disrupt-coverage`.

- The staged target (`scripts/demo-cluster-lab-agent.sh`) is a read-only probe that always
  prints `VERDICT: PENDING`. The privilege recommendation and the never-run half are gone
  (findings 1, 8).
- The cluster demo's teardown is one function (`cluster_teardown`, `scripts/lib-cluster.sh`)
  driven by a state file written before each step; it checks each uninstaller's exit status
  and inspects each host before deleting what a retry needs. `scripts/demo-cluster-recover.sh`
  runs it without the demo's shell. `install-control.sh --uninstall` fails closed (finding 2).
- The oracle: attempt cgroups looked for where the agent makes them; the run's two lock
  files removed by an exact rule; the link-cut check compares process identity; the dial
  record starts before any agent does and survives restarts (a slice); the cache verdicts
  read the cache directory and a byte counter; the control host must be seen to be clean
  (findings 3, 4, 5, 7, 8). The run prints every command that changed the control host
  (finding 9).
- `flame preflight --remote` judges the store address by what its name resolves to (finding 6).
- The kill test (the demo's shell SIGKILLed during the link cut, then the recovery command)
  showed the recovery command did not add its own uninstall to the run's list of
  control-host commands (it sourced the libraries in the wrong order); fixed, with a line in
  the selftest.
- Verified by `agent_work/scripts/demo-cluster-selftest.sh` on vm-1 alone (failure paths
  with stand-ins), by before/after witnesses kept in `n1-repair-evidence/`, and by runs
  against nickstradlab; results are in the report.

## Pain points

- `agent_work/pain-points/2026-12-26-nft-cgroup-rule-needs-the-cgroup-first.md` (new).
- `agent_work/pain-points/2026-12-25-gate-lock-queue-is-long-and-unordered.md` (updated:
  this round's waits).

## Scripts

- `agent_work/scripts/demo-cluster-selftest.sh` (new), `agent_work/scripts/uninstall-control-failclosed-check.sh`
  (new), `agent_work/scripts/run-demo-cluster.sh` (changed: runs the recovery command when a
  run leaves its state behind; keeps `lab-mutations.log`). Index lines in
  `agent_work/scripts/README.md`. Reused: `agent_work/scripts/run-demos.sh`,
  `agent_work/scripts/gate.sh`.
- Product-side scripts, not in `agent_work/`: `scripts/lib-cluster.sh` (new),
  `scripts/demo-cluster-recover.sh` (new).

## Knowledge

- `agent_work/kb/cluster-leg.md` (updated: the slice, the teardown, the lock rule, what the
  dial record does not see).
- `docs/knowledge/demo-oracles.md` ("Cluster" rows rewritten to what is observed; the
  "Install" table now cites steps and functions, not line numbers).
- `docs/runbook.md` ("Removing it", an agent on the control host, the address row).
- Machine store (`kb show --global nftables-cgroup-rule-needs-existing-cgroup.md`): an nftables
  cgroup rule needs the cgroup to exist; a pre-started slice watches a unit from its first
  process.

## Questions

- `agent_work/questions/2026-12-25-staged-lab-agent-prerequisites.md` (rewritten: the
  privilege proposal is withdrawn; what the leg waits for is the owner's install).

## Diagrams

`docs/diagram/deployment.md`: the "What checks this" paragraph only (the address row judges
resolved addresses; the demo's claims are scoped to what it observes). No box or arrow
changed: the change moves no process, store, route, trust boundary or package
responsibility. The demo's slice for the agent units is a harness arrangement on vm-1, not
part of the shipped layout, so it is not drawn.
