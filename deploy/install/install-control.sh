#!/usr/bin/env bash
# install-control.sh — install Flamethrower's control plane from a release directory
# (PLAN.md D39): flamed under systemd, its stores under Docker Compose.
#
#   ./install-control.sh --user   [options]   no root: ~/.local/share/flamethrower,
#                                             ~/.config/flamethrower, systemctl --user
#   ./install-control.sh --system [options]   root: /opt/flamethrower, /etc/flamethrower,
#                                             a system unit
#   ./install-control.sh --user|--system --uninstall [--purge]
#
# What it does: checks the release (SHA256SUMS), that Docker answers, and in --user mode
# that the user manager answers and whether lingering is on (off: it says how to turn it
# on and carries on; the units then stop at logout). Installs flamed, flame, flame-stack
# and the production compose file under the prefix; writes the environment file
# control.env (mode 0600) with generated passwords and tokens unless one exists, which is
# kept; installs two units: NAME-stack.service (`flame-stack up`: Postgres and SeaweedFS,
# returning when both are healthy) and NAME.service (waits for the health checks, runs
# `flamed migrate`, then `flamed serve`; restarts two seconds after any exit). Starts both
# and waits for flamed's /v1/healthz. Prints what a node needs to join.
# Rerunning upgrades in place: binaries replaced, settings kept unless given again, flamed
# restarted (and the stores, only when the compose file changed). --uninstall stops and
# disables both units, removes the stores' containers (data volumes kept unless --purge)
# and every file the manifest <prefix>/.install-manifest-control lists, nothing else.
#
# Options (defaults in brackets):
#   --prefix DIR           [/opt/flamethrower | ~/.local/share/flamethrower]
#   --config-dir DIR       [/etc/flamethrower | ~/.config/flamethrower]
#   --unit-dir DIR         [/etc/systemd/system | ~/.config/systemd/user]
#   --name NAME            unit names NAME.service, NAME-stack.service [flamed]
#   --listen ADDR          FLAME_LISTEN, the address flamed binds [127.0.0.1:7700]
#   --advertise URL        FLAME_ADVERTISED_URL, what nodes and the CLI dial [http://LISTEN]
#   --s3-bind ADDR         FLAME_S3_BIND, the address the S3 endpoint listens on [127.0.0.1]
#   --s3-port N            [38333]
#   --s3-advertise URL     FLAME_S3_ADVERTISED_ENDPOINT, what signed URLs carry [http://S3-BIND:S3-PORT]
#   --pg-port N            Postgres, on loopback only [35432]
#   --metrics-listen ADDR  [127.0.0.1:37790]
#   --project NAME         Compose project [flamethrower-prod]; "flamethrower" is refused
#   --compose-bin FILE     a docker-compose (v2) binary to install as <prefix>/bin/docker-compose
#                          and use instead of `docker compose`: for a host whose Docker has
#                          no Compose plugin and whose operator cannot install one
#   --set KEY=VALUE        any other control.env setting (repeatable)
#   --rotate api|join      write a new random API or join token into control.env and
#                          restart flamed (repeatable; an existing install only)
#   --no-start             install, do not start
#   --uninstall [--purge]  remove; --purge also deletes the stores' data volumes
# Tokens: FLAME_JOIN_TOKEN and FLAME_API_TOKEN from the environment are used on the first
# install; otherwise they are generated. They live only in control.env.
set -euo pipefail
LOG_TAG=install-control
SELF=$0
# shellcheck source=deploy/install/install-lib.sh
. "$(dirname "$(readlink -f "$0")")/install-lib.sh"

MODE="" PREFIX="" CONF="" UNIT_DIR="" NAME=flamed NO_START="" UNINSTALL="" PURGE="" ROTATE=() COMPOSE_BIN=""
declare -A OV=()   # explicit settings: control.env key -> value
SETS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --system) MODE=system; shift ;;
    --user) MODE=user; shift ;;
    --prefix) PREFIX=$2; shift 2 ;;
    --config-dir) CONF=$2; shift 2 ;;
    --unit-dir) UNIT_DIR=$2; shift 2 ;;
    --name) NAME=$2; shift 2 ;;
    --listen) OV[FLAME_LISTEN]=$2; shift 2 ;;
    --advertise) OV[FLAME_ADVERTISED_URL]=$2; shift 2 ;;
    --s3-bind) OV[FLAME_S3_BIND]=$2; shift 2 ;;
    --s3-port) OV[FLAME_S3_PORT]=$2; shift 2 ;;
    --s3-advertise) OV[FLAME_S3_ADVERTISED_ENDPOINT]=$2; shift 2 ;;
    --pg-port) OV[FLAME_PG_PORT]=$2; shift 2 ;;
    --metrics-listen) OV[FLAME_METRICS_LISTEN]=$2; shift 2 ;;
    --project) OV[FLAME_STACK_PROJECT]=$2; shift 2 ;;
    --compose-bin) COMPOSE_BIN=$2; shift 2 ;;
    --set) SETS+=("$2"); shift 2 ;;
    --rotate) case "$2" in api|join) ROTATE+=("$2") ;; *) die "--rotate api|join" ;; esac; shift 2 ;;
    --no-start) NO_START=1; shift ;;
    --uninstall) UNINSTALL=1; shift ;;
    --purge) PURGE=1; shift ;;
    -h|--help) sed -n '2,47p' "$SELF"; exit 0 ;;
    *) die "unknown option $1 (--help)" ;;
  esac
