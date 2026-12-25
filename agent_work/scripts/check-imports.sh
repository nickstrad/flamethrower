#!/usr/bin/env bash
# check-imports.sh — enforce the package boundaries of CODING-APPROACH.md section 1 and
# the library placement of PLAN.md section 5, on non-test imports.
#
# Usage: agent_work/scripts/check-imports.sh   (from anywhere in the repo; exit 1 on any breach)
set -u
cd "$(git rev-parse --show-toplevel)" || exit 2
M=github.com/nickstrad/flamethrower
ERR=0
breach() { echo "check-imports: $1 imports $2 ($3)"; ERR=1; }

is_std() { case "$1" in *.*/*) return 1 ;; *) return 0 ;; esac; }

LIST=$(go list -f '{{.ImportPath}} {{join .Imports " "}}' ./...) || { echo "check-imports: go list failed"; exit 1; }
while read -r pkg imports; do
  rel=${pkg#"$M"/}
  for imp in $imports; do
    # Test-helper packages (name ends in "test": objstoretest, runnertest, vmmtest) may use
    # test libraries; no other non-test package may import them or a test library.
    case "$rel" in
      *test) ;;
      *) case "$imp" in
           pgregory.net/rapid*|github.com/google/go-cmp*|testing) breach "$rel" "$imp" "test-only library in non-test code" ;;
           "$M"/*test) breach "$rel" "$imp" "test-helper package linked into non-test code" ;;
         esac ;;
    esac
    case "$imp" in
      github.com/jackc/pgx*|github.com/pressly/goose*)
        case "$rel" in internal/pgstore*) ;; *) breach "$rel" "$imp" "Postgres only in internal/pgstore" ;; esac ;;
      github.com/aws/*)
        case "$rel" in internal/objstore*) ;; *) breach "$rel" "$imp" "S3 SDK only in internal/objstore" ;; esac ;;
      github.com/firecracker-microvm/*)
        case "$rel" in internal/vmm/firecracker*) ;; *) breach "$rel" "$imp" "Firecracker SDK only in internal/vmm/firecracker" ;; esac ;;
      go.opentelemetry.io/*|github.com/prometheus/*)
        case "$rel" in internal/telemetry*|cmd/*) ;; *) breach "$rel" "$imp" "telemetry libraries only in internal/telemetry and cmd/" ;; esac ;;
      github.com/spf13/*)
        case "$rel" in internal/cli*|cmd/*) ;; *) breach "$rel" "$imp" "cobra only in internal/cli and cmd/" ;; esac ;;
    esac
    case "$rel" in
      internal/domain)
        is_std "$imp" || [ "$imp" = github.com/google/uuid ] || breach "$rel" "$imp" "domain: stdlib and uuid only" ;;
      internal/guestio)
        is_std "$imp" || breach "$rel" "$imp" "guestio: stdlib only (linked into flame-init)" ;;
      cmd/flame-init)
        is_std "$imp" || case "$imp" in golang.org/x/sys/*|"$M"/internal/guestio|"$M"/internal/version) ;; *) breach "$rel" "$imp" "flame-init: stdlib, x/sys, guestio and version only" ;; esac ;;
      internal/version)
        is_std "$imp" || breach "$rel" "$imp" "version: stdlib only (linked into flame-init)" ;;
      internal/control*|internal/agent*)
        case "$imp" in
          "$M"/internal/pgstore*|"$M"/internal/objstore*|"$M"/internal/httpapi*|"$M"/internal/cli*|"$M"/internal/vmm/*)
            breach "$rel" "$imp" "use cases import no adapter" ;;
        esac
        is_std "$imp" || case "$imp" in
          "$M"/*|github.com/google/uuid|golang.org/x/sync/*|golang.org/x/sys/*|github.com/cenkalti/backoff/*) ;;
          *) breach "$rel" "$imp" "use cases import no driver or SDK" ;;
        esac ;;
    esac
  done
done <<< "$LIST"

# Clock rule (strengthening step 3): internal/agent reads the time and sets timers only
# through its injected Clock, so the agent property can drive it on a fake clock. Only
# internal/agent/clock.go (the wall clock behind RealClock) may call these directly.
CLOCK_RE='time\.(Now|Since|Until|Sleep|After|AfterFunc|Tick|NewTimer|NewTicker)\('
for f in internal/agent/*.go; do
  case "$f" in *_test.go|internal/agent/clock.go) continue ;; esac
  while IFS= read -r hit; do
    [ -n "$hit" ] || continue
    echo "check-imports: $f:$hit: direct time call in internal/agent (use the node's Clock)"; ERR=1
  done <<< "$(grep -nE "$CLOCK_RE" "$f")"
done

# Budget rule (strengthening repair, review finding 2): a context deadline in
# internal/agent runs on the wall clock, so it may bound only one network call. The
# protocol's budgets (stage, run, collect) go through budgetContext on the node's Clock.
# The allowlist is by name: a context.WithTimeout whose duration is cfg.CallTimeout or
# cfg.ClaimTimeout. Any other context.WithTimeout, and every context.WithDeadline, fails.
DEADLINE_RE='context\.With(Timeout|Deadline)(Cause)?\('
CALL_DEADLINE_RE='context\.WithTimeout\(.*, ([a-z]+\.)*cfg\.(CallTimeout|ClaimTimeout)\)'
for f in internal/agent/*.go; do
  case "$f" in *_test.go) continue ;; esac
  while IFS= read -r hit; do
    [ -n "$hit" ] || continue
    printf '%s\n' "$hit" | grep -qE "$CALL_DEADLINE_RE" && continue
    echo "check-imports: $f:$hit: wall-clock context deadline in internal/agent (a protocol budget must use budgetContext; only cfg.CallTimeout/ClaimTimeout call deadlines may use context.WithTimeout)"; ERR=1
  done <<< "$(grep -nE "$DEADLINE_RE" "$f" | grep -vE '^[0-9]+:[[:space:]]*//')"
done

# Platform rule: Linux-only syscall packages stay in _linux.go files outside the guest.
[ $ERR -eq 0 ] && echo "check-imports: OK"
exit $ERR
