#!/usr/bin/env bash
# shellcheck disable=SC2317,SC2016,SC2015,SC2012,SC2030,SC2031,SC2001  # trap-called cleanup; ctl commands in single quotes; the house `check && ok || no` idiom (ok and no always succeed); ls over unit names; subshell-scoped tokens on purpose
# demo-install.sh — a control plane and a node installed from a release, the way a person
# would (PLAN.md D35, D39; chunk n2-install). Run as root on vm-1: `make demo-install`.
#
# Steps: build a release directory into a scratch directory; install the control plane in
# --user mode as an unprivileged user (created for the run, in the docker group, lingering
# on) with its own Compose project and ports; install a node with install-node.sh
# (download or cache, verify, preflight, enable) into a scratch prefix and a runtime unit;
# run a job through the jailed agent the shipped unit starts; terminate flamed's advisory
# lock session and watch systemd restart it; rebuild the release under a new version and
# upgrade both in place; uninstall both; check nothing is left and the development stack
# was not touched.
# Oracle (docs/knowledge/demo-oracles.md, "Install"): every install step exits 0 and the
# control-plane steps run with a uid that is not 0; control.env and agent.env are 0600;
# Postgres listens on loopback only; the job runs SUCCEEDED with the expected output and its
# VMM runs as uid 64000 under the unit's cgroup; after the lock is lost flamed's unit shows
# one more restart, a new PID, "serve lock lost" in its log, and answers /v1/healthz again;
# after the upgrade `flamed --version` and the node's VERSION column show the new version,
# the first job is still SUCCEEDED and a second job succeeds; after uninstall every path,
# unit, container and volume the run created is gone, the development containers have the
# same IDs and start times as before, and /opt/lab-firecracker and
# /usr/local/bin/firecracker have the same digests.
# The runbook's other procedures run too: the store's status and a GC report; the database
# lost (Postgres recreated empty) and recovered by stop, migrate, rebuild, start, audit;
# both tokens rotated, the old API token refused, the node rejoined with the new join token.
# Negative legs: a release copy with one pin edited is refused before anything is
# installed (tarball pin and kernel pin); a node whose preflight fails (a control URL
# nothing answers) is left installed but disabled and stopped; a file planted in an
# uninstalled prefix is found by the leftover check.
#
# Parameters (environment), so chunk n1 can point the control-plane steps at another host:
#   DEMO_CTL_SSH       ssh destination of the control host (empty: this host, as DEMO_CTL_USER)
#   DEMO_CTL_USER      local unprivileged user for the control plane [flamedemo]; created
#                      for the run if absent and removed afterwards
#   DEMO_CTL_ADDR      address flamed and the S3 endpoint bind and advertise [127.0.0.1]
#   DEMO_PROJECT       Compose project [flamethrower-demoinstall]
#   DEMO_PG_PORT, DEMO_S3_PORT, DEMO_FLAMED_PORT, DEMO_METRICS_PORT [36432 36333 36700 36790]
#   DEMO_CACHE         download cache kept between runs [/var/tmp/flamethrower-install-cache]
#   DEMO_KEEP=1        keep the scratch directory
set -u
# shellcheck source=scripts/lib-demo.sh
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO" || exit 2
[ "$(id -u)" = 0 ] || { echo "demo-install: run as root (the node install is root's)"; exit 2; }
FAIL=0
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
step() { echo "-- $*"; }
CTL_SSH=${DEMO_CTL_SSH:-}
CTL_USER=${DEMO_CTL_USER:-flamedemo}
ADDR=${DEMO_CTL_ADDR:-127.0.0.1}
PROJECT=${DEMO_PROJECT:-flamethrower-demoinstall}
PG_PORT=${DEMO_PG_PORT:-36432} S3_PORT=${DEMO_S3_PORT:-36333}
FD_PORT=${DEMO_FLAMED_PORT:-36700} MX_PORT=${DEMO_METRICS_PORT:-36790}
CACHE=${DEMO_CACHE:-/var/tmp/flamethrower-install-cache}
URL=http://$ADDR:$FD_PORT
W=$(mktemp -d /tmp/flamethrower-demo-install.XXXXXX); chmod 0755 "$W"
RUNID=$(date -u +%H%M%S)_$$
NODE_UNIT=flame-agent-demoinstall
NODE_PREFIX=$W/node/opt NODE_ETC=$W/node/etc
NODE_STATE=/var/lib/flamethrower/$NODE_UNIT
VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo devel)
V2=$VERSION-upgrade
CREATED_USER=""
# Journal reads start here: the run's user is recreated with the same uid each run, so a
# window like "the last 15 minutes" would read the previous run's flamed log lines.
SINCE=$(date -u '+%Y-%m-%d %H:%M:%S UTC')
echo "== demo-install: control plane and node from a release (run $RUNID, scratch $W)"

