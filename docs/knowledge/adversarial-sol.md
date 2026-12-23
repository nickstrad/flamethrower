# Sol's x86 resiliency evidence (2026-12-23)

Verified by Sol against product base `e8d35f8` on `opus/build`. Exact commands, scope, runtime versions and counterexamples live in [FINDINGS-sol.md](../../agent_work/adversarial/FINDINGS-sol.md). This note records observations; it changes no product contract.

- Output drives verify at their complete logical payload boundary. Unused trailing drive space is not committed. Truncated records and payloads, zeroed records and attempt mismatches remain distinct typed errors. The real-file fixture also checks extracted files and validates an empty tree.
- The stronger slice 4 oracle requires removal of attempt directories and cgroups even while the agent is left down. The current implementation kills the VMM and empties the cgroup, but removes the leftover paths only on agent restart. SOL-1 records this conflict with startup-only cleanup; the churn demo explicitly excludes the left-down node from its cleanup inventory. No accepted work was lost in the reproduction.
- A console log contains kernel output as well as job stdout. Exact cap tests independently tee the raw console, wait for a guest marker and select the remaining byte count through real block I/O in unused output-drive space. They use the existing LogCapBytes test knob; the normal follower keeps the pinned boot args. A lost segment acknowledgement does not hide already-durable bytes from a follower.
- Free disk immediately above the raw reserve still advertises zero MiB after integer conversion. A default job's 208 MiB reservation must also fit. Tests measure the private filesystem's allocation unit and probe both the raw reserve and the job-fitting threshold. They observe a fresh heartbeat and claim below the job threshold before concluding that work was refused.

These results cover x86 only. ARM execution, emulation and Pis are outside this lane. Keep the expired-Release ABANDONED/LOST question with the planner.
