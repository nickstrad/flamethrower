#!/usr/bin/env python3
"""Text drawing for docs/diagram/flamed-components.md: prints the block under its c4-text marker.

Edit coordinates here, then run agent_work/scripts/check-diagrams.py --update. The arrow
numbers and box names must stay in step with the Mermaid block and the tables in
flamed-components.md (see canvas.py and docs/diagram/README.md).
"""
import os
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from canvas import Canvas  # noqa: E402

c = Canvas(100,48)
c.box(0,0,26,['Operator','[Person]'])
c.box(30,0,22,['flame','[Container: CLI]'])
c.box(56,0,24,['flame-agent','[Container]'])
c.box(0,6,100,['']*34,double=True)
c.text(72,6,' flamed [Container] ')
c.box(2,9,24,['Metrics exporter','[internal/telemetry]','Prometheus text'])
c.box(30,9,34,['HTTP API','[internal/httpapi: Server]','/v1 routes, tokens, 429s'])
pl=['pgstore','[internal/pgstore]','control.Store over','pgx and sqlc;','advisory serve and','maintenance locks']
c.box(2,17,22,pl+['']*(20-len(pl)))
ol=['objstore','[internal/objstore]','control.Objects over','aws-sdk-go-v2;','presigns URLs']
c.box(74,17,24,ol+['']*(20-len(ol)))
c.box(30,17,34,['Use cases','[internal/control: Service]','Submit, Register, Heartbeat,','Claim, Uploads, Complete,','Decide, Cancel, reads'])
c.box(30,26,34,['Reaper','[control: RunReaper, 1 s tick]','leases, sessions, losses,','FINALIZING, ADMITTING, events'])
c.box(30,33,34,['Maintenance','[control: Rebuild, PlanGC,','RunGC]','flamed rebuild, flamed gc'])
c.box(2,43,22,['Postgres','[Container]'])
c.box(74,43,24,['Object store','[Container]'])
# (1)
c.put(40,3,'┬'); c.v(40,4,7); c.put(40,6,'╪'); c.put(40,8,'▼'); c.text(41,7,'(1)')
# (2)
c.put(66,3,'┬'); c.v(66,4,6); c.put(66,6,'╪'); c.put(66,7,'┘'); c.h(55,65,7); c.put(54,7,'┌'); c.put(54,8,'▼'); c.text(67,5,'(2)')
# (3)
c.put(12,3,'┬'); c.v(12,4,7); c.put(12,6,'╪'); c.put(12,8,'▼'); c.text(13,7,'(3) GET /metrics')
# (6)
c.put(12,13,'┬'); c.v(12,14,14); c.put(12,15,'└'); c.h(13,33,15); c.put(34,15,'┐'); c.put(34,16,'▼'); c.text(14,14,'(6) Snapshot')
# (4)
c.put(46,13,'┬'); c.v(46,14,15); c.put(46,16,'▼'); c.text(47,15,'(4) Go calls')
# (5) lane x=68
c.put(63,11,'├'); c.h(64,67,11); c.put(68,11,'┐'); c.v(68,12,36); c.put(68,37,'┘'); c.h(65,67,37); c.put(64,37,'◀'); c.text(69,12,'(5) GET /v1/gc')
# (7)
c.put(46,26,'┴'); c.v(46,25,25); c.put(46,24,'▲'); c.text(47,25,'(7)')
# (8)(9)
c.put(30,20,'┤'); c.h(25,29,20); c.put(24,20,'◀'); c.put(24,20,'◀'); c.text(25,19,'(8)')
c.put(63,20,'├'); c.h(64,72,20); c.put(73,20,'▶'); c.put(68,20,'┼'); c.text(69,19,'(9)')
# (10)(11)
c.put(30,28,'┤'); c.h(25,29,28); c.put(24,28,'◀'); c.text(25,27,'(10)')
c.put(63,28,'├'); c.h(64,72,28); c.put(73,28,'▶'); c.put(68,28,'┼'); c.text(69,27,'(11)')
# (12)(13)
c.put(30,35,'┤'); c.h(25,29,35); c.put(24,35,'◀'); c.text(25,34,'(12)')
c.put(63,35,'├'); c.h(64,72,35); c.put(73,35,'▶'); c.put(68,35,'┼'); c.text(69,34,'(13)')
# (14)(15)
c.put(12,38,'┬'); c.v(12,39,41); c.put(12,41,'╪'); c.put(12,42,'▼'); c.text(14,42,'(14) SQL, pgx')
c.put(86,38,'┬'); c.v(86,39,41); c.put(86,41,'╪'); c.put(86,42,'▼'); c.text(68,42,'(15) S3 API, keys')
print(c.render())
