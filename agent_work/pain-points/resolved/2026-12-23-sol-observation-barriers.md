# Observe teardown and confinement at their contract boundaries

Reporter: Sol · 2026-12-23.

The first sequential replay exposed two fixture races. A cgroup can empty just before the orphaned VMM zombie disappears from `/proc`; the test now waits within the same five-second departure bound and reacquires the exact slot inherited by that VMM. A Firecracker process name can appear during startup before all confinement observations are stable; the reserve fixture now waits for a guest console marker before inspecting credentials, capabilities, NoNewPrivs and seccomp. The original failing assertions are preserved as fixture evidence; no product bug is inferred from those instants.

The independent review also requested explicit row selection for preflight negatives, drive extraction checks, delegated service/VMM cgroup assertions, a live stalled-GET variant, live and quiescent metrics, and fresh below-threshold heartbeat and claim observations. Those are in the one repair round.

Resolved: b3d6e47 — corrected fixture boundaries and source snapshots; the final sequential replay has no unexpected failures.