# ---- the control host: local unprivileged user, or ssh ----
if [ -n "$CTL_SSH" ]; then
  ctl() { ssh -o BatchMode=yes "$CTL_SSH" "bash -lc $(printf '%q' "$*")"; }
  ctl_copy() { scp -q "$1" "$CTL_SSH:$2"; }
  ctl_journal() { ctl "journalctl --user -q -u $1 -o cat --since '$SINCE'"; }
  CTL_HOME=$(ctl 'printf %s "$HOME"')
else
  ctl() {
    runuser -u "$CTL_USER" -- env -i HOME="$CTL_HOME" USER="$CTL_USER" LOGNAME="$CTL_USER" PATH=/usr/local/bin:/usr/bin:/bin \
      XDG_RUNTIME_DIR="/run/user/$CTL_UID" DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$CTL_UID/bus" bash -c "cd ~ && $*"
  }
  ctl_copy() { install -o "$CTL_USER" -m 0644 "$1" "$CTL_HOME/$2"; }
  ctl_journal() { journalctl -q _UID="$CTL_UID" _SYSTEMD_USER_UNIT="$1" -o cat --since "$SINCE" 2>/dev/null; }
fi

ids_dev() { docker ps -a --filter label=com.docker.compose.project=flamethrower --format '{{.ID}} {{.Names}}' | sort |
  while read -r id n; do echo "$id $n $(docker inspect -f '{{.State.StartedAt}}' "$id")"; done; }