done
for kv in "${SETS[@]}"; do
  case "$kv" in FLAME_*=*) OV[${kv%%=*}]=${kv#*=} ;; *) die "--set $kv: want FLAME_KEY=VALUE" ;; esac
done
[ "${OV[FLAME_STACK_PROJECT]:-}" != flamethrower ] || die "--project flamethrower is the development stack (compose.yaml); choose another"

case "$MODE" in
  system)
    [ "$(id -u)" = 0 ] || die "--system needs root; without root use --user"
    PREFIX=${PREFIX:-/opt/flamethrower}; CONF=${CONF:-/etc/flamethrower}; UNIT_DIR=${UNIT_DIR:-/etc/systemd/system}
    SYSTEMCTL=systemctl JOURNAL=journalctl
    SRC_UNITS=deploy/systemd ;;
  user)
    [ "$(id -u)" != 0 ] || die "--user installs for an unprivileged user; as root use --system"
    PREFIX=${PREFIX:-$HOME/.local/share/flamethrower}; CONF=${CONF:-$HOME/.config/flamethrower}
    UNIT_DIR=${UNIT_DIR:-$HOME/.config/systemd/user}
    export XDG_RUNTIME_DIR=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}
    SYSTEMCTL="systemctl --user" JOURNAL="journalctl --user"
    SRC_UNITS=deploy/systemd/user ;;
  *) die "say --system or --user" ;;
