#!/usr/bin/env python3
"""Text drawing for docs/diagram/deployment.md: prints the block under its c4-text marker.

Edit coordinates here, then run agent_work/scripts/check-diagrams.py --update. The arrow
numbers and box names must stay in step with the Mermaid block and the tables in
deployment.md (see canvas.py and docs/diagram/README.md).
"""
import os
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from canvas import Canvas  # noqa: E402

c = Canvas(98, 29)
# The control host and what runs on it.
c.box(0, 0, 68, [''] * 15, double=True)
c.text(3, 0, ' Control host: no root; systemd --user, Docker Compose ')
c.box(3, 2, 22, ['Postgres', '[Compose service]', '127.0.0.1:35432', 'loopback only'])
c.box(33, 2, 32, ['flamed', '[user unit flamed.service]', 'listens on ADDR:7700,', 'metrics on loopback'])
c.box(43, 9, 22, ['Object store', '[Compose service]', 'S3 on ADDR:38333'])
c.put(33, 4, '┤'); c.h(26, 32, 4); c.put(25, 4, '◀'); c.text(26, 3, '(5) SQL')
c.put(54, 7, '┬'); c.put(54, 8, '▼'); c.text(56, 8, '(6) keys')
# The CLI, on any host that reaches the two ports.
c.box(74, 2, 24, ['flame', '[CLI]', 'on any host that', 'reaches the two', 'ports: a node, the',
                  'control host,', 'another machine', 'on the tailnet', '', ''])
c.put(74, 4, '┤'); c.h(66, 73, 4); c.put(65, 4, '◀'); c.put(67, 4, '╪'); c.text(69, 3, '(1)')
c.put(74, 11, '┤'); c.h(66, 73, 11); c.put(65, 11, '◀'); c.put(67, 11, '╪'); c.text(69, 10, '(2)')
# A node host.
c.box(0, 20, 68, [''] * 7, double=True)
c.text(3, 20, ' Node host: root, system unit ')
c.text(3, 27, 'nothing dials this host')
c.box(3, 22, 25, ['microVM', '[jailed Firecracker]', 'uid 64000, no network'])
c.box(33, 22, 32, ['flame-agent', '[system unit, root]', 'no listening socket'])
c.put(33, 24, '┤'); c.h(29, 32, 24); c.put(28, 24, '◀'); c.text(29, 23, '(7)')
c.put(36, 22, '┴'); c.v(36, 9, 21); c.put(36, 8, '▲'); c.put(36, 16, '╪'); c.put(36, 20, '╪')
c.text(10, 18, '(3) HTTP/JSON, join token')
c.put(58, 22, '┴'); c.v(58, 15, 21); c.put(58, 14, '▲'); c.put(58, 16, '╪'); c.put(58, 20, '╪')
c.text(60, 18, '(4) signed URLs')
print(c.render())
