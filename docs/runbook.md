# Flamethrower runbook

How to install, run and repair a Flamethrower cluster from a release directory (PLAN.md
D35, D39). The reference for every binary, variable and route is
[docs/knowledge/operating-flamethrower.md](knowledge/operating-flamethrower.md); this file
holds the procedures. Each command below was run by `make demo-install`
(`scripts/demo-install.sh`) on vm-1 unless its section says otherwise; "Two hosts" was run
by `make demo-cluster` (`scripts/demo-cluster.sh`) between vm-1 and a second host.

## The release

`make release` (from a checkout) writes `dist/flamethrower-<version>-linux-amd64/` and a
tarball of it. Nothing below needs a checkout.

| Path in the release | What it is |
|---|---|
| `bin/` | `flame`, `flamed`, `flame-agent`, `flame-init` (static linux/amd64, version-stamped: `--version`), `flame-stack` |
| `pins.env` | The pinned Firecracker and jailer release and guest kernel, by SHA-256 |
| `compose/compose.yaml` | The production stores: Postgres 17, SeaweedFS 4.48 |
| `deploy/systemd/` | `flame-agent.service`, `flamed.service`, `flamed-stack.service`, `user/` twins of the last two, `agent.env.example`, `control.env.example` |
| `images/x86_64/` | The guest root filesystem and `image.json` (the kernel is downloaded at node install) |
| `install-control.sh`, `install-node.sh` | The installers (`--help`) |
| `SHA256SUMS`, `VERSION` | Checked by both installers before they install anything |

Unpack it anywhere and check it:

```sh
tar -xzf flamethrower-<version>-linux-amd64.tar.gz && cd flamethrower-<version>-linux-amd64
sha256sum -c --quiet SHA256SUMS && cat VERSION
```

The commands below use these variables. Set the pair for your layout first.

```sh
# control plane, user mode (no root)
P=~/.local/share/flamethrower C=~/.config/flamethrower SC="systemctl --user" J="journalctl --user"
# control plane, system mode (root)
P=/opt/flamethrower C=/etc/flamethrower SC=systemctl J=journalctl
```

## Install a control plane

One host runs `flamed`, Postgres and SeaweedFS. It needs Docker with Compose v2 and either
root (`--system`) or a user systemd (`--user`). In user mode the user must be in the
`docker` group, and lingering should be on so the units run without a login and start at
boot; the installer says so when it is off, and someone with root runs once
`loginctl enable-linger <user>`.

```sh
./install-control.sh --user \
  --listen 100.x.y.z:7700 --s3-bind 100.x.y.z     # the address nodes dial (a tailnet address)
# or, as root:  ./install-control.sh --system --listen ... --s3-bind ...
```

For one host only, the defaults (`127.0.0.1`) do. Across hosts see "Two hosts" below.

Docker without the Compose plugin (`docker compose version` fails; Ubuntu's `docker.io`
package ships none): either someone with root installs it, or, with no root, give the
installer a `docker-compose` v2 binary for the host's architecture. It is a single static
file; copy it from a machine that has the plugin
(`/usr/libexec/docker/cli-plugins/docker-compose`) or download it from
`https://github.com/docker/compose/releases`. The installer puts it beside `flame-stack`
and the stack uses it from then on; reruns and upgrades keep it:

```sh
./install-control.sh --user --compose-bin ./docker-compose --listen ... --s3-bind ...
```

The installer:

- writes `$C/control.env`, mode 0600, with a generated Postgres password, S3 secret key,
  join token and API token (or `FLAME_JOIN_TOKEN` / `FLAME_API_TOKEN` from its
  environment). It is kept on every rerun. Every key is documented in
  `deploy/systemd/control.env.example`;
- installs `flamed`, `flame`, `flame-stack` and `compose/compose.yaml` under `$P`, and two
  units: `flamed-stack.service` runs `flame-stack up` (the Compose project
  `flamethrower-prod`, never the development project `flamethrower`), and
  `flamed.service` waits for both health checks, runs `flamed migrate`, then `flamed
  serve`, and restarts two seconds after any exit;
- starts both, waits for `GET /v1/healthz`, and prints the advertised URL and the command
  to add a node.

Ports: `flamed` 7700, S3 38333 (on `--s3-bind`), Postgres 35432 on loopback only, metrics
127.0.0.1:37790. `--pg-port`, `--s3-port`, `--metrics-listen` and `--project` change them,
e.g. to run beside the development stack (25432, 28333) or a second install.

Check it:

