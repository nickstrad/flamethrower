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
  # An agent removes its attempt cgroups but never its own root: remove this run's,
  # deepest first. rmdir refuses a cgroup that still holds a process.
  local d
  for d in /sys/fs/cgroup/flamethrower/agent-"$RUNID"-*; do
    [ -d "$d" ] && find "$d" -depth -type d -exec rmdir {} \; 2>/dev/null
  done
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

# ---- negative legs ----
# A check that cannot fail proves nothing. These helpers run a case that must be refused,
# or plant the thing a check says is absent, and require the check to see it. Every line
# they print says "negative leg". They set FAIL=1 when the check did not fail as it should.
neg_ok() { echo "  PASS negative leg: $*"; }
neg_bad() { echo "  FAIL negative leg: $*"; FAIL=1; }

# expect_fail DESC PATTERN CMD...: CMD must exit non-zero AND its output must match the
# extended regex PATTERN, so a failure for some unrelated reason does not pass.
expect_fail() {
  local desc=$1 pat=$2 out rc; shift 2
  out=$("$@" 2>&1); rc=$?
  if [ $rc != 0 ] && grep -qE -- "$pat" <<<"$out"; then neg_ok "$desc ($(grep -E -m1 -o -- "$pat" <<<"$out"))"
  else neg_bad "$desc: exit $rc, output: $(tail -3 <<<"$out" | tr '\n' ' ')"; fi
}

# tamper_audit DESC JOB_ID COLUMN SQL_VALUE PATTERN: sets one column of the job's row,
# requires `flame debug audit` to fail naming PATTERN, and puts the old value back. It
# touches only this run's schema.
tamper_audit() {
  local desc=$1 job=$2 col=$3 val=$4 pat=$5 old
  old=$(psql "$FLAME_PG_URL" -qAt -c "select quote_nullable($col) from \"$RUNID\".jobs where job_id='$job'")
  psql "$FLAME_PG_URL" -qc "update \"$RUNID\".jobs set $col = $val where job_id='$job'" \
    || { neg_bad "$desc: could not tamper $col"; return; }
  expect_fail "$desc" "$pat" "$FLAME" debug audit --require-terminal=false
  psql "$FLAME_PG_URL" -qc "update \"$RUNID\".jobs set $col = $old where job_id='$job'" \
    || { neg_bad "$desc: could not restore $col"; FAIL=1; }
}

# vmm_pid CGROUP: the VMM's PID in the attempt cgroups under an agent's cgroup root. A
# jailed attempt (the default since PLAN.md D36) holds two processes, the VMM (comm
# firecracker, running as the jail's uid) and its root watchdog shell; prefer the VMM,
# else the first process.
vmm_pid() {
  local p first=
  for p in $(cat "$1"/attempt-*/cgroup.procs 2>/dev/null); do
    [ -z "$first" ] && first=$p
    [ "$(cat "/proc/$p/comm" 2>/dev/null)" = firecracker ] && { echo "$p"; return; }
  done
  echo "$first"
}

# vmm_uids CGROUP: "<pid>:<uid>" of each firecracker process in the attempt cgroups under
# CGROUP, one per line. A jailed VMM runs as the jail's uid (64000 by default), an
# unjailed one as root.
vmm_uids() {
  local p
  for p in $(find "$1" -name cgroup.procs -path '*attempt-*' -exec cat {} + 2>/dev/null); do
    [ "$(cat "/proc/$p/comm" 2>/dev/null)" = firecracker ] || continue
    echo "$p:$(awk '/^Uid:/ {print $2}' "/proc/$p/status" 2>/dev/null)"
  done
}

# cg_procs GLOB: processes in the attempt cgroups under the agent cgroup roots GLOB names.
cg_procs() { cat $1/attempt-*/cgroup.procs 2>/dev/null | wc -l; }

# cg_canary AGENT_CGROUP GLOB: puts one recorded process in an attempt cgroup under
# AGENT_CGROUP and requires `cg_procs GLOB` (the expression the real check uses) to count
# it. Without this, a wrong path would make "no process left" pass on an empty glob.
cg_canary() {
  local root=$1 glob=$2 d=$1/attempt-canary pid n
  mkdir -p "$d" || { neg_bad "cannot create canary cgroup $d"; return; }
  ( cd "$REPO" && exec sleep 60 ) & pid=$!
  echo "$pid" > "$d/cgroup.procs" 2>/dev/null
  n=$(cg_procs "$glob")
  [ "$(readlink "/proc/$pid/cwd")" = "$REPO" ] && kill -KILL "$pid"
  wait "$pid" 2>/dev/null
  for _ in $(seq 1 50); do rmdir "$d" 2>/dev/null && break; sleep 0.1; done
  if [ "$n" -ge 1 ]; then neg_ok "a process planted in ${d#/sys/fs/cgroup/} is counted as left over ($n)"
  else neg_bad "the leftover-process check did not see a process planted in $d"; fi
}

# vmm_under DIR: PIDs of firecracker processes whose working directory or arguments are
# under DIR. Looks at the host's processes (/proc), not at cgroups or SQL.
vmm_under() {
  local dir=$1 p exe
  for p in /proc/[0-9]*; do
    exe=$(readlink "$p/exe" 2>/dev/null) || continue
    case "${exe% (deleted)}" in */firecracker) ;; *) continue ;; esac
    if [[ "$(readlink "$p/cwd" 2>/dev/null)" == "$dir"/* ]] || tr '\0' '\n' < "$p/cmdline" 2>/dev/null | grep -qF -- "$dir/"; then
      echo "${p#/proc/}"
    fi
  done
}

# vmm_canary DIR: runs a stand-in named firecracker inside DIR and requires vmm_under to
# see it.
vmm_canary() {
  local dir=$1 pid seen
  mkdir -p "$dir/canary" && cp "$(command -v sleep)" "$dir/canary/firecracker" || { neg_bad "cannot plant a canary VMM"; return; }
  ( cd "$dir/canary" && exec ./firecracker 60 ) & pid=$!
  sleep 0.2
  seen=$(vmm_under "$dir")
  [ "$(readlink "/proc/$pid/cwd")" = "$dir/canary" ] && kill -KILL "$pid"
  wait "$pid" 2>/dev/null
  rm -rf "$dir/canary"
  if grep -qx "$pid" <<<"$seen"; then neg_ok "a firecracker process planted under the run directory is found on the host"
  else neg_bad "the host scan did not see a planted firecracker process"; fi
}

# tree_sha PATH CONTENT...: payload digest of an output tree holding the named files, each
# with its content and a newline (what `echo CONTENT > out/PATH` in a guest produces).
tree_sha() {
  local d; d=$(mktemp -d "$W/tree.XXXXXX")
  while [ $# -ge 2 ]; do mkdir -p "$d/$(dirname "$1")"; printf '%s\n' "$2" > "$d/$1"; shift 2; done
  "$FLAME" debug pack-sha "$d" | cut -d' ' -f1
  rm -rf "$d"
}
