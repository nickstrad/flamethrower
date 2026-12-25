#!/usr/bin/env python3
"""Text drawing for docs/diagram/agent-components.md: prints the block under its c4-text marker.

Edit coordinates here, then run agent_work/scripts/check-diagrams.py --update. The arrow
numbers and box names must stay in step with the Mermaid block and the tables in
agent-components.md (see canvas.py and docs/diagram/README.md).
"""
import os
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from canvas import Canvas  # noqa: E402

c = Canvas(100,48)
c.box(10,0,24,['flamed','[Container]'])
c.box(66,0,28,['Object store','[Container]'])
c.box(0,5,100,['']*35,double=True)
c.text(30,5,' flame-agent [Container] ')
c.box(2,8,44,['ControlPlane client','[httpapi.Client, behind','agent.ControlPlane]'])
c.box(64,8,32,['Transfer','[httpapi.Transfer, behind','agent.Transfer]'])
c.box(2,16,26,['Session','[agent: Node.Run,','heartbeatLoop,','selfFenceWatch]','register, beat, fence,','drain, deregister'])
c.box(34,16,22,['Claim loop','[agent: claimLoop]','one claim_id until','answered'])
c.box(70,16,26,['Blob cache','[agent: BlobCache]','verified by digest,','pinned while in use'])
c.box(30,26,34,['Attempt worker','[agent: runGrant, RunAttempt]','one goroutine per attempt:','stage, run, collect, upload,','live logs, Complete'])
c.box(2,35,26,['cgroups','[vmm/cgroup]','attempt cgroups,','sweep, attempt guards'])
c.box(34,35,30,['Runner','[vmm/firecracker]','boots one VM, takes a','slot; jailed by default'])
c.box(2,44,26,['attempt guard','[Container: /bin/sh]'])
c.box(34,44,30,['microVM','[Container]'])
c.up(20,8,4,'(9) HTTP/JSON',ly=6,cross=5)
c.up(80,8,4,'(10) signed URLs',ly=6,cross=5)
c.up(10,16,13,'(4)',ly=14)
c.up(40,16,13,'(5)',ly=14)
c.up(84,16,13,'(8) GET',ly=14)
# (6)
c.put(60,26,'┴'); c.v(60,11,25); c.put(60,10,'┘'); c.h(47,59,10); c.put(46,10,'◀'); c.put(45,10,'┤'); c.text(61,22,'(6)')
# (7)
c.put(63,28,'├'); c.h(64,66,28); c.put(67,28,'┘'); c.v(67,14,27); c.put(67,13,'▲'); c.text(68,22,'(7)')
# (11)
c.put(63,30,'├'); c.h(64,87,30); c.put(88,30,'┘'); c.v(88,23,29); c.put(88,22,'▲'); c.text(68,31,'(11) Acquire, Release')
# (1)
c.put(27,18,'├'); c.h(28,32,18); c.put(33,18,'▶'); c.text(29,17,'(1)')
# (2)
c.put(16,23,'┬'); c.v(16,24,27); c.put(16,28,'└'); c.h(17,28,28); c.put(29,28,'▶'); c.text(18,27,'(2)')
c.down(44,21,25,'(3)',ly=23)
c.down(48,32,34,'(12) Run',ly=33)
# (13)
c.put(34,32,'┬'); c.put(34,33,'┘'); c.h(21,33,33); c.put(20,33,'┌'); c.put(20,34,'▼'); c.text(23,32,'(13)')
c.down(6,23,34,'(14) sweep',ly=30)
# (15)
c.put(34,37,'┤'); c.h(29,33,37); c.put(28,37,'◀'); c.text(29,36,'(15)')
c.down(48,40,43,'(16) exec, console',ly=42,cross=41)
c.down(14,40,43,'(17) start',ly=42,cross=41)
print(c.render())
