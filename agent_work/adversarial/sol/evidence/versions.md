# Runtime versions · Sol · 2026-12-23

- Product base: e8d35f89a3e6a404ae2d8c8ddc8b25d228db8dc6 (opus/build).
- Go: go1.26.8 linux/amd64; host kernel: 6.8.0-139-generic.
- Owned Postgres image: postgres:17; binary 17.11 (Debian 17.11-1.pgdg13+2).
- Owned SeaweedFS image: chrislusf/seaweedfs:4.48; binary 4.48 530be3e37 linux amd64.
- Firecracker/jailer: /opt/lab-firecracker, v1.19.0; pins verified by preflight.
- Guest kernel SHA-256: e20e46d0c36c55c0d1014eb20576171b3f3d922260d9f792017aeff53af3d4f2.
- Guest rootfs SHA-256: 1c9bf933eb58588d8d601b63d09e34c273092982ee17a3df241391e3fdc66039 (built in the lane clone).
- Test SHA: each final replay log prints test_head; cluster drivers additionally print their immutable copied source digest. All fixed examples use seed 731; rapid controls run 20 bounded histories each. Fixed examples do not consume random draws.
- No ARM execution. VM drivers hold /run/lock/flamethrower-gate.lock; each real runner takes a standard host VM slot.
- Opus, Pi setup and lab-tools had completed before execution, each exit 0/DONE. Initial audits did not inventory Astra. The repaired per-signal audit includes its worktree and exact stdout log; final unrelated-runs-final.json records advastra.exit=0/DONE as well, with active: []. No process is selected for signalling by name or pattern.
- Completed final replay: b3d6e47, 12 PASS + SOL-1, no unexpected failure. See replay.tsv. The published SDK selection assertion is in replay-s0-preflight.log. Runtime services and recorded scratch fixtures have been removed; the setup in FINDINGS recreates them.