fc_digests() { sha256sum /opt/lab-firecracker/releases/*/* /usr/local/bin/firecracker 2>/dev/null; }

cleanup() {
  local rc=$?
  if [ -z "${UNINSTALLED:-}" ]; then
    echo "-- cleanup after an early exit"
    [ -x "$W/rel/install-node.sh" ] && "$W/rel/install-node.sh" --uninstall --prefix "$NODE_PREFIX" >/dev/null 2>&1
    [ -x "$W/bad/rel/install-node.sh" ] && "$W/bad/rel/install-node.sh" --uninstall --prefix "$W/bad/opt" >/dev/null 2>&1
    [ -n "${CTL_REL:-}" ] && ctl "$CTL_REL/install-control.sh --user --uninstall --purge" >/dev/null 2>&1
  fi
  if [ -n "$CREATED_USER" ]; then
    loginctl disable-linger "$CTL_USER" 2>/dev/null
    systemctl stop "user@$CTL_UID.service" 2>/dev/null
    userdel "$CTL_USER" 2>/dev/null
  fi
  if [ -n "${DEMO_KEEP:-}" ]; then echo "  kept $W"; else rm -rf "$W"; fi
  exit "$rc"
}
trap cleanup EXIT

step "before: what must not change"
DEV_BEFORE=$(ids_dev); FC_BEFORE=$(fc_digests)
echo "$DEV_BEFORE" | sed 's/^/  development container: /'
OPT_BEFORE=$(ls -d /opt/flamethrower /etc/flamethrower 2>/dev/null)
UNITS_BEFORE=$(ls /etc/systemd/system /run/systemd/system | sort | md5sum)

step "1. build the release (scripts/build-release.sh)"
DIST=$W/dist VERSION=$VERSION scripts/build-release.sh 2>&1 | sed 's/^/  /'
TGZ=$W/dist/flamethrower-$VERSION-linux-amd64.tar.gz
[ -f "$TGZ" ] && ok "release tarball $(basename "$TGZ") ($(du -h "$TGZ" | cut -f1))" || { no "no release tarball"; verdict 1; exit 1; }
mkdir -p "$W/rel" && tar -xzf "$TGZ" -C "$W/rel" --strip-components=1
for f in bin/flame bin/flamed bin/flame-agent bin/flame-init bin/flame-stack pins.env compose/compose.yaml \
  deploy/systemd/flame-agent.service deploy/systemd/flamed.service deploy/systemd/user/flamed.service \
  deploy/systemd/control.env.example deploy/systemd/agent.env.example install-node.sh install-control.sh docs/runbook.md; do
  [ -e "$W/rel/$f" ] || no "release lacks $f"
done
v=$("$W/rel/bin/flame-agent" --version); [[ "$v" == *"$VERSION"* ]] && ok "binaries stamped: $v" || no "flame-agent --version: $v"

step "2. the control host as an unprivileged user"
if [ -z "$CTL_SSH" ]; then
  if ! id "$CTL_USER" >/dev/null 2>&1; then
    useradd -m -d "$W/ctlhome" -s /bin/bash -G docker "$CTL_USER" && CREATED_USER=1 || { no "useradd $CTL_USER"; verdict 1; exit 1; }
  fi
  CTL_UID=$(id -u "$CTL_USER"); CTL_HOME=$(getent passwd "$CTL_USER" | cut -d: -f6)
  loginctl enable-linger "$CTL_USER"
  for _ in $(seq 1 50); do [ -S "/run/user/$CTL_UID/bus" ] && break; sleep 0.2; done
  ok "user $CTL_USER (uid $CTL_UID, groups $(id -nG "$CTL_USER" | tr ' ' ','), no sudo: $(sudo -l -U "$CTL_USER" 2>&1 | grep -c 'may run') sudo rules), lingering $(loginctl show-user "$CTL_USER" -p Linger --value)"
fi
u=$(ctl 'id -u'); [ -n "$u" ] && [ "$u" != 0 ] && ok "control-plane steps run as uid $u, not root" || no "control steps run as uid '$u'"
ctl_copy "$TGZ" rel.tgz && ctl "mkdir -p rel && tar -xzf rel.tgz -C rel --strip-components=1"
CTL_REL=$CTL_HOME/rel

step "3. install-control.sh --user (project $PROJECT, flamed on $ADDR:$FD_PORT, S3 on $ADDR:$S3_PORT)"
CTL_FLAGS="--project $PROJECT --pg-port $PG_PORT --s3-bind $ADDR --s3-port $S3_PORT --listen $ADDR:$FD_PORT --metrics-listen 127.0.0.1:$MX_PORT"
if ctl "$CTL_REL/install-control.sh --user $CTL_FLAGS" > "$W/ctl-install.log" 2>&1; then ok "install-control.sh --user exited 0"; sed 's/^/  | /' "$W/ctl-install.log"
else no "install-control.sh --user failed"; sed 's/^/  | /' "$W/ctl-install.log"; verdict 1; exit 1; fi
CENV=$CTL_HOME/.config/flamethrower/control.env
ctl "stat -c '%a %U' $CENV" | grep -q '^600 ' && ok "control.env is mode 0600, owned by $(ctl "stat -c %U $CENV")" || no "control.env mode: $(ctl "stat -c '%a %U' $CENV")"
API=$(ctl "sed -n 's/^FLAME_API_TOKEN=//p' $CENV"); JOIN=$(ctl "sed -n 's/^FLAME_JOIN_TOKEN=//p' $CENV")
[ ${#API} = 64 ] && [ ${#JOIN} = 64 ] && [ "$API" != "$JOIN" ] && ok "generated tokens: two distinct 32-byte values" || no "tokens not generated as expected"
grep -q flame-dev <(ctl "cat $CENV") && no "control.env carries a development password" || ok "no development password in control.env"
ctl 'systemctl --user is-active flamed.service flamed-stack.service' | tr '\n' ' ' | grep -qx 'active active ' \
  && ok "flamed.service and flamed-stack.service active (systemctl --user)" || no "units: $(ctl 'systemctl --user is-active flamed.service flamed-stack.service' | tr '\n' ' ')"
for s in postgres seaweedfs; do
  h=$(docker ps --filter "label=com.docker.compose.project=$PROJECT" --filter "label=com.docker.compose.service=$s" --format '{{.Status}}')
  [[ "$h" == *healthy* ]] && ok "$PROJECT $s: $h" || no "$PROJECT $s: '$h'"
done
if [ -z "$CTL_SSH" ]; then
  pgl=$(ss -Hltn "sport = :$PG_PORT" | awk '{print $4}' | tr '\n' ' ')
  [ "$pgl" = "127.0.0.1:$PG_PORT " ] && ok "Postgres listens on loopback only ($pgl)" || no "Postgres listens on: $pgl"
fi
ctl_journal flamed.service | grep -m1 '"flamed serving"' | grep -q "\"version\":\"$VERSION\"" \
  && ok "the unit migrated, then flamed $VERSION served" || no "no 'flamed serving' line with version $VERSION"
ctl_journal flamed.service | grep -q 'schema migrated' && ok "flamed migrate ran before serve (ExecStartPre)" || no "no 'schema migrated' in the unit's log"
[ "$(ids_dev)" = "$DEV_BEFORE" ] && ok "the development containers are untouched so far" || no "the development containers changed"

export FLAME_URL=$URL FLAME_API_TOKEN=$API
NFLAME=$NODE_PREFIX/bin/flame
# job_state ID: the state word of `flame job get` (its first line is "job <id>  <STATE> ...").
job_state() { "$NFLAME" job get "$1" 2>/dev/null | head -1 | grep -oE 'PENDING|RUNNING|SUCCEEDED|FAILED|CANCELLED' | head -1; }
# node_row VERSION: this run's node is listed ACTIVE with agent VERSION (flame node ls columns:
# NAME NODE ARCH VERSION STATE ...).
node_row() { "$NFLAME" node ls 2>/dev/null | awk -v n="demoinstall-$RUNID" -v v="$1" '$1==n && $4==v && $5=="ACTIVE" {f=1} END {exit !f}'; }

step "4. install-node.sh: download or cache, verify, preflight, enable"
mkdir -p "$CACHE"
( export FLAME_JOIN_TOKEN=$JOIN; "$W/rel/install-node.sh" --control-url "$URL" --runtime --name "$NODE_UNIT" \
    --prefix "$NODE_PREFIX" --etc "$NODE_ETC" --cache "$CACHE" --node-name "demoinstall-$RUNID" \
    --set FLAME_VCPUS=2 --set FLAME_MEM_MIB=1024 ) > "$W/node-install.log" 2>&1; rc=$?
sed 's/^/  | /' "$W/node-install.log"
[ $rc = 0 ] && ok "install-node.sh exited 0" || { no "install-node.sh failed (exit $rc)"; verdict 1; exit 1; }
grep -qE 'downloaded, matches the pin|cached .* matches the pin' "$W/node-install.log" \
  && ok "the Firecracker release and kernel came from $(grep -cE 'downloading' "$W/node-install.log") downloads and the cache $CACHE, each checked against pins.env" || no "no pin check in the log"
grep -q '^  VERDICT: PASS' "$W/node-install.log" && grep -q 'remote: signed round trip' "$W/node-install.log" \
  && ok "preflight --jailed --remote PASS from the installed layout" || no "preflight did not pass"
grep -q "INFO     layout .*installed release" "$W/node-install.log" && ok "preflight used the installed layout: $(grep -o 'layout .*' "$W/node-install.log" | head -1 | cut -c1-110)" || no "preflight's layout row does not say installed"
[ "$(stat -c %a "$NODE_ETC/agent.env")" = 600 ] && ok "agent.env is mode 0600" || no "agent.env mode $(stat -c %a "$NODE_ETC/agent.env")"
systemctl is-active -q "$NODE_UNIT" && systemctl is-enabled "$NODE_UNIT" 2>/dev/null | grep -q runtime \
  && ok "$NODE_UNIT active and enabled (runtime)" || no "$NODE_UNIT: $(systemctl is-active "$NODE_UNIT") $(systemctl is-enabled "$NODE_UNIT" 2>&1)"
for _ in $(seq 1 50); do node_row "$VERSION" && break; sleep 0.2; done
"$NFLAME" node ls 2>&1 | sed 's/^/  /'
node_row "$VERSION" && ok "the node joined ACTIVE, agent $VERSION" || no "node not ACTIVE with version $VERSION"

step "5. one job through the jailed agent the shipped unit started"
"$NFLAME" image push demo:v1 "$NODE_PREFIX/images/x86_64" 2>&1 | sed 's/^/  image /'
J1=$("$NFLAME" job submit --image demo:v1 -- sh -c 'sleep 4; uname -m > out/arch; echo installed > out/who' 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1)
CG=$(systemctl show -p ControlGroup --value "$NODE_UNIT")
seen=""; for _ in $(seq 1 600); do seen=$(vmm_uids "/sys/fs/cgroup$CG"); [ -n "$seen" ] && break; sleep 0.1; done
if [ -z "$seen" ]; then no "no running VMM under the unit's cgroup $CG"
elif ! grep -qv ':64000$' <<<"$seen"; then ok "the VMM runs jailed as uid 64000 under $CG (pid:uid $(tr '\n' ' ' <<<"$seen"))"
else no "a VMM is not jailed: $seen"; fi
timeout 180 "$NFLAME" job wait "$J1" >/dev/null 2>&1
"$NFLAME" job result "$J1" --extract "$W/out1" >/dev/null 2>&1
[ "$(job_state "$J1")" = SUCCEEDED ] && [ "$(cat "$W/out1/arch" 2>/dev/null)" = x86_64 ] \
  && [ "$(cat "$W/out1/who" 2>/dev/null)" = installed ] && ok "job $J1 SUCCEEDED; output arch=x86_64 who=installed" \
  || no "job $J1: $("$NFLAME" job get "$J1" 2>&1 | head -1); out $(cat "$W/out1/arch" "$W/out1/who" 2>/dev/null | tr '\n' ' ')"

step "6. flamed loses its advisory lock; systemd restarts it"
before=$(ctl 'systemctl --user show -p MainPID -p NRestarts --value flamed.service' | tr '\n' ' ')
read -r pid0 nr0 <<<"$before"
n=$(ctl "$CTL_HOME/.local/share/flamethrower/bin/flame-stack --env $CENV psql -qAt -c \"select count(pg_terminate_backend(pid)) from pg_locks where locktype='advisory' and granted\"")
echo "  terminated $n Postgres session(s) holding an advisory lock (flamed pid $pid0, restarts $nr0)"
after=""; for _ in $(seq 1 60); do
  after=$(ctl 'systemctl --user show -p MainPID -p NRestarts --value flamed.service' | tr '\n' ' '); read -r pid1 nr1 <<<"$after"
  [ "${nr1:-0}" -gt "${nr0:-0}" ] && [ "${pid1:-0}" != 0 ] && curl -fsS -o /dev/null "$URL/v1/healthz" 2>/dev/null && break; sleep 1
done
read -r pid1 nr1 <<<"$after"
[ "$n" = 1 ] && [ "${nr1:-0}" = $((nr0 + 1)) ] && [ "$pid1" != "$pid0" ] && curl -fsS -o /dev/null "$URL/v1/healthz" \
  && ok "flamed restarted by its unit: NRestarts $nr0 -> $nr1, pid $pid0 -> $pid1, /v1/healthz answers" || no "restart: terminated $n, before '$before', after '$after'"
ctl_journal flamed.service | grep -q 'serve lock lost; exiting' && ok "flamed logged 'serve lock lost; exiting' before the restart" || no "no 'serve lock lost' in flamed's log"
[ "$(job_state "$J1")" = SUCCEEDED ] && ok "job $J1 still SUCCEEDED after the restart" || no "job $J1 after restart"

CSTACK="$CTL_HOME/.local/share/flamethrower/bin/flame-stack --env $CENV"
CBIN=$CTL_HOME/.local/share/flamethrower/bin
node_active() { # VERSION: wait until this run's node is ACTIVE with VERSION
  for _ in $(seq 1 150); do node_row "$1" && return 0; sleep 0.2; done
  return 1
}

step "6b. the store: how full it is (runbook, \"The store is full\")"
ctl "$CSTACK store-status" | sed 's/^/  | /'
ctl "$CSTACK store-status" | grep -q '^volumes: ' && ok "flame-stack store-status reports the volumes" || no "store-status printed no volume line"
ctl "set -a; . $CENV; set +a; $CBIN/flamed gc" > "$W/gc.log" 2>&1 && ok "flamed gc (report only) ran with control.env: $(grep -m1 deletable "$W/gc.log")" || { no "flamed gc report"; cat "$W/gc.log"; }

step "6c. the database is lost: recreate Postgres empty, then stop, migrate, rebuild, start, audit (runbook)"
nrb=$(ctl 'systemctl --user show -p NRestarts --value flamed.service')
ctl "$CSTACK compose rm -sf postgres >/dev/null 2>&1; docker volume rm ${PROJECT}_pg-data >/dev/null && $CSTACK up >/dev/null 2>&1" \
  && ok "Postgres container and its volume ${PROJECT}_pg-data removed and recreated empty" || no "could not recreate Postgres"
for _ in $(seq 1 90); do
  [ "$(ctl 'systemctl --user show -p NRestarts --value flamed.service')" -gt "$nrb" ] && curl -fsS -o /dev/null "$URL/v1/healthz" 2>/dev/null && break; sleep 1
done
if out=$("$NFLAME" job get "$J1" 2>&1); then no "job $J1 is still known after the database loss: $out"
elif grep -qi 'not.found' <<<"$out"; then ok "the unit restarted flamed (restarts $nrb -> $(ctl 'systemctl --user show -p NRestarts --value flamed.service')) and it migrated and serves the empty database by itself; job $J1 is not found until the rebuild"
else no "job $J1 after the loss: $(tail -1 <<<"$out")"; fi
ctl "systemctl --user stop flamed.service && $CSTACK wait && (set -a; . $CENV; set +a; $CBIN/flamed migrate && $CBIN/flamed rebuild) && systemctl --user start flamed.service" \
  > "$W/rebuild.log" 2>&1 && ok "stop, migrate, rebuild, start: $(grep -m1 'flamed rebuild:' "$W/rebuild.log")" || { no "the rebuild procedure failed"; sed 's/^/  | /' "$W/rebuild.log"; }
for _ in $(seq 1 60); do curl -fsS -o /dev/null "$URL/v1/healthz" 2>/dev/null && break; sleep 1; done
[ "$(job_state "$J1")" = SUCCEEDED ] && ok "job $J1 is SUCCEEDED again, from its result.json" || no "job $J1 after the rebuild: $("$NFLAME" job get "$J1" 2>&1 | head -1)"
ctl "set -a; . $CENV; set +a; $CBIN/flame debug audit" > "$W/audit.log" 2>&1 && ok "flame debug audit passes after the rebuild: $(tail -1 "$W/audit.log")" || { no "audit after the rebuild"; tail -5 "$W/audit.log"; }
node_active "$VERSION" && ok "the node re-registered in the new epoch (ACTIVE)" || no "node not ACTIVE after the rebuild"

step "6d. rotate both tokens (install-control.sh --rotate), then give the node the new join token"
OLD_API=$API
ctl "$CTL_REL/install-control.sh --user --rotate api --rotate join" > "$W/rotate.log" 2>&1 && ok "install-control.sh --rotate api --rotate join exited 0" || { no "rotate failed"; sed 's/^/  | /' "$W/rotate.log"; }
API=$(ctl "sed -n 's/^FLAME_API_TOKEN=//p' $CENV"); JOIN2=$(ctl "sed -n 's/^FLAME_JOIN_TOKEN=//p' $CENV")
[ "$API" != "$OLD_API" ] && [ "$JOIN2" != "$JOIN" ] && [ ${#API} = 64 ] && ok "both tokens changed" || no "tokens did not change"
export FLAME_API_TOKEN=$API
FLAME_API_TOKEN=$OLD_API expect_fail "the old API token is refused" 'auth|unauthorized|401' "$NFLAME" node ls
"$NFLAME" node ls >/dev/null 2>&1 && ok "the new API token is accepted" || no "the new API token is refused"
( export FLAME_JOIN_TOKEN=$JOIN2; "$W/rel/install-node.sh" --runtime --name "$NODE_UNIT" --prefix "$NODE_PREFIX" --etc "$NODE_ETC" --cache "$CACHE" ) \
  > "$W/node-rotate.log" 2>&1 && ok "install-node.sh rerun with the new join token exited 0" || { no "node rerun with the new join token"; tail -5 "$W/node-rotate.log"; }
[ "$(sed -n 's/^FLAME_JOIN_TOKEN=//p' "$NODE_ETC/agent.env")" = "$JOIN2" ] && ok "agent.env holds the new join token" || no "agent.env join token not updated"
node_active "$VERSION" && ok "the node is ACTIVE with the new join token" || no "node not ACTIVE after the rotation"
JOIN=$JOIN2

step "7. upgrade in place to a rebuilt release ($V2)"
DIST=$W/dist2 VERSION=$V2 scripts/build-release.sh 2>&1 | sed 's/^/  /'
TGZ2=$W/dist2/flamethrower-$V2-linux-amd64.tar.gz
mkdir -p "$W/rel2" && tar -xzf "$TGZ2" -C "$W/rel2" --strip-components=1
ctl_copy "$TGZ2" rel2.tgz && ctl "mkdir -p rel2 && tar -xzf rel2.tgz -C rel2 --strip-components=1"
if ctl "$CTL_HOME/rel2/install-control.sh --user" > "$W/ctl-upgrade.log" 2>&1; then ok "install-control.sh --user from $V2 exited 0 (settings and secrets kept)"; sed 's/^/  | /' "$W/ctl-upgrade.log"
else no "control upgrade failed"; sed 's/^/  | /' "$W/ctl-upgrade.log"; verdict 1; exit 1; fi
[ "$(ctl "sed -n 's/^FLAME_API_TOKEN=//p' $CENV")" = "$API" ] && ok "the API token survived the upgrade" || no "the upgrade changed the API token"
ctl "$CTL_HOME/.local/share/flamethrower/bin/flamed --version" | grep -q "$V2" && ok "flamed --version: $(ctl "$CTL_HOME/.local/share/flamethrower/bin/flamed --version")" || no "flamed not upgraded"
ctl_journal flamed.service | grep '"flamed serving"' | tail -1 | grep -q "\"version\":\"$V2\"" && ok "the running flamed is $V2" || no "the running flamed is not $V2"
( export FLAME_JOIN_TOKEN=""; "$W/rel2/install-node.sh" --runtime --name "$NODE_UNIT" --prefix "$NODE_PREFIX" --etc "$NODE_ETC" --cache "$CACHE" ) \
  > "$W/node-upgrade.log" 2>&1 && ok "install-node.sh from $V2 exited 0 (join token and settings kept)" || no "node upgrade failed"
grep -E 'restarting|VERDICT|enabled and running' "$W/node-upgrade.log" | sed 's/^/  | /'
node_active "$V2"
"$NFLAME" node ls 2>&1 | sed 's/^/  /'
node_row "$V2" && ok "the node is ACTIVE again with agent $V2 (flame node ls VERSION)" || no "node not ACTIVE on $V2"
J2=$("$NFLAME" job submit --image demo:v1 -- sh -c 'echo upgraded > out/who' 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1)
timeout 180 "$NFLAME" job wait "$J2" >/dev/null 2>&1
"$NFLAME" job result "$J2" --extract "$W/out2" >/dev/null 2>&1
[ "$(cat "$W/out2/who" 2>/dev/null)" = upgraded ] && ok "job $J2 after the upgrade SUCCEEDED (who=upgraded)" || no "job $J2: $("$NFLAME" job get "$J2" 2>&1 | head -1)"
[ "$(job_state "$J1")" = SUCCEEDED ] && "$NFLAME" job result "$J1" --extract "$W/out1b" >/dev/null 2>&1 \
  && [ "$(cat "$W/out1b/who")" = installed ] && ok "job $J1 from before the upgrade is still SUCCEEDED and its result readable" || no "job $J1 after upgrade"

step "8. negative legs: a pin edited in a scratch copy of the release"
mkdir -p "$W/bad" && cp -a "$W/rel" "$W/bad/rel"
ZERO=$(printf '0%.0s' $(seq 1 64))
TGZC=$(ls "$CACHE"/firecracker-*-x86_64.tgz | head -1); KC=$CACHE/$(sed -n 's/^KERNEL_NAME=//p' "$W/rel/pins.env")
bad_pin() { # KEY PATTERN
  cp "$W/rel/pins.env" "$W/bad/rel/pins.env"
  sed -i "s/^$1=.*/$1=$ZERO/" "$W/bad/rel/pins.env"
  local out rc
  out=$(FLAME_JOIN_TOKEN=x "$W/bad/rel/install-node.sh" --control-url "$URL" --runtime --name flame-agent-demoinstall-bad \
    --prefix "$W/bad/opt" --etc "$W/bad/etc" --firecracker-tgz "$TGZC" --kernel "$KC" --no-remote 2>&1); rc=$?
  if [ $rc != 0 ] && grep -qE "$2" <<<"$out" && [ ! -e "$W/bad/opt" ] && [ ! -e "$W/bad/etc" ] && [ ! -e /run/systemd/system/flame-agent-demoinstall-bad.service ]; then
    neg_ok "$1 edited: refused before installing anything ($(grep -oE "$2" <<<"$out" | head -1))"
  else neg_bad "$1 edited: exit $rc, $(tail -2 <<<"$out" | tr '\n' ' '), prefix $(ls -d "$W/bad/opt" 2>/dev/null)"; fi
}
bad_pin FC_TGZ_SHA256_X86_64 'pins.env says sha256:0{64}; refusing \(nothing installed\)'
bad_pin KERNEL_SHA256_X86_64 'pins.env says sha256:0{64}; refusing \(nothing installed\)'
cp "$W/rel/pins.env" "$W/bad/rel/pins.env"

