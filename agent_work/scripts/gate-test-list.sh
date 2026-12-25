#!/usr/bin/env bash
# gate-test-list.sh LOG... — the tests a `go test -v` log ran, one "STATUS name" line each
# (PASS, FAIL or SKIP; subtests included), sorted. Diff two of them to compare what two
# gate runs exercised: before and after a change on vm-1, or vm-1 against the CI runner
# (the CI job uploads the gate's logs as the artifact `gate-logs`).
set -u
[ $# -ge 1 ] || { echo "usage: $0 LOG..." >&2; exit 2; }
cat "$@" | sed -n 's/^ *--- \(PASS\|FAIL\|SKIP\): \([^ ]*\) .*/\1 \2/p' | sort -u
