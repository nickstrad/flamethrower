#!/usr/bin/env bash
# install-node.sh — install a Flamethrower node from a release directory (PLAN.md D35).
#
# Run as root on the node, from the unpacked release (make release builds one):
#
#   FLAME_JOIN_TOKEN=... FLAME_API_TOKEN=... ./install-node.sh --control-url http://HOST:7700
#   ./install-node.sh --uninstall
#
# What it does, in order:
#   1. Gets the pinned Firecracker release tarball and guest kernel (download, or the paths
#      given with --firecracker-tgz and --kernel), and checks every artifact against the
#      release's pins.env: the tarball, the firecracker and jailer binaries in it, the kernel,
#      the release's own rootfs and binaries (SHA256SUMS). Any mismatch: it stops here,
#      before anything is installed.
#   2. Installs under --prefix (default /opt/flamethrower): bin/{flame,flame-agent,
#      firecracker,jailer}, pins.env, images/x86_64/{vmlinux,rootfs.ext4,image.json}; the
#      state directory /var/lib/flamethrower/<state> (0700); the VM slot-lock directory; the
#      environment file <etc>/agent.env (0600: join token, control URL) and the unit
#      <unit-dir>/<name>.service.
#   3. Runs `flame preflight --jailed` from the installed layout, with `--remote` against
#      the control URL (needs FLAME_API_TOKEN in the environment; --no-remote checks only
#      that flamed answers /v1/healthz). The unit is enabled and started only when the
#      verdict is PASS; otherwise it is left (or put) stopped and disabled and the script
#      exits 1.
# Rerunning is safe: files are replaced, the join token and settings already in agent.env
# are kept unless given again, and a running agent is restarted on the new binaries (the
# upgrade path). --uninstall stops and disables the unit (the agent drains and leaves) and
# removes what the manifest <prefix>/.install-manifest-node lists, nothing else. It never touches /opt/lab-firecracker or
# /usr/local/bin/firecracker.
#
# Options:
#   --control-url URL       flamed's advertised URL (FLAME_URL in agent.env); required on
#                           the first install
#   --join-token-file FILE  the join token (or FLAME_JOIN_TOKEN in the environment)
#   --prefix DIR            /opt/flamethrower
#   --etc DIR               /etc/flamethrower
#   --unit-dir DIR          /etc/systemd/system
#   --runtime               unit in /run/systemd/system, enabled --runtime (gone at reboot)
#   --name NAME             unit name (default flame-agent); state /var/lib/flamethrower/agent
#                           for the default name, /var/lib/flamethrower/NAME otherwise
#   --node-name NAME        FLAME_NODE_NAME (default: the host name)
#   --set KEY=VALUE         any other agent.env setting, e.g. FLAME_VCPUS=2 (repeatable)
#   --firecracker-tgz PATH  offline: the pinned release tarball, already downloaded
#   --kernel PATH           offline: the pinned guest kernel, already downloaded
#   --cache DIR             where downloads are kept (default /var/cache/flamethrower,
#                           removed by --uninstall; a DIR you name is yours and kept)
#   --no-remote             do not run preflight --remote (only GET /v1/healthz)
#   --no-start              install and preflight, but leave the unit disabled
#   --uninstall             remove this install
set -euo pipefail
LOG_TAG=install-node
RELEASE=""
SELF=$0
# shellcheck source=deploy/install/install-lib.sh
. "$(dirname "$(readlink -f "$0")")/install-lib.sh"

PREFIX=/opt/flamethrower ETC=/etc/flamethrower UNIT_DIR=/etc/systemd/system NAME=flame-agent
URL="" TOKEN_FILE="" NODE_NAME="" TGZ="" KERNEL="" CACHE="" RUNTIME="" NO_REMOTE="" NO_START="" UNINSTALL=""
SETS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --control-url) URL=$2; shift 2 ;;
    --join-token-file) TOKEN_FILE=$2; shift 2 ;;
    --prefix) PREFIX=$2; shift 2 ;;
    --etc) ETC=$2; shift 2 ;;
    --unit-dir) UNIT_DIR=$2; shift 2 ;;
    --runtime) RUNTIME=1; UNIT_DIR=/run/systemd/system; shift ;;
    --name) NAME=$2; shift 2 ;;
    --node-name) NODE_NAME=$2; shift 2 ;;
    --set) SETS+=("$2"); shift 2 ;;
    --firecracker-tgz) TGZ=$2; shift 2 ;;
    --kernel) KERNEL=$2; shift 2 ;;
    --cache) CACHE=$2; shift 2 ;;
    --no-remote) NO_REMOTE=1; shift ;;
    --no-start) NO_START=1; shift ;;
    --uninstall) UNINSTALL=1; shift ;;
    -h|--help) sed -n '2,52p' "$SELF"; exit 0 ;;
    *) die "unknown option $1 (--help)" ;;
  esac
