# The cluster leg: `make demo-cluster` (D40, chunk n1)

Working notes for `scripts/demo-cluster.sh` and `scripts/demo-cluster-lab-agent.sh`. What the
demo proves is in `docs/knowledge/demo-oracles.md` ("Cluster"); how an operator runs two hosts
is in `docs/runbook.md` ("Two hosts"). Facts about the lab host itself are in the machine
store: `kb show --global nickstradlab-user-mode-docker-stacks.md`.

## Shape

- Runs on vm-1 as root; drives the control host over one multiplexed ssh connection
  (`scripts/lib-install-demo.sh`, shared with `demo-install.sh`). The control host needs
  Docker, a lingering user and nothing else: no root, no Go, no Compose plugin.
- Everything on the control host lives in `~/flamethrower/` (release, the copied
  `docker-compose`, the `--prefix` install), `~/.config/flamethrower`, the user units the
  installer writes, and one Compose project (`flamethrower-cluster`) with its own volumes.
  Ports 37700 (API), 37333 (S3), 37432 (Postgres, loopback only on that host), 37791 (ops),
  all bound to the tailnet address or loopback.
- Two agents on vm-1 are two installs: `/opt/flamethrower` + `/etc/flamethrower` +
  `flame-agent`, and `/opt/flamethrower-2` + `/etc/flamethrower-2` + `flame-agent-2`. Each
  has its own manifest and uninstalls alone.
- The demo is not in the gate and not in CI: it needs the second host. Run it under the gate
  lock like any demo; `agent_work/scripts/run-demo-cluster.sh` does that detached.

## Gotchas

- **No Compose plugin on the lab.** `install-control.sh --compose-bin FILE` installs a
  standalone `docker-compose` next to `flame-stack`, which prefers it. vm-1's plugin binary
  (`/usr/libexec/docker/cli-plugins/docker-compose`) is static and runs standalone.
- **ssh ControlPath length.** A control socket under the demo's scratch directory is longer
  than a Unix socket path allows. The library puts it in `mktemp -d /tmp/flame-ctl.XXXXXX`.
- **Who dialed what** is answered by an nftables table the demo adds on vm-1
  (`table inet flame_cluster_<pid>`), not by reading logs. `socket cgroupv2 level N "<path>"`
  binds to the cgroup as it exists when the rule is added, and a unit's own cgroup is made
  anew at every start, so a rule on the unit's cgroup can only be added after the unit is
  running and is lost at each restart. The demo therefore puts both agent units in one
  slice of its own (`flamecluster<pid>.slice`, no dash: a dash would nest it), started
  with `systemctl start` before any install, by a runtime drop-in
  (`/run/systemd/system/<unit>.service.d/50-flamethrower-demo-slice.conf`, `Slice=`). A
  started slice keeps its cgroup while its units stop, restart and are reinstalled (probed
  on vm-1, 2026-12-26: same inode across a unit's SIGKILL and restart). The rule is
  `level 1 "<slice>"`. The CLI runs through a wrapper that joins
  `/sys/fs/cgroup/flamethrower/cluster-<pid>-cli` and refuses to run when it cannot
  (`cli_wrapper`). The same table carries the drop rule for the link cut, so the cut
  touches no interface and no other project's traffic.
- **What the dial record does not see**: `install-node.sh`'s own preflight and downloads
  (they run in the harness's shell), and ssh. The oracle's wording says so; keep it so.
- **Teardown is one function**, `cluster_teardown` in `scripts/lib-cluster.sh`, run by the
  demo's step 13, by its EXIT trap, and by `scripts/demo-cluster-recover.sh`. It reads only
  the run's state file (`/var/lib/flamethrower-demo/cluster/<run>/state`, written before
  each step that changes a host) and deletes nothing a retry needs (the release with the
  uninstallers on vm-1, the release directory on the control host, the state file) until
  each uninstaller has exited 0 and each host has been inspected. Test a change to it with
  `agent_work/scripts/demo-cluster-selftest.sh` (vm-1 only, stand-in ssh), not against the
  lab.
- **The state file is root's input, so it is treated as one** (n1 second repair,
  2026-12-26; it first lived in `/var/tmp` and was sourced, which let any local user hand
  root a script). `state_open` in `scripts/lib-cluster.sh` is the only way in: lstat on
  every path component (no link, root's, not group- or world-writable; the root, its
  parent and the run directory 0700), then `state_load`, which accepts `KEY=VALUE` lines
  with a key from `CLUSTER_STATE_KEYS` and a value from `[A-Za-z0-9_@%+=:,./-]`. Adding a
  key means adding it to that list. A value with a space (a path, say) is refused by
  `state_put` when the run starts, before anything is changed. Do not reintroduce
  `source`, `.` or `eval` on it: the selftest greps for them.
- **`DEMO_STATE_ROOT` moves the state root, but not out of the rule**: its parent must
  be a 0700 directory of root's. The selftest puts its roots beside the demo's, under
  `/var/lib/flamethrower-demo/`; a root under `/tmp` is refused.
