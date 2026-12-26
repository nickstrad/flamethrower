# The staged agent on nickstradlab: what it waits for

Marked: owner (Nick), with a note for the planner. Filed by Fable 5.2, chunk n1, 2026-12-25 UTC;
rewritten in the n1 repair round, 2026-12-26 UTC, after Astra's review (finding 1).

PLAN.md D40 names an agent on nickstradlab as a staged leg. Building the probe for it
showed what the leg really waits for:

- `flame-agent` as shipped runs as root under a system unit (the jailer needs root, D36).
  Root opens `/dev/kvm` whatever groups the login user is in; the `kvm` group matters only
  for `flame preflight` or `flame run-local` run as that user.
- So the leg waits for a **node installed on that host by its administrator, as root, from
  a release directory that root owns** (docs/runbook.md, "Add a node"), or for another
  bounded method the owner approves. That is the owner's gate. This repository does not
  open it and does not suggest how to.

The first version of this note, and of `scripts/demo-cluster-lab-agent.sh`, proposed a
privilege grant for the unprivileged user over an installer in that user's own home
directory. That was wrong and is withdrawn: the user who can rewrite the file would choose
what root runs. It was never applied on the host (the reviewer confirmed no privilege
change was made, and none was made in the repair).

State now: `make demo-cluster-lab-agent` is a read-only probe that always prints
`VERDICT: PENDING`. The half that would have installed a node there and run a job was never
executed and has been deleted. If the owner installs a node there, the leg still needs to be
written (a job submitted from vm-1 that must run on that node) and reviewed before it can
report anything but `PENDING`.

Also the owner's call, unchanged: a node on the lab puts Firecracker VMs beside k3s on a
13 GiB host; whether that is wanted at all.
