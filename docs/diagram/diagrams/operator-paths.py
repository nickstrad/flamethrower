#!/usr/bin/env python3
"""Text drawing for docs/diagram/operator-paths.md: prints the block under its c4-text marker.

Edit coordinates here, then run agent_work/scripts/check-diagrams.py --update. The arrow
numbers and box names must stay in step with the Mermaid block and the tables in
operator-paths.md (see canvas.py and docs/diagram/README.md).
"""
import os
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from canvas import Canvas  # noqa: E402

c = Canvas(86,22)
c.box(0,0,34,['Operator','[Person]'])
c.box(0,7,34,['flame','[Container: Go CLI]','preflight, debug audit,','debug bucket-ls/cat, run-local'])
c.box(54,0,30,['Postgres','[Container]'])
c.box(54,7,30,['Object store','[Container]'])
c.box(54,15,30,['microVM','[Container, on this host]','no flamed, no agent'])
c.put(12,3,'┬'); c.v(12,4,5); c.put(12,6,'▼'); c.text(13,5,'(1)')
c.put(33,8,'├'); c.h(34,42,8); c.put(43,8,'┘'); c.v(43,3,7); c.put(43,2,'┌'); c.h(44,52,2); c.put(53,2,'▶'); c.text(45,1,'(2) SQL')
c.put(33,9,'├'); c.h(34,52,9); c.put(53,9,'▶'); c.text(36,10,'(3) S3 API, keys')
c.put(15,12,'┬'); c.v(15,13,16); c.put(15,17,'└'); c.h(16,52,17); c.put(53,17,'▶'); c.text(17,16,'(4) exec, own cgroup root')
print(c.render())
