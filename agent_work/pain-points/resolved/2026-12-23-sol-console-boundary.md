# Exact console boundaries require the existing small-cap knob

Reporter: Sol · 2026-12-23.

A first 1 MiB console-cap run at cap−1 passed, but the next boot emitted 318 extra kernel bytes (SELinux deprecation and PCI messages), making the intended exact-cap trial invalid. A later noisy probe made the inferred guest payload length negative; `head -c -N /dev/zero` did not give a bounded fixture. That owned trial was cancelled via its normal CLI, and the driver exited and cleaned up its own agent.

Use the existing `AttemptPlan.LogCapBytes` contract-test knob (1024 bytes). Appending `loglevel=0` did not reliably suppress boot errors, so the final fixture keeps the pinned boot arguments. Instead the guest prints SOL-READY and waits on a real block-I/O barrier in unused trailing output-drive space. The independent capture counts the complete boot prefix; the host selects a nonnegative null-byte payload to reach the desired total after the measured reboot suffix. The normal follower includes every console byte. Driver sources are copied to scratch before execution so later edits cannot change a running traceback.

Resolved: b3d6e47 — corrected fixture boundaries and source snapshots; the final sequential replay has no unexpected failures.
