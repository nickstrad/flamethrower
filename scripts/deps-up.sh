#!/usr/bin/env bash
# deps-up.sh — bring the development services (compose.yaml: Postgres and SeaweedFS,
# project "flamethrower") up, without touching them when they are already healthy.
#
# Usage: scripts/deps-up.sh            (make deps-up; every demo and the gate call it)
# Every worktree on vm-1 shares the two containers. `docker compose up` from a worktree
# whose compose.yaml differs from the one that created them recreates them under other
# runs' tests (agent_work/pain-points/resolved/2026-12-23-shared-seaweedfs-recreated-mid-test.md).
# compose.yaml no longer depends on the checkout's path, and this script does not run
# `up` at all when both containers are healthy, so a worktree on an older or newer
# compose.yaml cannot recreate a healthy shared stack. When either is missing or not
# healthy it runs `docker compose up -d --wait` from this checkout, as before.
set -u
cd "$(dirname "$0")/.." || exit 2
project=flamethrower
healthy() { # SERVICE
  local id
  id=$(docker ps -q --filter "label=com.docker.compose.project=$project" \
    --filter "label=com.docker.compose.service=$1" --filter health=healthy 2>/dev/null | head -1)
  [ -n "$id" ]
}
if healthy postgres && healthy seaweedfs; then
  [ -n "${DEPS_UP_VERBOSE:-}" ] && echo "deps-up: postgres and seaweedfs are healthy; compose up not run"
  exit 0
fi
[ -n "${DEPS_UP_VERBOSE:-}" ] && echo "deps-up: a service is missing or not healthy; docker compose up -d --wait"
exec docker compose up -d --wait
