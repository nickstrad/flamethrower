#!/usr/bin/env bash
# compose-recreate-probe.sh — does `docker compose up` from a second checkout recreate the
# containers another checkout created? Runs on a throwaway project, never the shared one.
#
# Usage: agent_work/scripts/compose-recreate-probe.sh [GIT-REF-OF-OLD-COMPOSE]
# Copies compose.yaml (and, for an old ref, the files it bind-mounts) into two scratch
# directories A and B, runs `docker compose -p flamethrower-recreate-probe up -d --wait`
# from A then from B with random host ports, and compares the container IDs. Prints one
# line per compose file: "kept" (same containers) or "recreated". With a ref (e.g. the
# commit before chunk n2-install, which bind-mounted ./deploy/seaweedfs/s3.json), it also
# probes that ref's compose.yaml, which must be "recreated" for the probe to mean anything.
# Exit 0 when this checkout's compose.yaml is kept and (if given) the old one recreated.
# Takes about a minute (two SeaweedFS starts per file). Removes its project and volumes.
set -u
cd "$(git rev-parse --show-toplevel)" || exit 2
P=flamethrower-recreate-probe
S=$(mktemp -d /tmp/flamethrower-recreate-probe.XXXXXX)
trap 'docker compose -p $P -f "$S/A/compose.yaml" down -v >/dev/null 2>&1; rm -rf "$S"' EXIT
export FLAME_PG_PORT=0 FLAME_S3_PORT=0
ids() { docker ps -q --filter "label=com.docker.compose.project=$P" | sort | tr '\n' ' '; }
probe() { # LABEL SRC-DIR
  local label=$1 src=$2 a b
  rm -rf "$S/A" "$S/B"; cp -r "$src" "$S/A"; cp -r "$src" "$S/B"
  (cd "$S/A" && docker compose -p $P up -d --wait >/dev/null 2>&1) || { echo "$label: up from A failed"; return 2; }
  a=$(ids)
  (cd "$S/B" && docker compose -p $P up -d --wait >/dev/null 2>&1) || { echo "$label: up from B failed"; return 2; }
  b=$(ids)
  (cd "$S/A" && docker compose -p $P down -v >/dev/null 2>&1)
  if [ "$a" = "$b" ]; then echo "$label: kept (containers $a)"; return 0; fi
  echo "$label: recreated (before $a, after $b)"; return 1
}
rc=0
mkdir -p "$S/new"; cp compose.yaml "$S/new/"
probe "compose.yaml at $(git rev-parse --short HEAD)" "$S/new" || rc=1
if [ $# -ge 1 ]; then
  mkdir -p "$S/old/deploy/seaweedfs"
  git show "$1:compose.yaml" > "$S/old/compose.yaml"
  git show "$1:deploy/seaweedfs/s3.json" > "$S/old/deploy/seaweedfs/s3.json" 2>/dev/null
  probe "compose.yaml at $1 (negative leg: must be recreated)" "$S/old"; r=$?
  [ $r = 1 ] || rc=1
fi
exit $rc
