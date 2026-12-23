# What is rebuild's administrative policy for corrupt durable documents?

Owner: planner
Reporter: Sol/Codex, 2026-12-23.
Status: open; no product break or implementation decision asserted.

The s7-damage case in agent_work/adversarial/FINDINGS-sol.md (L237-1) truncates one
object in each disposable copy. Audit rejects all four damaged copies. Rebuild exits
zero while reporting unreadable spec/result keys; damaged spec inserts no row,
damaged result projects PENDING. Damaged output/outcome leave terminal metadata,
but audit rejects winner bytes. Every restored control passes audit.

Settle whether unreadable durable documents must produce a nonzero rebuild exit,
and whether serving its partial projection is permitted. The current plan does not
specify that administrative corruption policy. This question blocks no completed
case verdict; it remains a lead rather than a correctness allegation.

Reproduce: bash agent_work/adversarial/sol/run.sh s7-damage 731 after README setup.