done
[ "$(id -u)" = 0 ] || die "run as root: the agent runs as root (the jailer needs it) and this installs a system unit"
for p in "$PREFIX" "$ETC" "$UNIT_DIR"; do
  case "$p" in /*) ;; *) die "$p: paths must be absolute" ;; esac
  case "$p" in *" "*) die "$p: paths must not contain spaces" ;; esac
done
PREFIX=$(realpath -m "$PREFIX"); ETC=$(realpath -m "$ETC"); UNIT_DIR=$(realpath -m "$UNIT_DIR")
case "$PREFIX" in
  /opt/lab-firecracker|/opt/lab-firecracker/*) die "$PREFIX belongs to lab-tools and is never modified (PLAN.md 6.1)" ;;
  /|/usr|/usr/*|/bin|/sbin|/etc|/var|/opt|/root|/home|/tmp) die "--prefix $PREFIX: give a directory of its own" ;;
esac
case "$UNIT_DIR" in /run/*) RUNTIME=1 ;; esac
SYSTEMCTL=systemctl
MANIFEST=$PREFIX/.install-manifest-node
UNIT_FILE=$UNIT_DIR/$NAME.service
if [ "$NAME" = flame-agent ]; then STATE_REL=flamethrower/agent; else STATE_REL=flamethrower/$NAME; fi
STATE=/var/lib/$STATE_REL
SLOTS=/run/lock/flamethrower-vm-slots
ENVF=$ETC/agent.env

if [ -n "$UNINSTALL" ]; then
  [ -f "$MANIFEST" ] || die "no install manifest at $MANIFEST: nothing of ours under $PREFIX (give the same --prefix as the install)"
  say "uninstalling the node installed under $PREFIX"
  uninstall_manifest
  say "done"
  exit 0
fi

RELEASE=$(release_root "$SELF")
VERSION=$(cat "$RELEASE/VERSION")
say "release $VERSION from $RELEASE"
[ "$(uname -m)" = x86_64 ] || die "Flamethrower nodes are x86_64 only (PLAN.md D26), not $(uname -m)"
prefix_is_ours "$PREFIX"
FIRST=1; [ -f "$MANIFEST" ] && FIRST=""
[ -n "$URL" ] || [ -z "$FIRST" ] || die "--control-url is required on the first install"

# --- 1. get and verify every artifact, before installing anything ---
WORK=$(mktemp -d /tmp/flamethrower-install-node.XXXXXX)
trap 'rm -rf "$WORK"' EXIT
FC_VERSION=$(pin FC_VERSION)
need_pin() { local v; v=$(pin "$1"); [ -n "$v" ] || die "pins.env has no $1"; echo "$v"; }
TGZ_SHA=$(need_pin FC_TGZ_SHA256_X86_64); FC_SHA=$(need_pin FC_BIN_SHA256_X86_64)
JAILER_SHA=$(need_pin JAILER_BIN_SHA256_X86_64); KERNEL_SHA=$(need_pin KERNEL_SHA256_X86_64)
KERNEL_NAME=$(need_pin KERNEL_NAME); FC_CI_URL=$(need_pin FC_CI_URL)
OWN_CACHE=""
if [ -z "$CACHE" ]; then CACHE=/var/cache/flamethrower; OWN_CACHE=1; fi

# fetch NAME URL SHA OFFLINE-PATH: prints the path of a verified copy (cache or offline).
fetch() {
  local name=$1 url=$2 sha=$3 offline=$4 dest
  if [ -n "$offline" ]; then
    [ -f "$offline" ] || die "$name: $offline does not exist"
    sha_ok "$offline" "$sha" || die "$name: $offline has sha256:$(sha_of "$offline"), pins.env says sha256:$sha; refusing (nothing installed)"
    say "$name: $offline matches the pin (offline)" >&2
    echo "$offline"; return
  fi
  dest=$CACHE/$(basename "$url")
  if sha_ok "$dest" "$sha"; then say "$name: cached $dest matches the pin" >&2; echo "$dest"; return; fi
  mkdir -p "$CACHE"
  say "$name: downloading $url" >&2
  curl -fsSL --retry 3 -o "$dest.part" "$url" || { rm -f "$dest.part"; die "$name: download failed: $url"; }
  if ! sha_ok "$dest.part" "$sha"; then
    local got; got=$(sha_of "$dest.part"); rm -f "$dest.part"
    die "$name: $url has sha256:$got, pins.env says sha256:$sha; refusing (nothing installed)"
  fi
  mv -f "$dest.part" "$dest"
  say "$name: downloaded, matches the pin" >&2
  echo "$dest"
}
cache_existed=""; [ -d "$CACHE" ] && cache_existed=1
TGZ_PATH=$(fetch "firecracker $FC_VERSION release" \
  "https://github.com/firecracker-microvm/firecracker/releases/download/$FC_VERSION/firecracker-$FC_VERSION-x86_64.tgz" "$TGZ_SHA" "$TGZ")
tar -xzf "$TGZ_PATH" -C "$WORK" || die "cannot unpack $TGZ_PATH"
FC_BIN=$WORK/release-$FC_VERSION-x86_64/firecracker-$FC_VERSION-x86_64
JAILER_BIN=$WORK/release-$FC_VERSION-x86_64/jailer-$FC_VERSION-x86_64
sha_ok "$FC_BIN" "$FC_SHA" || die "firecracker in the tarball has sha256:$(sha_of "$FC_BIN" 2>/dev/null), pinned sha256:$FC_SHA; refusing (nothing installed)"
sha_ok "$JAILER_BIN" "$JAILER_SHA" || die "jailer in the tarball has sha256:$(sha_of "$JAILER_BIN" 2>/dev/null), pinned sha256:$JAILER_SHA; refusing (nothing installed)"
say "firecracker and jailer binaries match their pins"
KERNEL_PATH=$(fetch "guest kernel $KERNEL_NAME" "$FC_CI_URL/x86_64/$KERNEL_NAME" "$KERNEL_SHA" "$KERNEL")
IMG=$RELEASE/images/x86_64
ROOTFS_SHA=$(sed -n 's/.*"rootfs_sha256":"\([0-9a-f]*\)".*/\1/p' "$IMG/image.json")
IMG_KERNEL_SHA=$(sed -n 's/.*"kernel_sha256":"\([0-9a-f]*\)".*/\1/p' "$IMG/image.json")
[ "$IMG_KERNEL_SHA" = "$KERNEL_SHA" ] || die "the release's image.json names kernel sha256:$IMG_KERNEL_SHA, pins.env sha256:$KERNEL_SHA"
sha_ok "$IMG/rootfs.ext4" "$ROOTFS_SHA" || die "the release's rootfs.ext4 does not match its image.json"
(cd "$RELEASE" && sha256sum --quiet -c SHA256SUMS) || die "the release's files do not match its SHA256SUMS"
say "guest rootfs and release binaries match image.json and SHA256SUMS"

