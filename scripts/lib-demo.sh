# lib-demo.sh — shared by scripts/demo-s2.sh and later harnesses. Source it.
#
# Every process a demo starts is recorded by PID in $W/pids/<name>; stop_proc kills only
# that PID, after checking /proc/<pid>/cwd is this checkout (AGENTS.md kill rule). Each run
# gets its own Postgres schema and bucket prefix, so runs never see each other's data.
REPO=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
FLAME=$REPO/bin/flame
demo_init() { # NAME
  W=$(mktemp -d "/tmp/flamethrower-$1.XXXXXX")
  mkdir -p "$W/pids" "$W/logs"
  RUNID=$(echo "$1_$(date -u +%H%M%S)_$$" | tr -c 'a-z0-9_\n' '_')
  export FLAME_PG_URL=${FLAME_PG_URL:-'postgres://flame:flame-dev@127.0.0.1:25432/flame?sslmode=disable'}
  export FLAME_PG_SCHEMA=$RUNID
  export FLAME_S3_ENDPOINT=${FLAME_S3_ENDPOINT:-http://127.0.0.1:28333}
  export FLAME_S3_ACCESS_KEY=${FLAME_S3_ACCESS_KEY:-flamed} FLAME_S3_SECRET_KEY=${FLAME_S3_SECRET_KEY:-flamed-dev-secret}
  export FLAME_S3_BUCKET=${FLAME_S3_BUCKET:-flamethrower-demo} FLAME_S3_PREFIX=$RUNID
  PORT=${DEMO_PORT:-$((27000 + $$ % 900))}
  export FLAME_LISTEN=127.0.0.1:$PORT FLAME_URL=http://127.0.0.1:$PORT
  export FLAME_METRICS_LISTEN=127.0.0.1:$((PORT + 1000))
  export FLAME_JOIN_TOKEN=demo-join-$RUNID FLAME_API_TOKEN=demo-api-$RUNID
  trap demo_cleanup EXIT
}
start_proc() { # NAME CMD... (background; pid recorded)
  local name=$1; shift
  ( cd "$REPO" && exec "$@" ) >>"$W/logs/$name.log" 2>&1 &
  echo $! > "$W/pids/$name"
  echo "$(date -u +%T.%N | cut -c1-12) start $name pid=$! FLAME_CRASH_AT=${FLAME_CRASH_AT:-}" >> "$W/logs/procs.log"
}
pid_of() { cat "$W/pids/$1" 2>/dev/null; }
alive() { local p; p=$(pid_of "$1"); [ -n "$p" ] && kill -0 "$p" 2>/dev/null; }
stop_proc() { # NAME [SIGNAL]
  local p; p=$(pid_of "$1"); [ -n "$p" ] || return 0
  if kill -0 "$p" 2>/dev/null; then
    [ "$(readlink "/proc/$p/cwd")" = "$REPO" ] || { echo "  refusing to kill $p: cwd is not $REPO"; return 1; }
    kill -"${2:-TERM}" "$p"
    echo "$(date -u +%T.%N | cut -c1-12) kill -${2:-TERM} $1 pid=$p" >> "$W/logs/procs.log"
    for _ in $(seq 1 ${STOP_WAIT:-900}); do kill -0 "$p" 2>/dev/null || break; sleep 0.1; done
    kill -0 "$p" 2>/dev/null && echo "  warning: $1 (pid $p) still alive after kill -${2:-TERM}"
  fi
  rm -f "$W/pids/$1"
}
start_flamed() { # [NAME]
  local n=${1:-flamed}
  start_proc "$n" "$REPO/bin/flamed" serve
  for _ in $(seq 1 100); do curl -sf "$FLAME_URL/v1/healthz" >/dev/null && return 0; alive "$n" || break; sleep 0.1; done
  echo "  flamed did not come up:"; tail -5 "$W/logs/$n.log"; return 1
}
start_agent() { # NAME [extra flags]
  local n=$1; shift
  start_proc "$n" "$REPO/bin/flame-agent" --state-dir "$W/state/$n" --name "$RUNID-$n" "$@"
}
demo_cleanup() {
  for f in "$W"/pids/*; do [ -e "$f" ] && stop_proc "$(basename "$f")"; done
  if [ -n "${DEMO_KEEP:-}" ]; then
    echo "  kept $W, bucket prefix $FLAME_S3_BUCKET/$RUNID and schema $RUNID"
    return 0
  fi
  rm -rf "$W"
  # The run's objects and schema go with it, or the development store fills up (each
  # run pushes the ~110 MB image). scripts/clean-demo-store.sh empties the whole bucket.
  FLAME_S3_BUCKET=$FLAME_S3_BUCKET "$REPO/scripts/clean-demo-store.sh" --prefix "$RUNID" >/dev/null \
    || echo "  warning: could not delete bucket prefix $FLAME_S3_BUCKET/$RUNID (scripts/clean-demo-store.sh)"
  psql "$FLAME_PG_URL" -qAt -c "drop schema if exists \"$RUNID\" cascade" >/dev/null 2>&1 \
    || echo "  warning: could not drop schema $RUNID"
}
verdict() { # FAIL-count
  if [ "$1" = 0 ]; then echo "VERDICT: PASS"; else echo "VERDICT: FAIL"; fi
}
