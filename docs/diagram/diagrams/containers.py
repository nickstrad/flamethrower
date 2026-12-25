#!/usr/bin/env python3
"""Text drawing for docs/diagram/containers.md: prints the block under its c4-text marker.

Edit coordinates here, then run agent_work/scripts/check-diagrams.py --update. The arrow
numbers and box names must stay in step with the Mermaid block and the tables in
containers.md (see canvas.py and docs/diagram/README.md).
"""
import os
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from canvas import Canvas  # noqa: E402

c = Canvas(100,47)
c.box(0,0,31,['Submitter','[Person]','submits jobs, reads results'])
c.box(46,0,31,['Operator','[Person]','operates flamed and nodes'])
c.box(0,8,30,['flame','[Container: Go CLI]','jobs, images, nodes, top'])
c.box(44,8,30,['flamed','[Container: Go service]','API, reaper, Decide,','rebuild, offline GC'])
c.box(81,8,19,['Postgres','[postgres:17]','queue, leases,','membership'])
c.box(36,17,30,['Object store','[S3 API; SeaweedFS]','the durable record:','specs, results, blobs,','outcomes, outputs, logs'])
c.box(0,27,80,['']*17,double=True)
c.text(3,27,' Node host: one per node; nothing dials it ')
c.box(4,29,28,['attempt guard','[/bin/sh, one per','attempt]','cleans up if the agent','dies'])
c.box(40,29,30,['flame-agent','[Container: Go daemon]','claim loop, blob cache,','VM runner'])
c.box(4,38,28,['Node local state','[files, cgroups, flocks]','state dir, blob cache,','attempt dirs, cgroups,','VM slot locks'])
c.box(40,38,30,['microVM','[Firecracker VMM + guest]','kernel, read-only rootfs,','flame-init as PID 1,','no network'])
# (1)
c.v(12,5,6); c.put(12,7,'▼'); c.text(13,6,'(1)')
# (2)
c.v(50,5,5); c.h(20,50,6); c.put(50,6,'┘'); c.put(20,6,'┌'); c.put(20,7,'▼'); c.text(51,5,'(2)')
# (3)
c.v(68,5,6); c.put(68,7,'▼'); c.text(69,6,'(3) GET /metrics')
# (4)
c.h(30,42,10); c.put(43,10,'▶'); c.text(31,9,'(4) HTTP/JSON')
# (8)
c.h(74,79,10); c.put(80,10,'▶'); c.text(75,9,'(8)'); c.text(75,11,'SQL')
# (9)
c.v(52,14,15); c.put(52,16,'▼'); c.text(53,15,'(9) S3 API, keys')
# (5)
c.v(8,14,19); c.put(8,19,'└'); c.h(9,34,19); c.put(35,19,'▶'); c.text(10,18,'(5) signed URLs')
# (6)
c.h(70,71,31); c.put(72,31,'┘'); c.v(72,15,30); c.put(72,14,'▲'); c.put(72,27,'╪'); c.text(74,20,'(6) HTTP/JSON')
# (7)
c.v(48,24,28); c.put(48,23,'▲'); c.put(48,27,'╪'); c.text(49,25,'(7) signed URLs')
# (12)
c.h(33,39,31); c.put(32,31,'◀'); c.text(34,30,'(12)')
# (13)
c.v(14,36,36); c.put(14,37,'▼'); c.text(15,36,'(13)')
# (11)
c.v(44,35,35); c.put(44,36,'┘'); c.h(26,43,36); c.put(26,36,'┌'); c.put(26,37,'▼'); c.text(33,35,'(11)')
# (10)
c.v(58,35,36); c.put(58,37,'▼'); c.text(59,36,'(10)')
# (14)
c.h(33,39,41); c.put(32,41,'◀'); c.text(34,40,'(14)')

for x,y,ch in [(12,4,'┬'),(50,4,'┬'),(68,4,'┬'),(29,10,'├'),(73,10,'├'),(52,13,'┬'),(8,12,'┬'),(69,31,'├'),(48,29,'┴'),(40,31,'┤'),(14,35,'┬'),(44,34,'┬'),(58,34,'┬'),(40,41,'┤')]:
    c.put(x,y,ch)
print(c.render())

