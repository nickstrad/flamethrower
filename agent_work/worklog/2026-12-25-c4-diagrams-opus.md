# c4 (C4 diagrams and the standing rule) — Opus 5.5 — 2026-12-25

Branch / commits: `completeness/c4`: d12c404 (diagrams), a886817 (checks, gate step),
32db3aa (AGENTS.md rule), c82c9bd (regenerable text drawings, agent Release arrow),
02c3b23 (bytecode cache dropped), and the commit holding this log.

## What was done

- `docs/diagram/`: system context, containers, operator paths that bypass `flamed`, the
  components of `flamed` and `flame-agent`, and a dynamic diagram of the commit rule
  through `Complete`; each a Mermaid block for GitHub plus a text block for terminals,
  with tables tracing every box and arrow to a path, symbol or route at 14582dd.
- Format: Mermaid `flowchart`/`sequenceDiagram` (not Mermaid's experimental C4 types).
  Text: draw-visual for the sequence; hand-placed grids printed by
  `docs/diagram/diagrams/*.py` for box diagrams, because mermaid-ascii garbled the
  container graph. `/root/Software/c4-sdk` was looked at: a React browser viewer, so it
  renders neither on GitHub nor in a terminal.
- Rendering on GitHub checked by pushing and screenshotting all six pages
  (`agent_work/scripts/github-render-shot.py`); every page drew one SVG diagram, PNGs
  inspected. Terminal legibility checked with draw-visual's `snapshot.sh` at 100 columns.
  Evidence: `/root/runs/flamethrower-completeness-build-2026-12-25/c4-evidence/`.
- `check-diagrams.py` (gate step) and a `## Diagrams` work-log rule in
  `check-agent-work.sh`; 16 new selftest legs, all passing. AGENTS.md sections 0 and 5
  carry the standing rule; TEMPLATE.md gains the section; README and PLAN.md section 2
  link the diagrams.

## Pain points

- `agent_work/pain-points/2026-12-25-no-text-renderer-for-container-diagrams.md`: no
  renderer on vm-1 draws a ten-box diagram legibly as text; GitHub's Mermaid output cannot
  be fetched, only screenshotted.

## Scripts

- Added `agent_work/scripts/check-diagrams.py` (diagrams vs their tables and the code; run
  by `gate.sh`) and `agent_work/scripts/github-render-shot.py` (screenshots GitHub's
  rendering of pushed Mermaid blocks).
- Changed `agent_work/scripts/check-agent-work.sh` (`## Diagrams` section), `gate.sh` (the
  diagram step) and `gate-selftest.sh` (38 cases); index lines updated.
- Reused draw-visual's `render.py` and `snapshot.sh` from `/root/.agents/skills/draw-visual/`.
  The drawing scripts and `canvas.py` live in `docs/diagram/diagrams/`, next to what they draw.

## Knowledge

- Added `agent_work/kb/diagrams.md` (how the diagrams are drawn and checked; the
  crossings, citation and attribution slips met here).
- `docs/knowledge/`: none — the diagrams are themselves the durable document; no contract
  changed.
- Machine store: added `github-mermaid-render-check.md` (checking GitHub's Mermaid
  rendering from vm-1 with web-tools' Playwright).

## Questions

none

## Diagrams

Added every file in `docs/diagram/` (`context.md`, `containers.md`, `operator-paths.md`,
`flamed-components.md`, `commit-rule.md`, `agent-components.md`, the index and the drawing
sources); no product code changed.