# --- 2. install ---
mkdir_own d "$PREFIX" 0755
[ -n "$OWN_CACHE" ] && [ -z "$cache_existed" ] && [ -d "$CACHE" ] && man_add D "$CACHE"
for b in flame flame-agent; do put_file "$RELEASE/bin/$b" "$PREFIX/bin/$b" 0755; done
put_file "$FC_BIN" "$PREFIX/bin/firecracker" 0755
put_file "$JAILER_BIN" "$PREFIX/bin/jailer" 0755
put_file "$RELEASE/pins.env" "$PREFIX/pins.env" 0644
put_file "$RELEASE/VERSION" "$PREFIX/VERSION" 0644
put_file "$KERNEL_PATH" "$PREFIX/images/x86_64/vmlinux" 0644
put_file "$IMG/rootfs.ext4" "$PREFIX/images/x86_64/rootfs.ext4" 0644
put_file "$IMG/image.json" "$PREFIX/images/x86_64/image.json" 0644
mkdir_own D "$STATE" 0700
mkdir_own d "$SLOTS" 0755
mkdir_own d "$ETC" 0755
if [ ! -e "$ENVF" ]; then
  (umask 077; cp "$RELEASE/deploy/systemd/agent.env.example" "$ENVF")
  man_add f "$ENVF"
elif ! owned "$ENVF"; then
  say "$ENVF exists and is not ours: keeping it and setting only the values given"
