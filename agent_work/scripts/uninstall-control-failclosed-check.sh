#!/usr/bin/env bash
# uninstall-control-failclosed-check.sh [INSTALL_DIR] — install-control.sh --uninstall must
# keep the install when the stores cannot be removed (n1 repair, Astra's finding 2): the
# installed flame-stack and control.env are the only way to remove them, so deleting them
# after a failed `flame-stack purge` leaves containers and volumes nobody can clean up
# with the installer. Runs the installer's uninstall path as the user `nobody` against a
# throwaway prefix in /tmp holding a stand-in flame-stack that fails, then one that
# succeeds. Touches no Docker object, no unit and no real install. INSTALL_DIR is the
# directory holding install-control.sh and install-lib.sh [deploy/install of this checkout].
# systemctl is a stand-in too (`nobody` has no user manager).
# Prints CHECK: PASS or CHECK: FAIL; exit 0 or 1. Run as root (it uses runuser).
set -u
src=${1:-$(cd "$(dirname "$0")/../.." && pwd)/deploy/install}
[ "$(id -u)" = 0 ] || { echo "run as root"; exit 2; }
T=$(mktemp -d /tmp/flamethrower-uninstall-check.XXXXXX); chmod 0755 "$T"
trap 'rm -rf "$T"' EXIT
fail=0
mkdir -p "$T/src" "$T/bin" "$T/home/.config/flamethrower" "$T/home/install/bin"
# `nobody` has no user manager: a stand-in systemctl that succeeds, so the stand-in
# flame-stack is the only thing that can fail.
printf '#!/bin/sh\nexit 0\n' > "$T/bin/systemctl"; chmod 0755 "$T/bin/systemctl"
cp "$src/install-control.sh" "$src/install-lib.sh" "$T/src/" && chmod 0755 "$T/src/install-control.sh"
P=$T/home/install; ENVF=$T/home/.config/flamethrower/control.env
echo "FLAME_STACK_PROJECT=flamethrower-uninstall-check" > "$ENVF"
stack() { printf '#!/bin/sh\necho "stand-in flame-stack $*: exit %s" >&2\nexit %s\n' "$1" "$1" > "$P/bin/flame-stack"; chmod 0755 "$P/bin/flame-stack"; }
printf 'D %s\nf %s\nf %s\n' "$P" "$P/bin/flame-stack" "$ENVF" > "$P/.install-manifest-control"
chown -R nobody "$T/home"
run() { runuser -u nobody -- env -i HOME="$T/home" PATH="$T/bin:/usr/local/bin:/usr/bin:/bin" XDG_RUNTIME_DIR="$T/home/run" \
  "$T/src/install-control.sh" --user --prefix "$P" --uninstall --purge; }
stack 1
out=$(run 2>&1); rc=$?
echo "$out" | sed 's/^/  | /'
if [ $rc != 0 ] && [ -f "$P/.install-manifest-control" ] && [ -x "$P/bin/flame-stack" ] && [ -f "$ENVF" ]; then
  echo "  PASS purge failed: the uninstall exited $rc and kept the manifest, flame-stack and control.env"
else echo "  FAIL purge failed: the uninstall exited $rc; left: $(ls -A "$P" 2>/dev/null | tr '\n' ' '); control.env $([ -f "$ENVF" ] && echo kept || echo removed)"; fail=1; fi
if [ -f "$P/.install-manifest-control" ]; then
  stack 0; chown nobody "$P/bin/flame-stack"
  out=$(run 2>&1); rc=$?
  echo "$out" | sed 's/^/  | /'
  if [ $rc = 0 ] && [ ! -e "$P" ] && [ ! -e "$ENVF" ]; then echo "  PASS run again with the stores removable: exit 0, the prefix and control.env are gone"
  else echo "  FAIL the second uninstall: exit $rc, prefix $([ -e "$P" ] && echo present || echo gone)"; fail=1; fi
else echo "  FAIL nothing left to run the uninstall with a second time"; fail=1; fi
[ $fail = 0 ] && echo "CHECK: PASS" || echo "CHECK: FAIL"
exit $fail
