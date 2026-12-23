#!/usr/bin/env bash
# demo-s1-arm64.sh — slice 1, emulated-guest leg (PLAN.md section 9). Needs
# qemu-system-aarch64 on vm-1, which is Nick's call (PLAN.md section 11, question 5).
# Without it the leg reports PENDING and never PASS.
set -u
if ! command -v qemu-system-aarch64 >/dev/null; then
  echo "== demo-s1-arm64: emulated aarch64 guest"
  echo "  PENDING qemu-system-aarch64 is not installed (PLAN.md section 11, question 5)"
  echo "VERDICT: PENDING (emulated-arm64)"
  exit 0
fi
echo "VERDICT: PENDING (emulated-arm64: driver not written; qemu present)"
