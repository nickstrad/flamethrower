# Follower oracles must use durable visibility and raw serial bytes

Reporter: Sol · 2026-12-23.

Two fixture assumptions were corrected before attributing any product failure. A segment can be listed and followed after its PUT persisted while its acknowledgement is held; lack of acknowledgement is not lack of visibility. The held-period oracle is an exact console prefix, not no progress. Also Firecracker's serial stream carries CRLF for guest echo output, and includes the reboot line. Byte comparisons stay raw across capture, stored logs and follower; numbered-line counts use splitlines. The initial runs are preserved as invalid-fixture evidence, not bugs.

Resolved: b3d6e47 — corrected fixture boundaries and source snapshots; the final sequential replay has no unexpected failures.