fi
chmod 0600 "$ENVF"
tok=${FLAME_JOIN_TOKEN:-}
[ -n "$TOKEN_FILE" ] && tok=$(tr -d '\n' < "$TOKEN_FILE")
[ -n "$tok" ] && env_set "$ENVF" FLAME_JOIN_TOKEN "$tok"
case "$(env_get "$ENVF" FLAME_JOIN_TOKEN)" in ""|replace-me) die "no join token: set FLAME_JOIN_TOKEN or --join-token-file (PLAN.md D37)" ;; esac
[ -n "$URL" ] && env_set "$ENVF" FLAME_URL "$URL"
URL=$(env_get "$ENVF" FLAME_URL)
env_set "$ENVF" FLAME_STATE_DIR "$STATE"
env_set "$ENVF" FLAME_FIRECRACKER "$PREFIX/bin/firecracker"
[ -n "$NODE_NAME" ] && env_set "$ENVF" FLAME_NODE_NAME "$NODE_NAME"
for kv in "${SETS[@]}"; do
  case "$kv" in FLAME_*=*) env_set "$ENVF" "${kv%%=*}" "${kv#*=}" ;; *) die "--set $kv: want FLAME_KEY=VALUE" ;; esac
done
sed -e "s|^ExecStart=/opt/flamethrower/bin/flame-agent |ExecStart=$PREFIX/bin/flame-agent |" \
    -e "s|^EnvironmentFile=/etc/flamethrower/agent.env|EnvironmentFile=$ENVF|" \
    -e "s|^StateDirectory=flamethrower/agent|StateDirectory=$STATE_REL|" \
    "$RELEASE/deploy/systemd/flame-agent.service" > "$WORK/unit"
put_file "$WORK/unit" "$UNIT_FILE" 0644
man_add u "$NAME.service"
systemctl daemon-reload
say "installed $VERSION: $PREFIX, $ENVF, $UNIT_FILE, state $STATE"

# --- 3. preflight, then enable only on PASS ---
REPORT=$PREFIX/preflight.txt
pf=(--jailed --no-services)
if [ -n "$NO_REMOTE" ]; then
  say "preflight without --remote (--no-remote); checking only that flamed answers $URL/v1/healthz"
elif [ -n "${FLAME_API_TOKEN:-}" ]; then
  pf+=(--remote --url "$URL")
else
  die "preflight --remote needs FLAME_API_TOKEN in the environment (it is not stored); or pass --no-remote"
fi
say "running flame preflight ${pf[*]} (boots a few microVMs; about a minute)"
set +e
(cd / && FLAME_HOME=$PREFIX "$PREFIX/bin/flame" preflight "${pf[@]}") > "$REPORT" 2>&1
set -e
sed 's/^/  /' "$REPORT"
verdict=$(sed -n 's/^VERDICT: \([A-Z]*\).*/\1/p' "$REPORT" | tail -1)
if [ -n "$NO_REMOTE" ] && [ "$verdict" = PASS ] && ! curl -fsS -o /dev/null "$URL/v1/healthz"; then
  echo "  FAIL     flamed reachable: GET $URL/v1/healthz"
  verdict=FAIL
fi
man_add f "$REPORT"
if [ "$verdict" != PASS ]; then
  systemctl stop "$NAME.service" >/dev/null 2>&1 || true
  systemctl disable "$NAME.service" >/dev/null 2>&1 || true
  systemctl disable --runtime "$NAME.service" >/dev/null 2>&1 || true
  echo "install-node: preflight verdict ${verdict:-none}: $NAME.service left stopped and disabled. Fix what failed, then rerun." >&2
  exit 1
fi
if [ -n "$NO_START" ]; then say "preflight PASS; --no-start: $NAME.service installed, not enabled"; exit 0; fi
en=(enable); [ -n "$RUNTIME" ] && en=(enable --runtime)
systemctl "${en[@]}" "$NAME.service" >/dev/null 2>&1 || die "systemctl ${en[*]} $NAME.service"
if systemctl is-active -q "$NAME.service"; then
  say "restarting $NAME.service on the new binaries (it drains first)"
  systemctl restart "$NAME.service"
else
  systemctl start "$NAME.service"
fi
sleep 3
systemctl is-active -q "$NAME.service" || die "$NAME.service did not stay up: journalctl -u $NAME.service"
say "preflight PASS; $NAME.service enabled and running ($("$PREFIX/bin/flame-agent" --version))"
