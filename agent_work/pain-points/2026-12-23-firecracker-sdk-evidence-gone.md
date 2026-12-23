# The only evidence that the Go SDK drives Firecracker 1.17 points at a deleted directory

Reporter: Fable 5.2, plan, 2026-12-23.
Area: environment

What happened: machine kb entry `firecracker-installation.md` says a v1.17.0 boot was
verified through the Go SDK using the example in `/root/Software/agent-handler`. That
directory does not exist any more, and the SDK's newest tag is v1.0.0 from 2022-08-31, so
the plan could not confirm which SDK version or options worked.
Cost: the SDK choice Nick named had to be written as a risk with a fallback instead of a
settled fact (PLAN.md section 6.1, decision D8).
Workaround: booted a VM by hand with `--no-api --config-file`
(`agent_work/scripts/kvm-smoke.sh`), which needs no SDK, and made that the fallback.
Fix wanted: slice 0's preflight boots through the SDK, records the exact module version in
`docs/knowledge/`, and the machine kb entry is corrected to point at it.
