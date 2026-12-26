# n1 second repair (fenced by the arbiter's ruling) — Fable 5.2 — 2026-12-26

Branch / commits: `completeness/n1`, the three commits after `1b3c61f` (`cli: …`, `demo: …`,
`agent_work: …`); SHAs are in the report, `n1-repair2-report.md` in the program's run
directory.

## What was done

Scope: confirm findings 2 (three boundaries), 3, 5, 6 and 12 of Astra's confirm review,
as pinned by the arbiter's ruling. Finding 1 is an addendum on a report in the run
directory, not a change here.

- **12.** The cluster demo's state moved from `/var/tmp/flamethrower-demo-cluster` to
  `/var/lib/flamethrower-demo/cluster`. `state_open` in `scripts/lib-cluster.sh` is the one
  way a state file is read: lstat on every path component (no link, root's, not group- or
  world-writable; root, parent and run directory 0700; the file 0600, one link), then a
  line parser with a fixed key list and a plain value alphabet. No script sources or evals
  a state file. An untrusted root is refused as it is. The launcher gives the demo its run
  ID and recovers that run only.
- **2a.** The nftables table is gone only when `nft list tables` ran and does not show it.
- **2b.** `ctl_dir_claim`: the claim on the control host's directory is given up only when
  the control host answers that the path is absent; the teardown never removes a directory
  without the run's marker.
- **2c.** The leftover canary is planted under the run's scratch directory, before the
  teardown.
- **3.** `node_install` records the agent's cgroup root before the installer enables the
  unit, and checks the live path against it.
- **5.** The two health curls go through `in_cli`.
- **6.** `internal/cli/probe.go`: the local-store exception needs every address of
  `flamed`'s name to be local; the store keeps the any-address rule. PLAN.md section 4.2
  item 2 says so now (no invariant changed).

Verified here: `agent_work/scripts/demo-cluster-selftest.sh` on this code, `SELFTEST: PASS`
(96 lines); the same script against `1b3c61f` with `SELFTEST_CODE`, `SELFTEST: FAIL` (40
lines, among them every fixture of finding 12 on both paths, the failing nft, and the
static checks); `TestStoreAddressRow` passing here and failing on `1b3c61f`'s `probe.go`
for the three mixed-answer cases. The two-host runs, the vm-1-only interrupted run, the
gate and the earlier demos are run on the final commit and recorded in the report.

## Pain points

none — nothing fought back for more than a few minutes. The one trap worth a line is in
the kb entry below (a value with a space cannot be recorded, by design).

## Scripts

- `agent_work/scripts/demo-cluster-selftest.sh`: cases I to M added; `SELFTEST_CODE` runs
  the cases against another checkout; its state roots moved under
  `/var/lib/flamethrower-demo/`. Index line updated.
- `agent_work/scripts/run-demo-cluster.sh`: sets `DEMO_RUN_ID` and recovers only the run
  it launched. Index line updated.

## Knowledge

- `agent_work/kb/cluster-leg.md`: the state file as root's input, `DEMO_STATE_ROOT`, nft
  failure, the claim on the remote directory, the launcher's scope.
- `docs/knowledge/demo-oracles.md`: the cluster teardown row.

## Questions

none

## Diagrams

none — `internal/cli/probe.go` changed how one preflight row judges an address it already
judged; no process, store, route, trust boundary or package responsibility moved.
`docs/diagram/deployment.md` cites `storeAddress`, which is still there and still does
what the text says.
