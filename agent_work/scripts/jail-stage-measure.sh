#!/usr/bin/env bash
# jail-stage-measure.sh BIN_DIR [JOBS] — what a jailed attempt costs the agent in bytes
# written, on real binaries (PLAN.md D36: cache entries are linked into the chroot, not
# copied).
#
# Starts flamed and one flame-agent from BIN_DIR (built by `make build` in any checkout,
# e.g. a scratch worktree of an older commit) on a throwaway cluster from
# scripts/lib-demo.sh (own schema and bucket prefix, deleted on exit), with the agent
# jailed (--jailer /opt/lab-firecracker/bin/jailer). Pushes the x86_64 image, runs one
# warm-up job (it fills the blob cache), then JOBS (default 3) small jobs one at a time,
# and prints for each the agent process's write_bytes delta (/proc/<pid>/io: bytes it
# caused to be written to storage) and the job's wall time, then the mean. Root, after
# `make deps-up images`; one VM slot; boots VMs, so run it under the gate lock:
#   flock /run/lock/flamethrower-gate.lock agent_work/scripts/jail-stage-measure.sh bin
set -u
BIN=$(cd "${1:?usage: jail-stage-measure.sh BIN_DIR [JOBS]}" && pwd)
JOBS=${2:-3}
. "$(dirname "$0")/../../scripts/lib-demo.sh"
cd "$REPO"
demo_init jail-measure
F="$BIN/flame"
echo "== jail-stage-measure: $("$BIN/flame-agent" --version 2>/dev/null || echo "flame-agent (no --version: before D38) from $BIN")"
"$BIN/flamed" migrate >/dev/null || { echo "migrate failed"; exit 1; }
start_proc flamed "$BIN/flamed" serve
for _ in $(seq 1 100); do curl -sf "$FLAME_URL/v1/healthz" >/dev/null && break; sleep 0.1; done
start_proc agent "$BIN/flame-agent" --state-dir "$W/state/agent" --name "$RUNID-agent" \
  --jailer /opt/lab-firecracker/bin/jailer --vcpus 1 --mem-mib 512
"$F" image push measure:v1 images/out/x86_64 >/dev/null || { echo "image push failed"; exit 1; }
wb() { awk '/^write_bytes:/ {print $2}' "/proc/$(pid_of agent)/io"; }
run() { # LABEL
  local t0 b0 b1 j
  b0=$(wb); t0=$(date +%s.%N)
  j=$("$F" job submit --image measure:v1 -- sh -c 'echo x > out/x' 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1)
  timeout 300 "$F" job wait "$j" >/dev/null 2>&1
  b1=$(wb)
  printf '%s %s %s %s\n' "$1" "$j" $(( b1 - b0 )) "$(echo "$(date +%s.%N) - $t0" | bc)"
}
r=$(run warm-up); set -- $r; printf '  %-8s job %s: agent wrote %6.1f MiB in %5.2f s (fills the cache)\n' "$1" "$2" "$(echo "$3/1048576" | bc -l)" "$4"
sum=0
for i in $(seq 1 "$JOBS"); do
  r=$(run "job-$i"); set -- $r
  printf '  %-8s job %s: agent wrote %6.1f MiB in %5.2f s\n' "$1" "$2" "$(echo "$3/1048576" | bc -l)" "$4"
  sum=$(( sum + $3 ))
done
printf 'MEAN agent bytes written per jailed attempt (warm cache): %.1f MiB over %d jobs\n' "$(echo "$sum/$JOBS/1048576" | bc -l)" "$JOBS"