```sh
$SC status flamed flamed-stack
$P/bin/flame-stack --env $C/control.env status
curl -fsS http://100.x.y.z:7700/v1/healthz
```

The CLI needs the advertised URL and the API token:

```sh
export FLAME_URL=$(sed -n 's/^FLAME_ADVERTISED_URL=//p' $C/control.env)
export FLAME_API_TOKEN=$(sed -n 's/^FLAME_API_TOKEN=//p' $C/control.env)
$P/bin/flame node ls
```

## Add a node

A node is an x86_64 Linux host with KVM, cgroup v2 and root. As root, from the release:

```sh
FLAME_JOIN_TOKEN=<join token> FLAME_API_TOKEN=<api token> \
  ./install-node.sh --control-url http://100.x.y.z:7700 --set FLAME_VCPUS=4 --set FLAME_MEM_MIB=4096
```

It downloads the pinned Firecracker v1.19.0 release and guest kernel (or takes them with
`--firecracker-tgz PATH --kernel PATH` on a host without internet), checks each against
`pins.env` and refuses on any mismatch before installing anything; installs under
`/opt/flamethrower` (`bin/`, `pins.env`, `images/x86_64/`), the state directory
`/var/lib/flamethrower/agent`, `/etc/flamethrower/agent.env` (0600) and
`/etc/systemd/system/flame-agent.service`; runs `flame preflight --jailed --remote` from
the installed layout; and enables and starts the unit only when the verdict is `PASS`.
The API token is used for the preflight's signed round trip and not stored on the node.
`--no-remote` skips that check (then only `/v1/healthz` is tried). It never touches
`/opt/lab-firecracker` or `/usr/local/bin/firecracker`.

Every VMM runs under the jailer as uid 64000 (PLAN.md D36). Check the node joined, and
push the base image once per cluster from a node (it has the kernel):

```sh
/opt/flamethrower/bin/flame --url http://100.x.y.z:7700 node ls       # FLAME_API_TOKEN set
/opt/flamethrower/bin/flame --url http://100.x.y.z:7700 image push base:1 /opt/flamethrower/images/x86_64
/opt/flamethrower/bin/flame --url http://100.x.y.z:7700 job submit --wait --image base:1 -- sh -c 'uname -m > out/arch'
```

A preflight that fails leaves the unit installed, stopped and disabled; the report is in
`/opt/flamethrower/preflight.txt`. Fix what failed and rerun the same command.
`flame preflight` alone, on the node, rechecks at any time (it finds the installed pins and
images by itself: the `layout` row says where it looked).

## Two hosts

The control plane on one host, nodes on others, as `make demo-cluster` installs them
([docs/diagram/deployment.md](diagram/deployment.md) draws it). `ADDR` below is the control
host's address on the network the hosts share: its tailnet address (`tailscale ip -4`).

**Addresses.** Two ports on `ADDR` are everything a node or the CLI dials: `flamed`'s
(`--listen ADDR:7700`) and the S3 endpoint's (`--s3-bind ADDR`, port 38333). Both are also
what the control plane *advertises*: `--listen` sets `FLAME_ADVERTISED_URL` to
`http://ADDR:7700`, and `--s3-bind` sets `FLAME_S3_ADVERTISED_ENDPOINT`, the host every
signed URL carries. Give `--advertise` or `--s3-advertise` only when nodes reach the host
under another name than the one it binds. Never bind `0.0.0.0`: the API has a bearer token
and nothing else, and the tailnet is what keeps strangers off it (PLAN.md section 4.2,
item 6). Postgres (35432) and the metrics (37790) stay on `127.0.0.1` and must not be
reachable from a node; check from one with `nc -vz ADDR 35432` (refused).

**Firewall.** Nothing dials a node, so a node needs no inbound rule at all. The control
host needs inbound TCP on the two ports from the nodes' addresses, on the tailnet interface
only; with Tailscale ACLs that is one rule allowing the nodes to `ADDR:7700,38333`. Before
installing, see that the ports are free on the control host (`ss -Hltn`), and choose others
(`--listen`, `--s3-port`, `--pg-port`, `--metrics-listen`, `--project`) if something else
is there. A host that also runs Kubernetes or other Compose projects is fine: the stack is
one Compose project with its own name, network and volumes.

**Order.** Control plane first, then each node; a node's install checks the link itself.

```sh
# control host, as the unprivileged user, from the unpacked release
./install-control.sh --user --listen ADDR:7700 --s3-bind ADDR
# each node, as root, from the unpacked release
FLAME_JOIN_TOKEN=<join token> FLAME_API_TOKEN=<api token> \
  ./install-node.sh --control-url http://ADDR:7700
```