- **nft failing is not the table being gone.** `nft_table_gone` returns 0 only when
  `nft list tables` ran and does not show the table; the teardown keeps the state
  otherwise.
- **The remote directory is claimed, and the claim is kept on doubt** (`ctl_dir_claim`):
  a nonzero ssh return can come after the mkdir ran. Only an answer of "absent" gives the
  claim up. The teardown never removes a directory without the run's marker, even an
  empty one; it says so and a person removes it.
- **A killed shell runs no EXIT trap.** `kill -KILL` of the demo's shell during the cut
  leaves the nftables table with its drop rule. `scripts/demo-cluster-recover.sh` removes it
  first. `agent_work/scripts/run-demo-cluster.sh` calls it when `make` returns with the state
  directory of the run it launched still there (it sets `DEMO_RUN_ID`, so it knows which),
  and for no other run.
- **An empty ssh answer is not "clean".** `ctl_inspect` ends with a sentinel line; without
  it the control host was not inspected (ssh or Docker failed) and the demo refuses.
- **Attempt cgroups** are at `<unit cgroup>/agent-<node name>/attempt-<id>`: the unit runs
  `--cgroup-root self` and the agent adds `agent-<name>`. Looking for
  `<unit cgroup>/attempt-*` finds nothing, ever.
- **Cgroup-root lock files.** Every agent start leaves
  `/run/lock/flamethrower-agent-cgroups/<sha256(cgroup root)[:16]>.lock`, holding the root's
  path; the agent never removes it (unlinking a lock file another process may be opening is
  unsafe in general). The directory is shared by every checkout and held 639 files on
  2026-12-26. The demo removes only its own two, by `lock_sweep`'s rule: name derived from
  this run's cgroup root (the node name carries the run ID), content equal to that path,
  the cgroup gone, and a non-blocking exclusive flock held while unlinking.
- **`systemctl show -p A -p B --value`** prints in the unit's property order, not argument
  order. Query one property per call.
- **`flame node ls` before any node install**: `/opt/flamethrower/bin/flame` does not exist
  yet; use the release's own `bin/flame`.
- **A job's attempt list** reads `STATE(reason)`; compare states and reasons separately.
- **The VMM's PID** comes from the processes running as the jail uid (64000 + slot), not
  from the agent's children: the jailer re-parents.
- **PENDING exits 0.** `make demo-cluster-lab-agent` is a staged leg and a read-only probe:
  it always prints `VERDICT: PENDING (...)`, has no runnable half, and prints no privilege
  command. An agent runs as root, so a node on the control host is its owner's install, as
  root, from a release root owns: `agent_work/questions/2026-12-25-staged-lab-agent-prerequisites.md`.
- **Never `mv` a file onto `/dev/null` as root** to discard it
  (`agent_work/pain-points/2026-12-25-mv-onto-dev-null-as-root.md`).

## Measurements (2026-12-25, vm-1 to nickstradlab over the tailnet)

Two acceptance runs from a clean start, about 5 minutes each. The link is a tailnet path
about 49 ms away; throughput on it varies run to run, so read the rates as a range.

| What | Run 1 | Run 2 |
|---|---|---|
| Release tarball (24 MB) copied and unpacked over ssh | 4.5 s | 4.7 s |
| `flame image push`, 111388440 bytes by signed PUT | 3.6 s, 29.5 MiB/s | 3.8 s, 28.0 MiB/s |
| Trivial job, submit to result, cold cache (node fetches the image first) | 8.6 s | 10.2 s |
| Trivial job, submit to result, warm cache | 1.9 s | 1.9 s |
| Signed GET at the node, 64 MiB | 15.3 MiB/s | 9.2 MiB/s |
| HTTP round trip to `flamed`, new connection (connect) | 106 ms (50 ms) | 103 ms (48 ms) |
| HTTP round trip, kept-alive, as a heartbeat is sent: median / max | 51 / 57 ms | 50 / 56 ms |
| ICMP round trip, average | 48.8 ms | 49.0 ms |
| Guest console line to `flame job logs -f`: min / median / max | 1.10 / 1.71 / 2.71 s | 0.99 / 1.59 / 2.45 s |
| Drained node shows LEFT | 13.4 s | 12.9 s |
| Job finished after its agent was SIGKILLed | 29.2 s | 29.2 s |
| `flamed` answering again after SIGKILL (unit restart) | 2.3 s | 2.4 s |
| VMM gone after the link was cut (agent log: no heartbeat for) | 7.5 s (8.159 s) | 7.4 s (8.209 s) |
| Both nodes ACTIVE again after the link returned | 1.6 s | 0.6 s |
| Cut-leg job finished after the link returned | 28.4 s | 28.5 s |

Two earlier runs the same evening measured the signed GET at 35.9 and 36.1 MiB/s and the push
at 33.2 and 20.8 MiB/s: the tailnet path's throughput moved between about 9 and 36 MiB/s
within an hour. Latency did not move.

The agents dialed only `<control address>:37700` and `:37333`; nothing on the control host
dialed vm-1; the Postgres port was refused from vm-1.
