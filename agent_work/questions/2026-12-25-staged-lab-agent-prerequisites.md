# The staged agent on nickstradlab: which access does it really need?

Marked: owner (Nick), with a note for the planner. Filed by Fable 5.2, chunk n1, 2026-12-25 UTC.

PLAN.md D40 says an agent on nickstradlab waits on `sudo usermod -aG kvm nick`, then the
node install as root. Building `make demo-cluster-lab-agent` showed the two are not the
same kind of need:

- `flame-agent` as shipped runs as root under a system unit (the jailer needs root, D36).
  Root opens `/dev/kvm` whatever groups `nick` is in. The `kvm` group matters only for
  `flame preflight` or `flame run-local` run as `nick`.
- What the leg cannot do without is **root for `install-node.sh`** on that host, without a
  prompt if a harness on vm-1 is to drive it. `nick` has `sudo` with a password only.

`scripts/demo-cluster-lab-agent.sh` checks both and prints the commands for both. The
sudo it asks for is one sudoers line limited to the installer's path under the release
directory, with `SETENV` for the two tokens:

    nick ALL=(root) NOPASSWD:SETENV: /home/nick/flamethrower/rel/install-node.sh

What would settle it: Nick either grants that line (and the group, as D40 says) for the
length of one run, or runs the node install by hand as root and the harness is changed to
check an agent that is already there. A node on the lab also puts Firecracker VMs beside
k3s on a 13 GiB host; whether that is wanted at all is Nick's call. The half of the script
that runs once access exists has never run.