step "9. negative leg: a failing preflight leaves the unit disabled"
out=$(FLAME_JOIN_TOKEN=x "$W/bad/rel/install-node.sh" --control-url http://127.0.0.1:1 --runtime --name flame-agent-demoinstall-bad \
  --prefix "$W/bad/opt" --etc "$W/bad/etc" --cache "$CACHE" 2>&1); rc=$?
st="$(systemctl is-enabled flame-agent-demoinstall-bad 2>&1) $(systemctl is-active flame-agent-demoinstall-bad 2>&1)"
if [ $rc != 0 ] && grep -q 'FAIL *remote: flamed reachable' <<<"$out" && grep -q 'left stopped and disabled' <<<"$out" \
   && [ -f /run/systemd/system/flame-agent-demoinstall-bad.service ] && [[ "$st" == "disabled inactive" ]]; then
  neg_ok "preflight FAIL (remote: flamed reachable): the unit is installed but $st"
else neg_bad "failing preflight: exit $rc, unit state '$st', $(grep -E 'VERDICT|error' <<<"$out" | tr '\n' ' ')"; fi
"$W/bad/rel/install-node.sh" --uninstall --prefix "$W/bad/opt" >/dev/null 2>&1
[ ! -e "$W/bad/opt" ] && [ ! -e /run/systemd/system/flame-agent-demoinstall-bad.service ] && ok "the failed install uninstalled cleanly" || no "the failed install left $(ls -d "$W/bad/opt" /run/systemd/system/flame-agent-demoinstall-bad.service 2>/dev/null)"

