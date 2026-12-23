# The demos filled the development object store; every bucket demo then failed

Reporter: Opus 5.5, repair round (from Fable's build review, finding 7), 2026-12-23.
Area: harness / environment

What happened: every demo run pushed the ~110 MB image under its own prefix of the
`flamethrower-demo` bucket and never deleted it. SeaweedFS in `compose.yaml` has 100
volumes of 64 MB (`-volume.max=100`); after a day of demo runs it held 100/100 (65 for the
demo bucket, ~4.4 GB) and answered HTTP 500 "no writable volumes" to any sizeable upload.
Fable's `demo-s7` failed on `flame image push`, which reads like a product failure.
Cost: one failed review leg, and the time to find that the store, not the code, was full.
Fix (done): `demo_cleanup` in `scripts/lib-demo.sh` deletes its prefix and drops its
schema unless `DEMO_KEEP` is set; `scripts/clean-demo-store.sh` empties the whole demo
bucket (freeing its volumes: 100/100 → 35/100 on vm-1) and `--status` shows use. README
says what the HTTP 500 means.
Still true: `DEMO_KEEP=1` runs, killed demos (SIGKILL skips the EXIT trap) and the
`flamethrower-try` bucket (owner unknown; 334 MB, left alone) still use space. Check with
`scripts/clean-demo-store.sh --status`.
