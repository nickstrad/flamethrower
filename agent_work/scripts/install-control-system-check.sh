#!/usr/bin/env bash
# shellcheck disable=SC2015  # the house `check && ok || no` idiom: ok and no always succeed
# install-control-system-check.sh — exercise install-control.sh --system (root) without
# touching /etc: a scratch prefix, config directory and runtime units, its own Compose
# project and ports. Installs, checks the units, that flamed runs as a dynamic
# (non-root) user, that it restarts after its lock session is terminated, then
# uninstalls with --purge and checks nothing is left.
#
# Usage (root, from the repo root, under the gate lock since it starts containers):
#   flock /run/lock/flamethrower-gate.lock agent_work/scripts/install-control-system-check.sh
# Builds a release into a scratch directory first (scripts/build-release.sh). Ports
# 36532 (Postgres), 36433 (S3), 36800 (flamed), 36890 (metrics). Prints PASS/FAIL lines
# and VERDICT. About two minutes.
set -u
cd "$(git rev-parse --show-toplevel)" || exit 2
[ "$(id -u)" = 0 ] || { echo "run as root"; exit 2; }
FAIL=0
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
S=$(mktemp -d /tmp/flamethrower-systest.XXXXXX)
P=/opt/flamethrower-systest-$$ C=/run/flamethrower-systest-$$ NAME=flamed-systest PROJECT=flamethrower-systest
trap '[ -x "$S/rel/install-control.sh" ] && "$S/rel/install-control.sh" --system --prefix "$P" --uninstall --purge >/dev/null 2>&1; rm -rf "$S"' EXIT
DIST=$S/dist scripts/build-release.sh >/dev/null 2>&1 || { echo "build-release failed"; exit 1; }
mkdir -p "$S/rel" && tar -xzf "$S"/dist/*.tar.gz -C "$S/rel" --strip-components=1
"$S/rel/install-control.sh" --system --prefix "$P" --config-dir "$C" --unit-dir /run/systemd/system --name "$NAME" \
  --project "$PROJECT" --pg-port 36532 --s3-port 36433 --listen 127.0.0.1:36800 --metrics-listen 127.0.0.1:36890 \
  > "$S/install.log" 2>&1 && ok "install-control.sh --system exited 0" || no "install failed"
sed 's/^/  | /' "$S/install.log"
[ "$(systemctl is-active "$NAME" "$NAME-stack" | tr '\n' ' ')" = "active active " ] && ok "$NAME and $NAME-stack active" || no "units: $(systemctl is-active "$NAME" "$NAME-stack" | tr '\n' ' ')"
[ "$(stat -c %a "$C/control.env")" = 600 ] && ok "control.env 0600" || no "control.env mode"
pid=$(systemctl show -p MainPID --value "$NAME"); u=$(ps -o user= -p "$pid" | tr -d ' ')
[ -n "$u" ] && [ "$u" != root ] && ok "flamed (pid $pid) runs as the dynamic user $u, not root" || no "flamed runs as '$u'"
nr0=$(systemctl show -p NRestarts --value "$NAME")
n=$("$P/bin/flame-stack" --env "$C/control.env" psql -qAt -c "select count(pg_terminate_backend(pid)) from pg_locks where locktype='advisory' and granted")
for _ in $(seq 1 60); do
  [ "$(systemctl show -p NRestarts --value "$NAME")" -gt "$nr0" ] && curl -fsS -o /dev/null http://127.0.0.1:36800/v1/healthz 2>/dev/null && break; sleep 1
done
nr1=$(systemctl show -p NRestarts --value "$NAME")
[ "$n" = 1 ] && [ "$nr1" = $((nr0 + 1)) ] && ok "lock session terminated ($n): restarts $nr0 -> $nr1, healthz answers" || no "restart: terminated $n, restarts $nr0 -> $nr1"
journalctl -q -u "$NAME" -o cat | grep -q 'serve lock lost; exiting' && ok "'serve lock lost; exiting' in the unit's log" || no "no lock-loss line"
"$S/rel/install-control.sh" --system --prefix "$P" --uninstall --purge > "$S/uninstall.log" 2>&1 && ok "uninstall --purge exited 0" || no "uninstall exited $?"
sed 's/^/  | /' "$S/uninstall.log"
left=$(ls -d "$P" "$C" "/run/systemd/system/$NAME.service" "/run/systemd/system/$NAME-stack.service" 2>/dev/null)
nc=$(docker ps -aq --filter "label=com.docker.compose.project=$PROJECT" | wc -l); nv=$(docker volume ls -q --filter "label=com.docker.compose.project=$PROJECT" | wc -l)
[ -z "$left" ] && [ "$nc" = 0 ] && [ "$nv" = 0 ] && ok "nothing left (files, units, $nc containers, $nv volumes)" || no "left: $left containers=$nc volumes=$nv"
[ $FAIL = 0 ] && echo "VERDICT: PASS" || echo "VERDICT: FAIL"
exit $FAIL
