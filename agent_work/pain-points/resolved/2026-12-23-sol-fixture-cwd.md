# Unjailed VMM inherits the launcher cwd

Reporter: Sol · 2026-12-23.

The first local launcher-death fixture assumed the VMM cwd was the attempt directory. The unjailed SDK VMM inherits the clone root. The assertion failed before any signal. Its launcher PID had already been recorded in the owned scratch directory; the fixture was stopped using that exact PID after verifying cwd and exe. The corrected assertion allows the clone root or owned scratch, as the campaign contract does. This was a fixture error, not a product finding.

Resolved: b3d6e47 — corrected fixture boundaries and source snapshots; the final sequential replay has no unexpected failures.
