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
  (`table inet flame_cluster_<pid>`), not by reading logs. `socket cgroupv2 level 2 "<path>"`
  binds to the cgroup as it exists when the rule is added: after a unit restart (the agent
  kill leg) the rule must be added again, and the CLI is run inside its own cgroup
  (`/sys/fs/cgroup/flamethrower/cluster-<pid>-cli`) so its dials are counted apart from the
  agents'. The same table carries the drop rule for the link cut, so the cut touches no
  interface and no other project's traffic.
- **`systemctl show -p A -p B --value`** prints in the unit's property order, not argument
  order. Query one property per call.
- **`flame node ls` before any node install**: `/opt/flamethrower/bin/flame` does not exist
  yet; use the release's own `bin/flame`.
- **A job's attempt list** reads `STATE(reason)`; compare states and reasons separately.
- **The VMM's PID** comes from the processes running as the jail uid (64000 + slot), not
  from the agent's children: the jailer re-parents.
- **PENDING exits 0.** `make demo-cluster-lab-agent` is a staged leg; until the control host
  grants what an agent needs it prints the commands and `VERDICT: PENDING (...)`. Its second
  half (prerequisites met) has never run. An agent needs root for `install-node.sh`, not
  only the `kvm` group: see `agent_work/questions/2026-12-25-staged-lab-agent-prerequisites.md`.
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