`install-node.sh` runs `flame preflight --jailed --remote` before it enables the unit. The
four `remote:` rows are the link's check, run from where the agent will run:

| Row | Passes when | If it fails |
|---|---|---|
| `remote: DNS` | the control URL's host resolves here | use the address, or fix the name |
| `remote: flamed reachable` | `GET /v1/healthz` answers | wrong address or port, `flamed` bound to another address, a firewall or ACL |
| `remote: object store address` | the host signed URLs name is one this node can dial: not loopback behind a remote `flamed`, not a name that resolves to loopback here (an `/etc/hosts` alias, `localhost.`), not a name that does not resolve here (a Compose service name). A name's addresses are shown in the row | set `--s3-bind` (or `--s3-advertise`) on the control host and rerun its installer |
| `remote: signed round trip` | a signed PUT then GET of fresh bytes goes through that address | the S3 port is not reachable from this node (bind address, firewall) |

To check the link before any node is installed, from the unpacked release on the node:
`FLAME_API_TOKEN=... bin/flame preflight --skip-vm --no-services --remote --url
http://ADDR:7700` and read the four rows (the local rows fail there, since the kernel and
Firecracker are not installed yet).

**A second agent on one host** (more than one node identity on a machine; the demo does
it): give it its own prefix, configuration directory and unit name. Each keeps its own
manifest and uninstalls alone:

```sh
FLAME_JOIN_TOKEN=... FLAME_API_TOKEN=... ./install-node.sh --control-url http://ADDR:7700 \
  --name flame-agent-2 --prefix /opt/flamethrower-2 --etc /etc/flamethrower-2 --node-name $(hostname)-2
```

**What to expect on a real link** (measured by `make demo-cluster` on 2026-12-25 between
vm-1 and nickstradlab, about 49 ms apart; the numbers are in
`agent_work/kb/cluster-leg.md`):

- `flame image push` sends the kernel and rootfs (about 106 MB) across once per cluster;
  every node then fetches them once into its cache, on its first job.
- An agent heartbeats every 2 s and kills its own VMs when no heartbeat has been accepted
  for 8 s; `flamed` expires the session after 10 s. A link that is down for less than that
  is ridden through; longer, and the node shows `LOST`, its attempts are run again, and the
  agent registers a new session by itself when the link returns. No operator step.
- `flamed` restarting (an upgrade, a lost lock, a crash) is an outage of a few seconds to
  the agents, shorter than the session TTL: running VMs keep running and report when it is
  back.

**Removing it.** Nodes first (`./install-node.sh --uninstall` on each: the agent drains and
leaves), then the control plane (`./install-control.sh --user --uninstall [--purge]`). The
pulled images (`postgres:17`, `chrislusf/seaweedfs:4.48`) stay; `docker rmi` them if wanted.
Check each uninstall's exit status before deleting the release directory it ran from: the
release holds the uninstallers. `install-control.sh --uninstall` stops with exit 1 and
keeps the whole install when the stores cannot be removed (Docker not answering, a
container that will not stop); fix the cause and run the same command again. On a node,
`/run/lock/flamethrower-agent-cgroups/` keeps one small lock file per node name the host
has ever run; they are on a tmpfs, harmless, and gone at the next boot.

**An agent on the control host itself** is the owner's decision and the owner's install:
an agent runs as root (the jailer needs it), so the host's administrator installs the node
there as root, from a release directory that root owns, exactly as "Add a node" says.
Do not arrange for an unprivileged user to run an installer as root from a directory
that user can write: whoever can change the file chooses what root runs.

## Upgrade

Order: the control plane first, then the nodes, one at a time. `flamed` refuses an agent
that speaks another protocol number (`409 protocol_mismatch`, PLAN.md D38); the number
rises only when an agent and a `flamed` on either side of the change cannot work
together, and the release notes say so. Within one protocol number any mix works, and
`flame node ls` shows each node's agent version.

```sh
# control host, from the new release
./install-control.sh --user          # or --system; settings, tokens and data are kept
$P/bin/flamed --version
# each node, as root, from the new release (the join token in agent.env is kept)
FLAME_API_TOKEN=<api token> ./install-node.sh
```

The control-plane rerun replaces the binaries and restarts `flamed`; the unit runs
`flamed migrate` before serving, so schema migrations apply on that restart. The stores
are restarted only when the new release's compose file differs. The node rerun checks
the new release, reruns the preflight and restarts the agent, which drains first (its
running attempts finish or are handed back).

## flamed exited on lock loss

