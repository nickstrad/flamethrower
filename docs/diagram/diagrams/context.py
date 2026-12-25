#!/usr/bin/env python3
"""Text drawing for docs/diagram/context.md: prints the block under its c4-text marker.

Edit coordinates here, then run agent_work/scripts/check-diagrams.py --update. The arrow
numbers and box names must stay in step with the Mermaid block and the tables in
context.md (see canvas.py and docs/diagram/README.md).
"""
import os
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from canvas import Canvas  # noqa: E402

c = Canvas(84,30)
c.box(0,0,36,['Submitter','[Person]','prepares and submits jobs,','follows logs, reads results'])
c.box(46,0,36,['Operator','[Person]','runs flamed and the node agents,','drains nodes, GC, rebuild, audit'])
c.box(14,10,52,['Flamethrower','[Software system]','runs batch jobs in Firecracker microVMs on a','cluster of nodes that join and leave; Postgres','holds live data, an S3 object store the record'])
c.box(0,23,36,['Firecracker and jailer','[External software, v1.19.0]','/opt/lab-firecracker, installed','by lab-tools; read-only here'])
c.box(46,23,36,['Node Linux host','[External system]','KVM, cgroup v2, systemd;','x86_64 only'])
c.v(16,6,8); c.put(16,9,'▼'); c.put(16,5,'┬'); c.text(17,7,'(1) flame CLI')
c.v(60,6,8); c.put(60,9,'▼'); c.put(60,5,'┬'); c.text(61,7,'(2) flame, flamed')
c.v(24,17,21); c.put(24,22,'▼'); c.put(24,16,'┬'); c.text(25,19,'(3) one VMM')
c.text(25,20,'per attempt')
c.v(48,17,21); c.put(48,22,'▼'); c.put(48,16,'┬'); c.text(49,19,'(4) /dev/kvm,')
c.text(49,20,'cgroups')
c.v(64,18,22); c.put(64,17,'▲'); c.put(64,23,'┴'); c.text(66,19,'(5) systemd')
c.text(66,20,'starts the agent')
print(c.render())
