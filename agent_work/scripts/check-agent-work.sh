#!/usr/bin/env bash
# check-agent-work.sh — did this change keep agent_work/ current? (AGENTS.md section 0)
#
# Usage: agent_work/scripts/check-agent-work.sh <base-ref>
#        agent_work/scripts/check-agent-work.sh --all     (first commit: check every file)
# Looks at files added between <base-ref> and the working tree (committed or not).
# Fails if: no new work-log file; a work-log section is missing or empty; a work log
# names an agent_work/ or docs/knowledge/ path that does not exist; a file in
# agent_work/scripts/ has no line in scripts/README.md; a pain-point file lacks a
# Reporter line.
set -u
cd "$(git rev-parse --show-toplevel)" || exit 2
[ $# -eq 1 ] || { echo "usage: $0 <base-ref>|--all" >&2; exit 2; }
ERR=0
err() { echo "check-agent-work: $*"; ERR=1; }

if [ "$1" = "--all" ]; then
  ADDED=$( { git ls-files; git ls-files --others --exclude-standard; } | sort -u)
else
  git rev-parse --verify --quiet "$1^{commit}" >/dev/null || { echo "check-agent-work: unknown ref $1" >&2; exit 2; }
  ADDED=$( { git diff --name-only --diff-filter=A "$1"; git ls-files --others --exclude-standard; } | sort -u)
fi

LOGS=$(printf '%s\n' "$ADDED" | grep -E '^agent_work/worklog/[0-9]{4}-[0-9]{2}-[0-9]{2}-.+\.md$' || true)
[ -n "$LOGS" ] || err "no new work-log file under agent_work/worklog/ (copy TEMPLATE.md)"

for f in $LOGS; do
  [ -f "$f" ] || continue
  for s in "Pain points" "Scripts" "Knowledge" "Questions"; do
    body=$(awk -v h="## $s" '$0==h{on=1;next} /^## /{on=0} on' "$f" | grep -v '^[[:space:]]*$' || true)
    if [ -z "$body" ]; then err "$f: section '## $s' is missing or empty"; continue; fi
    if printf '%s\n' "$body" | grep -q '^<'; then err "$f: section '## $s' still holds the template placeholder"; fi
    if [ "$s" != "Questions" ] && printf '%s\n' "$body" | grep -qiE '^none[[:space:]]*\.?$'; then err "$f: section '## $s' says none without a reason"; fi
  done
  for p in $(grep -oE '(agent_work|docs/knowledge)/[A-Za-z0-9_./-]+' "$f" | sed 's/[.,;:)]*$//' | sort -u); do
    [ -e "$p" ] || err "$f: names $p, which does not exist"
  done
done

for f in agent_work/scripts/*; do
  b=$(basename "$f")
  [ "$b" = "README.md" ] && continue
  grep -qF "\`$b" agent_work/scripts/README.md || err "agent_work/scripts/$b has no index line in agent_work/scripts/README.md"
done

for f in agent_work/pain-points/*.md; do
  [ -e "$f" ] || continue
  [ "$(basename "$f")" = "README.md" ] && continue
  grep -q '^Reporter:' "$f" || err "$f: no 'Reporter:' line (who, item, date)"
done

[ $ERR -eq 0 ] && echo "check-agent-work: OK"
exit $ERR