`flamed serve` holds a Postgres advisory lock on one database session and exits non-zero
when that session ends (Postgres restarted, the backend was terminated), so that a
`flamed gc --delete` can never run beside it. The unit restarts it two seconds later,
for ever. Nothing to do unless it keeps exiting:

```sh
$SC show -p NRestarts -p MainPID flamed
$J -u flamed --since -1h | grep -E 'serve lock lost|flamed serving'
```

`serve lock lost; exiting` followed by `flamed serving` is the normal recovery. If
`flamed` keeps failing to start, look for a `flamed gc --delete` holding the lock
exclusively (it is refused while serve holds it, and serve while it runs), or for Postgres
not being healthy (`flame-stack ... status`).

The harness forces it by terminating the lock's session:

```sh
$P/bin/flame-stack --env $C/control.env psql -qAt \
  -c "select count(pg_terminate_backend(pid)) from pg_locks where locktype='advisory' and granted"
```

## The database is lost

The object store is the durable record; Postgres is rebuilt from it (PLAN.md section 3,
slice 7). Symptom: `flamed` logs `serve lock lost`, Postgres comes back empty, and job
listings are empty. Because the unit migrates before every start, `flamed` may already be
serving the empty database by the time you look: new jobs work, old ones are missing
until the rebuild. Stop it, rebuild, start it, audit:

```sh
$SC stop flamed
$P/bin/flame-stack --env $C/control.env wait
(set -a; . $C/control.env; $P/bin/flamed migrate && $P/bin/flamed rebuild)
$SC start flamed
(set -a; . $C/control.env; $P/bin/flame debug audit)
```

`rebuild` prints how many specs it read and rows it inserted, and lists any document it
could not read (`unreadable:`); it is best effort by policy and exits 0 even then, so
read its output and the audit's. Agents of the old epoch are fenced and re-register on
their own. Jobs that were running are run again.

## The store is full

Uploads and agents fail with HTTP 500 `no writable volumes`. See how full it is:

```sh
$P/bin/flame-stack --env $C/control.env store-status
df -h /var/lib/docker
```

Then, in order of preference:

1. Give it room. `FLAME_S3_VOLUME_MAX=0` (the default) sizes the volume count from free
   disk at start; free disk on the Docker volume's filesystem, or raise
   `FLAME_S3_VOLUME_SIZE_MB` / set `FLAME_S3_VOLUME_MAX` in `control.env`, then
   `$SC restart flamed-stack` (the stores restart; `flamed` reconnects and restarts on
   lock loss).
2. Delete garbage offline: `flamed gc` reports what is deletable; `flamed gc --delete`
   deletes it with `flamed` stopped, after waiting out the signed-URL lifetime (15
   minutes), then the volumes are compacted:

   ```sh
   (set -a; . $C/control.env; $P/bin/flamed gc)              # report only
   $SC stop flamed
   (set -a; . $C/control.env; $P/bin/flamed gc --delete)
   $SC start flamed
   $P/bin/flame-stack --env $C/control.env vacuum
   ```

The harness runs `store-status` and the `flamed gc` report; it does not run
`gc --delete` (it waits 15 minutes), which `make demo-s7` exercises on the development
stack.

## Rotate tokens

Both tokens live in `$C/control.env`. `--rotate api` or `--rotate join` writes a new
random token and restarts `flamed`:

```sh
./install-control.sh --user --rotate api      # then hand the new FLAME_API_TOKEN to CLI users
./install-control.sh --user --rotate join
```

After a join-token rotation every agent is refused (`401 auth`) until it has the new
token; rerun the node install on each node with it (it keeps everything else):

```sh
FLAME_JOIN_TOKEN=<new join token> FLAME_API_TOKEN=<api token> ./install-node.sh
```

Agents that cannot heartbeat lose their running attempts, which are run again; rotate
the join token when the cluster is quiet, or drain the nodes first
(`flame node drain`).

## Remove a node

```sh
./install-node.sh --uninstall          # as root; same --prefix as the install, if not the default
```

It stops the unit (the agent drains: running attempts finish or are handed back, then it
deregisters and the node shows `LEFT`), disables it, and removes exactly what the install
recorded in `/opt/flamethrower/.install-manifest-node`: the binaries, pins, images, unit,
`agent.env`, state directory and download cache. A directory that existed before the
install is left alone.

## Remove the control plane

```sh
./install-control.sh --user --uninstall            # keeps the stores' data volumes
./install-control.sh --user --uninstall --purge    # deletes them: every job, result and blob
```

## Retention and online garbage collection

To be written by the retention and online-GC chunks (PLAN.md D33, D34).
