# install-lib.sh — shared by install-node.sh and install-control.sh. Sourced, not run.
#
# Ownership: every path an install creates is written to a manifest (one "TYPE PATH" line
# each) so a rerun knows what is its own and --uninstall removes exactly that, nothing
# else. Types: f = a file it wrote, d = a directory it created (removed only if empty),
# D = a directory tree it owns (removed whole: its prefix, the agent's state directory),
# u = a systemd unit it installed and may have enabled (stopped and disabled first; the
# caller sets SYSTEMCTL, e.g. "systemctl" or "systemctl --user").
# A path that existed before the first install is never recorded, so never removed.
# shellcheck shell=bash

say() { echo "${LOG_TAG:-install}: $*"; }
die() { echo "${LOG_TAG:-install}: error: $*" >&2; exit 1; }

# release_root: the directory this script runs from must be a release (make release).
release_root() { # SCRIPT
  local r; r=$(cd "$(dirname "$(readlink -f "$1")")" && pwd)
  if [ ! -f "$r/pins.env" ] || [ ! -f "$r/VERSION" ] || [ ! -d "$r/bin" ]; then
    die "run me from an unpacked release directory (make release builds one); $r is not one"
  fi
  echo "$r"
}

# Manifest handling. MANIFEST must be set (an absolute path) before these are called.
man_has() { [ -f "$MANIFEST" ] && grep -qxF -- "$1 $2" "$MANIFEST"; }
man_add() { # TYPE PATH
  man_has "$1" "$2" && return 0
  [ -d "$(dirname "$MANIFEST")" ] || die "internal: the manifest's directory $(dirname "$MANIFEST") does not exist yet"
  echo "$1 $2" >> "$MANIFEST"
}
owned() { # PATH: recorded under any type
  [ -f "$MANIFEST" ] && awk -v p="$1" '$2==p {f=1} END {exit !f}' "$MANIFEST"
}

# mkdir_own TYPE PATH MODE: create PATH (and parents) if absent, recording each directory
# created with TYPE for PATH itself and d for its new parents.
mkdir_own() {
  local type=$1 path=$2 mode=$3 p missing=()
  p=$path
  while [ ! -e "$p" ] && [ "$p" != / ]; do missing=("$p" "${missing[@]}"); p=$(dirname "$p"); done
  # Create first, record after: the manifest itself lives in the prefix being created.
  for p in "${missing[@]}"; do mkdir -m 0755 "$p" || die "mkdir $p"; done
  for p in "${missing[@]}"; do
    if [ "$p" = "$path" ]; then man_add "$type" "$p"; else man_add d "$p"; fi
  done
  [ -d "$path" ] || die "$path exists and is not a directory"
  if [ ${#missing[@]} -gt 0 ] || owned "$path"; then chmod "$mode" "$path"; fi
}

# put_file SRC DEST MODE: install a file we own. A DEST that exists and is not ours is
# refused (it belongs to someone else).
put_file() {
  local src=$1 dest=$2 mode=$3
  if [ -e "$dest" ] && ! owned "$dest"; then die "$dest exists and was not installed by this script; refusing to overwrite it"; fi
  mkdir_own d "$(dirname "$dest")" 0755
  install -m "$mode" "$src" "$dest.part.$$" || die "install $dest"
  mv -f "$dest.part.$$" "$dest" || die "install $dest"
  man_add f "$dest"
}

# uninstall_manifest: remove what the manifest lists: files, then the manifest, then
# owned trees, then created directories (deepest first, and only if empty).
uninstall_manifest() {
  [ -f "$MANIFEST" ] || { say "nothing recorded in $MANIFEST: nothing to remove"; return 0; }
  local lines l t p
  mapfile -t lines < "$MANIFEST"
  for l in "${lines[@]}"; do t=${l%% *}; p=${l#* }
    if [ "$t" = u ]; then
      $SYSTEMCTL stop "$p" >/dev/null 2>&1
      $SYSTEMCTL disable "$p" >/dev/null 2>&1
      $SYSTEMCTL disable --runtime "$p" >/dev/null 2>&1
      say "stopped and disabled $p"
    fi
  done
  for l in "${lines[@]}"; do t=${l%% *}; p=${l#* }
    if [ "$t" = f ]; then rm -f -- "$p"; say "removed $p"; fi
  done
  $SYSTEMCTL daemon-reload >/dev/null 2>&1
  rm -f -- "$MANIFEST"
  for l in "${lines[@]}"; do t=${l%% *}; p=${l#* }
    if [ "$t" = D ]; then rm -rf -- "$p"; say "removed $p/"; fi
  done
  for l in "${lines[@]}"; do t=${l%% *}; p=${l#* }
    # An if, not `[ ] && printf`: a loop whose last test is false returns 1, and with
    # pipefail and set -e that ended the uninstall with exit 1 after it had finished.
    if [ "$t" = d ]; then printf '%d %s\n' "${#p}" "$p"; fi
  done | sort -rn | cut -d' ' -f2- | while read -r p; do
    if [ -d "$p" ] && rmdir -- "$p" 2>/dev/null; then say "removed $p/ (empty)"; fi
  done
  return 0
}

# prefix_is_ours DIR: refuse a prefix that exists, is not empty and holds no manifest of
# either installer (a node and a control plane may share one prefix on one host).
prefix_is_ours() {
  local d=$1
  [ -e "$d" ] || return 0
  [ -n "$(ls -A "$d" 2>/dev/null)" ] || return 0
  ls "$d"/.install-manifest-* >/dev/null 2>&1 && return 0
  die "$d exists, is not empty and holds no install manifest: it is not ours; choose another prefix"
}

# sha_ok FILE SHA: the file's SHA-256 is SHA.
sha_of() { sha256sum "$1" | cut -d' ' -f1; }
sha_ok() { [ -f "$1" ] && [ "$(sha_of "$1")" = "$2" ]; }

# pin KEY: a value from the release's pins.env (KEY=VALUE lines; never sourced).
pin() { sed -n "s/^$1=//p" "$RELEASE/pins.env" | tail -1; }

# env_set FILE KEY VALUE: set KEY=VALUE in an environment file (replace or append).
env_set() {
  local f=$1 k=$2 v=$3
  if grep -q "^$k=" "$f" 2>/dev/null; then
    local tmp; tmp=$(mktemp "$f.XXXXXX")
    awk -v k="$k" -v v="$v" 'BEGIN{FS=OFS="="} $1==k {print k "=" v; next} {print}' "$f" > "$tmp"
    chmod --reference="$f" "$tmp" 2>/dev/null; mv -f "$tmp" "$f"
  elif grep -q "^# *$k=" "$f" 2>/dev/null; then
    local tmp; tmp=$(mktemp "$f.XXXXXX")
    awk -v k="$k" -v v="$v" 'done!=1 && $0 ~ "^# *"k"=" {print k "=" v; done=1; next} {print}' "$f" > "$tmp"
    chmod --reference="$f" "$tmp" 2>/dev/null; mv -f "$tmp" "$f"
  else
    echo "$k=$v" >> "$f"
  fi
}
env_get() { sed -n "s/^$2=//p" "$1" 2>/dev/null | tail -1; }

# token: 32 random bytes as hex.
token() { od -An -N32 -tx1 /dev/urandom | tr -d ' \n'; }
