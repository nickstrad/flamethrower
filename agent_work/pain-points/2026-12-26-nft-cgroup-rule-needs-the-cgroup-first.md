# An nftables cgroup rule cannot be added before the cgroup exists, and a unit's cgroup is new at every start

Reporter: Fable 5.2, chunk n1 repair round, 2026-12-26 UTC.
Area: `scripts/demo-cluster.sh`, and any harness that attributes network traffic to a
systemd unit.

`nft add rule ... socket cgroupv2 level N "<path>"` resolves the path to a cgroup when the
rule is added. A system unit's cgroup (`system.slice/<unit>.service`) does not exist until
the unit starts and is removed and made anew at each restart. So a rule on the unit's own
cgroup can only be added after the unit's first process is already running, and stops
matching after a restart. The first version of the cluster demo re-added the rule after
each start and each restart; the reviewer pointed out that everything a unit dialed before
that was unobserved, and "every connection" was more than the harness had seen.

What works (probed on vm-1): put the unit in a slice of your own that you start first.
`systemctl start myslice.slice` makes `/sys/fs/cgroup/myslice.slice`, and it keeps the same
cgroup (same inode) while units in it start, are SIGKILLed and restarted, stop, and are
reinstalled, until the slice is stopped. A `level 1 "myslice.slice"` rule added before the
first install then sees every process of every unit in it. Place a unit there without
editing it with a runtime drop-in, `/run/systemd/system/<unit>.service.d/*.conf` holding
`[Service]` and `Slice=myslice.slice`, written before the unit is installed. No dash in the
slice name: `a-b.slice` is nested under `a.slice` and is then at level 2.

Cost: about 40 minutes to find a way to watch a unit from before its start. `NFTSet=` in
the unit (systemd 255) would also need a unit setting and was not tried.
