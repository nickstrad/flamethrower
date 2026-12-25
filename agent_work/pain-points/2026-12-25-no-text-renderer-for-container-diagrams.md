# No tool on vm-1 draws a C4 container diagram as legible text, and GitHub's rendering cannot be fetched

Reporter: Opus 5.5, chunk c4, 2026-12-25.
Area: tooling

What happened: the draw-visual skill's renderer (mermaid-ascii) drew the nine-box,
twelve-arrow container graph with arrows merged into shared lanes and junctions that read
as the wrong arrow ("7┴►" between flamed and the store looked bidirectional). Its own
reference warns at about eight nodes. Invoking the skill with no full brief returned
only questions, because it runs as a forked agent. `/root/Software/c4-sdk` renders C4
from JSON, but only as a React app in a browser: neither GitHub nor a terminal shows it.
Separately, GitHub draws Mermaid in a viewscreen iframe, so neither the page HTML nor
`gh api /markdown` shows whether a diagram rendered.
Cost: about forty minutes of drawing and tooling for the box diagrams; ten for the render
check.
Workaround: box diagrams are printed by small Python scripts on a character grid
(`docs/diagram/diagrams/canvas.py`, checked by `agent_work/scripts/check-diagrams.py`);
draw-visual is used only for the sequence diagram, where it is clean. GitHub's rendering
is screenshotted with `agent_work/scripts/github-render-shot.py` (web-tools' Playwright),
recorded in the machine store as `github-mermaid-render-check.md`.
Fix wanted: none needed here now that the scripts exist; a text renderer that handles
boundaries and ten-plus boxes would let the drawings come straight from the Mermaid source.