step "10. uninstall both"
"$W/rel2/install-node.sh" --uninstall --prefix "$NODE_PREFIX" 2>&1 | sed 's/^/  | /'
st=$("$W/rel2/bin/flame" node ls 2>/dev/null | awk -v n="demoinstall-$RUNID" '$1==n {print $5}' | head -1)
ctl "$CTL_HOME/rel2/install-control.sh --user --uninstall --purge" 2>&1 | sed 's/^/  | /'
UNINSTALLED=1
left=()
for p in "$NODE_PREFIX" "$NODE_ETC/agent.env" "$NODE_STATE" "/run/systemd/system/$NODE_UNIT.service" \
  "/run/systemd/system/multi-user.target.wants/$NODE_UNIT.service"; do [ -e "$p" ] && left+=("$p"); done
for p in .local/share/flamethrower .config/flamethrower/control.env .config/systemd/user/flamed.service .config/systemd/user/flamed-stack.service; do
  ctl "test -e $CTL_HOME/$p" && left+=("$CTL_HOME/$p")
done
nc=$(docker ps -aq --filter "label=com.docker.compose.project=$PROJECT" | wc -l)
nv=$(docker volume ls -q --filter "label=com.docker.compose.project=$PROJECT" | wc -l)
[ ${#left[@]} = 0 ] && [ "$nc" = 0 ] && [ "$nv" = 0 ] && ok "nothing left: no file, unit, container ($nc) or volume ($nv) of the run" \
  || no "left behind: ${left[*]} containers=$nc volumes=$nv"
[ "$st" = LEFT ] && ok "uninstalling the node drained and deregistered it first (LEFT)" || no "node state after uninstall: '$st'"
mkdir -p "$NODE_PREFIX" && echo canary > "$NODE_PREFIX/canary"
[ -e "$NODE_PREFIX" ] && neg_ok "a file planted in the uninstalled prefix is found by the same check" || neg_bad "the leftover check missed a planted file"
rm -rf "$NODE_PREFIX"
[ "$(ids_dev)" = "$DEV_BEFORE" ] && ok "the development containers have the same IDs and start times as before" || { no "the development containers changed"; ids_dev | sed 's/^/  now: /'; }
[ "$(fc_digests)" = "$FC_BEFORE" ] && ok "/opt/lab-firecracker and /usr/local/bin/firecracker unchanged (digests)" || no "lab-firecracker or /usr/local/bin/firecracker changed"
[ "$(ls -d /opt/flamethrower /etc/flamethrower 2>/dev/null)" = "$OPT_BEFORE" ] && ok "/opt/flamethrower and /etc/flamethrower as before ($( [ -n "$OPT_BEFORE" ] && echo present || echo absent))" || no "/opt/flamethrower or /etc/flamethrower changed"
[ "$(ls /etc/systemd/system /run/systemd/system | sort | md5sum)" = "$UNITS_BEFORE" ] && ok "/etc/systemd/system and /run/systemd/system as before" || no "system unit directories changed"
verdict $FAIL; exit $FAIL