esac
for p in "$PREFIX" "$CONF" "$UNIT_DIR"; do
  case "$p" in /*) ;; *) die "$p: paths must be absolute" ;; esac
  case "$p" in *" "*) die "$p: paths must not contain spaces" ;; esac
done
PREFIX=$(realpath -m "$PREFIX"); CONF=$(realpath -m "$CONF"); UNIT_DIR=$(realpath -m "$UNIT_DIR")
case "$PREFIX" in
  /opt/lab-firecracker|/opt/lab-firecracker/*) die "$PREFIX belongs to lab-tools (PLAN.md 6.1)" ;;
  /|/usr|/usr/*|/bin|/sbin|/etc|/var|/opt|/root|/home|/tmp|"$HOME") die "--prefix $PREFIX: give a directory of its own" ;;
esac
MANIFEST=$PREFIX/.install-manifest-control
ENVF=$CONF/control.env
STACK=$NAME-stack
RUNTIME=""; case "$UNIT_DIR" in /run/*) RUNTIME=1 ;; esac

if [ -n "$UNINSTALL" ]; then
  [ -f "$MANIFEST" ] || die "no install manifest at $MANIFEST (give the same mode and --prefix as the install)"
  say "uninstalling the control plane installed under $PREFIX"
  # The environment file the install wrote, wherever --config-dir put it.
  recorded=$(awk '$1=="f" && $2 ~ /\/control\.env$/ {print $2}' "$MANIFEST" | head -1)
  [ -n "$recorded" ] && ENVF=$recorded
  $SYSTEMCTL stop "$NAME.service" "$STACK.service" >/dev/null 2>&1 || true
  if [ -x "$PREFIX/bin/flame-stack" ] && [ -f "$ENVF" ]; then
    # Fail closed: flame-stack and control.env are what removes the stores. If that fails
    # (Docker not answering, a container that will not stop), stop here with the install
    # still in place, so the same command can be run again once the cause is fixed.
    if [ -n "$PURGE" ]; then
      "$PREFIX/bin/flame-stack" --env "$ENVF" --yes purge \
        || die "the stores could not be removed (flame-stack purge failed); the install under $PREFIX is kept: fix the cause and run the same command again"
      say "stores removed with their data volumes (--purge)"
    else
      "$PREFIX/bin/flame-stack" --env "$ENVF" down \
        || die "the stores' containers could not be removed (flame-stack down failed); the install under $PREFIX is kept: fix the cause and run the same command again"
      say "stores' containers removed; data volumes kept (--purge deletes them)"
    fi
  fi
  uninstall_manifest
  say "done"
  exit 0
fi

RELEASE=$(release_root "$SELF")
VERSION=$(cat "$RELEASE/VERSION")
say "release $VERSION from $RELEASE ($MODE mode)"
(cd "$RELEASE" && sha256sum --quiet -c SHA256SUMS) || die "the release's files do not match its SHA256SUMS"
docker info >/dev/null 2>&1 || die "cannot use Docker as $(id -un): the stores run under Docker Compose (user mode: be in the docker group)"
if [ -n "$COMPOSE_BIN" ]; then
  if [ ! -f "$COMPOSE_BIN" ] || [ ! -x "$COMPOSE_BIN" ]; then die "--compose-bin $COMPOSE_BIN: not an executable file"; fi
  "$COMPOSE_BIN" version >/dev/null 2>&1 || die "--compose-bin $COMPOSE_BIN: '$COMPOSE_BIN version' fails; give a docker-compose v2 binary for $(uname -m)"
  say "Compose: $("$COMPOSE_BIN" version 2>/dev/null | head -1) from $COMPOSE_BIN, installed as $PREFIX/bin/docker-compose"
elif [ -x "$PREFIX/bin/docker-compose" ]; then
  say "Compose: keeping $PREFIX/bin/docker-compose ($("$PREFIX/bin/docker-compose" version 2>/dev/null | head -1))"
elif ! docker compose version >/dev/null 2>&1; then
  die "docker compose (v2) is not available: install Docker's Compose plugin (root), or without root download the docker-compose binary for $(uname -m) from https://github.com/docker/compose/releases and pass --compose-bin FILE"
fi
if [ "$MODE" = user ]; then
  $SYSTEMCTL show-environment >/dev/null 2>&1 || die "systemctl --user does not answer (XDG_RUNTIME_DIR=$XDG_RUNTIME_DIR); log in, or have lingering enabled"
  linger=$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null || echo unknown)
  if [ "$linger" = yes ]; then
    say "lingering is on for $(id -un): the units run without a login and start at boot"
  else
    say "WARNING: lingering is $linger for $(id -un): the units stop when you log out and do not start at boot."
    say "         Someone with root runs once: loginctl enable-linger $(id -un)"
  fi
fi
prefix_is_ours "$PREFIX"
FIRST=1; [ -f "$MANIFEST" ] && FIRST=""

# --- files ---
WORK=$(mktemp -d /tmp/flamethrower-install-control.XXXXXX)
trap 'rm -rf "$WORK"' EXIT
compose_changed=1
[ -f "$PREFIX/compose/compose.yaml" ] && cmp -s "$PREFIX/compose/compose.yaml" "$RELEASE/compose/compose.yaml" && compose_changed=""
mkdir_own d "$PREFIX" 0755
for b in flamed flame flame-stack; do put_file "$RELEASE/bin/$b" "$PREFIX/bin/$b" 0755; done
if [ -n "$COMPOSE_BIN" ]; then put_file "$COMPOSE_BIN" "$PREFIX/bin/docker-compose" 0755; fi
put_file "$RELEASE/compose/compose.yaml" "$PREFIX/compose/compose.yaml" 0644
put_file "$RELEASE/VERSION" "$PREFIX/VERSION" 0644
mkdir_own d "$CONF" 0700

# --- control.env: generated once, then kept; explicit settings applied ---
if [ ! -e "$ENVF" ]; then
  (umask 077; cp "$RELEASE/deploy/systemd/control.env.example" "$ENVF")
  man_add f "$ENVF"
  env_set "$ENVF" FLAME_PG_PASSWORD "$(token)"
  env_set "$ENVF" FLAME_S3_SECRET_KEY "$(token)"
  env_set "$ENVF" FLAME_JOIN_TOKEN "${FLAME_JOIN_TOKEN:-$(token)}"
  env_set "$ENVF" FLAME_API_TOKEN "${FLAME_API_TOKEN:-$(token)}"
  say "wrote $ENVF (0600) with generated passwords and tokens"
elif ! owned "$ENVF"; then
  say "$ENVF exists and is not ours: keeping it, setting only the values given"
else
  say "keeping $ENVF (secrets unchanged)"
fi
chmod 0600 "$ENVF"
for k in "${!OV[@]}"; do env_set "$ENVF" "$k" "${OV[$k]}"; done
for r in "${ROTATE[@]}"; do
  [ -z "$FIRST" ] || die "--rotate needs an existing install"
  k=FLAME_API_TOKEN; [ "$r" = join ] && k=FLAME_JOIN_TOKEN
  env_set "$ENVF" "$k" "$(token)"
  say "rotated $k: the new value is in $ENVF; flamed restarts below"
  if [ "$r" = join ]; then say "every node needs the new join token: rerun install-node.sh there with FLAME_JOIN_TOKEN set"; fi
done
g() { env_get "$ENVF" "$1"; }
# Derived settings follow the values they come from.
env_set "$ENVF" FLAME_PG_URL "postgres://flame:$(g FLAME_PG_PASSWORD)@127.0.0.1:$(g FLAME_PG_PORT)/flame?sslmode=disable"
s3dial=$(g FLAME_S3_BIND); [ "$s3dial" = 0.0.0.0 ] && s3dial=127.0.0.1
env_set "$ENVF" FLAME_S3_ENDPOINT "http://$s3dial:$(g FLAME_S3_PORT)"
if [ -n "$FIRST" ] || [ -n "${OV[FLAME_S3_BIND]:-}${OV[FLAME_S3_PORT]:-}" ]; then
  [ -n "${OV[FLAME_S3_ADVERTISED_ENDPOINT]:-}" ] || env_set "$ENVF" FLAME_S3_ADVERTISED_ENDPOINT "http://$s3dial:$(g FLAME_S3_PORT)"
fi
if [ -n "$FIRST" ] || [ -n "${OV[FLAME_LISTEN]:-}" ]; then
  [ -n "${OV[FLAME_ADVERTISED_URL]:-}" ] || env_set "$ENVF" FLAME_ADVERTISED_URL "http://$(g FLAME_LISTEN)"
fi
for k in FLAME_PG_PASSWORD FLAME_S3_SECRET_KEY FLAME_JOIN_TOKEN FLAME_API_TOKEN; do
  case "$(g $k)" in ""|replace-me) die "$ENVF: $k is not set" ;; esac
done
[ "$(g FLAME_STACK_PROJECT)" != flamethrower ] || die "$ENVF: FLAME_STACK_PROJECT=flamethrower is the development stack"

# --- units ---
render() { # SRC DEST
  sed -e "s|%h/.local/share/flamethrower|$PREFIX|g" -e "s|%h/.config/flamethrower|$CONF|g" \
      -e "s|/opt/flamethrower|$PREFIX|g" -e "s|/etc/flamethrower|$CONF|g" \
      -e "s|flamed-stack.service|$STACK.service|g" "$1" > "$2"
}
render "$RELEASE/$SRC_UNITS/flamed-stack.service" "$WORK/stack"
render "$RELEASE/$SRC_UNITS/flamed.service" "$WORK/flamed"
put_file "$WORK/stack" "$UNIT_DIR/$STACK.service" 0644
put_file "$WORK/flamed" "$UNIT_DIR/$NAME.service" 0644
man_add u "$NAME.service"
man_add u "$STACK.service"
$SYSTEMCTL daemon-reload
say "installed $VERSION: $PREFIX, $ENVF, $UNIT_DIR/{$NAME,$STACK}.service"

if [ -n "$NO_START" ]; then say "--no-start: units installed, not enabled"; exit 0; fi
en=(enable); [ -n "$RUNTIME" ] && en=(enable --runtime)
$SYSTEMCTL "${en[@]}" "$STACK.service" "$NAME.service" >/dev/null 2>&1 || die "$SYSTEMCTL ${en[*]} failed"
if [ -n "$compose_changed" ] && $SYSTEMCTL is-active -q "$STACK.service"; then
  say "the compose file changed: restarting $STACK.service"
  $SYSTEMCTL restart "$STACK.service"
fi
say "starting $STACK.service (Postgres, SeaweedFS; waits for their health checks)"
$SYSTEMCTL start "$STACK.service" || die "$STACK.service failed: $JOURNAL -u $STACK.service"
if $SYSTEMCTL is-active -q "$NAME.service"; then
  say "restarting $NAME.service on the new binaries"
  $SYSTEMCTL restart "$NAME.service"
else
  $SYSTEMCTL start "$NAME.service"
fi
listen=$(g FLAME_LISTEN); host=${listen%:*}; [ "$host" = 0.0.0.0 ] && host=127.0.0.1
for _ in $(seq 1 120); do
  curl -fsS -o /dev/null "http://$host:${listen##*:}/v1/healthz" 2>/dev/null && break
  sleep 1
done
curl -fsS -o /dev/null "http://$host:${listen##*:}/v1/healthz" \
  || die "flamed did not answer http://$listen/v1/healthz within 120 s: $JOURNAL -u $NAME.service"
say "flamed $VERSION is serving on $listen ($("$PREFIX/bin/flamed" --version))"
say "nodes and the CLI dial $(g FLAME_ADVERTISED_URL); signed URLs carry $(g FLAME_S3_ADVERTISED_ENDPOINT)"
say "tokens are in $ENVF (FLAME_JOIN_TOKEN for nodes, FLAME_API_TOKEN for the CLI)"
say "add a node (as root on it, from the release): FLAME_JOIN_TOKEN=... FLAME_API_TOKEN=... ./install-node.sh --control-url $(g FLAME_ADVERTISED_URL)"
