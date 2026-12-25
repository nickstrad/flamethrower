# Flamethrower runbook

How to install, run and repair a Flamethrower cluster from a release directory (PLAN.md
D35, D39). The reference for every binary, variable and route is
[docs/knowledge/operating-flamethrower.md](knowledge/operating-flamethrower.md); this file
holds the procedures. Each command below was run by `make demo-install`
(`scripts/demo-install.sh`) on vm-1 unless its section says otherwise.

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

For one host only, the defaults (`127.0.0.1`) do. The installer:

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
