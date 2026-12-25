#!/usr/bin/env bash
# cli-diff.sh OLD_FLAME NEW_FLAME [ARGS-FILE] — runs two `flame` binaries with the same
# argument lists (help, usage errors, unknown commands and flags; nothing that needs a
# control plane) and prints a diff of stdout+stderr+exit status for each list that
# differs. Exit 0 when every invocation is byte-identical, 1 otherwise. Use it when a CLI
# dependency moves (cobra, pflag) or the command tree is refactored. ARGS-FILE holds one
# argument list per line (word-split by the shell; an empty line runs `flame` alone);
# without it the built-in list below runs.
# Added by Opus 5.5, chunk n5-agent, 2026-12-25 (the cobra v1.0.0 -> v1.10.2 check).
set -u
old=${1:?usage: cli-diff.sh OLD_FLAME NEW_FLAME [ARGS-FILE]}
new=${2:?usage: cli-diff.sh OLD_FLAME NEW_FLAME [ARGS-FILE]}
lists=$(cat <<'L'
--help

help
bogus
job
job --help
job submit --help
job submit --bogus
job ls --json --bogus
job logs --help
node --help
node drain
image --help
gc --help
top --help
debug --help
run-local --help
preflight --help
completion bash
__complete job
L
)
[ $# -ge 3 ] && lists=$(cat "$3")
fail=0 n=0
while IFS= read -r args; do
  n=$((n + 1))
  # shellcheck disable=SC2086
  o=$("$old" $args 2>&1; echo "exit=$?")
  # shellcheck disable=SC2086
  w=$("$new" $args 2>&1; echo "exit=$?")
  if [ "$o" != "$w" ]; then
    echo "=== DIFF: flame $args"
    diff <(echo "$o") <(echo "$w")
    fail=1
  fi
done <<< "$lists"
[ $fail = 0 ] && echo "cli-diff: $n invocations identical" || echo "cli-diff: differences found"
exit $fail
