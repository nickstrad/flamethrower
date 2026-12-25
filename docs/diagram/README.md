# docs/diagram — C4 diagrams of Flamethrower

How Flamethrower is built, drawn from the code at one commit, in the
[C4 model](https://c4model.com/): system context, containers, then components where they
say something the container picture and the package list do not. Each diagram shows what
is on `main`. Planned work (PLAN.md section 13 items not yet built, slice 9) is not drawn.

| Diagram | What it shows | Last checked against the code |
|---|---|---|
| [context.md](context.md) | System context: the submitter and the operator, Flamethrower as one box, and the two things outside it that it drives (Firecracker with its jailer, and each node's Linux host) | `14582dd`, 2026-12-25 |
| [containers.md](containers.md) | The four binaries, the attempt guard, the microVM, Postgres, the object store and a node's local state, with every connection: protocol, direction, who dials whom, which token or credential | `14582dd`, 2026-12-25 |
| [deployment.md](deployment.md) | Deployment: the same containers on two hosts, as `make demo-cluster` installs them. The control plane as an unprivileged user on one host, agents as root on another, the two ports that cross the network between them, and what never does | `5ca19af` plus chunk n1, 2026-12-25 |
| [operator-paths.md](operator-paths.md) | The four operator commands in `flame` that bypass `flamed`: preflight and the debug audit with `flamed`'s credentials, and VMs booted on the local host | `14582dd`, 2026-12-25 |
| [flamed-components.md](flamed-components.md) | Inside `flamed`: the HTTP API, the use cases, the reaper, maintenance (rebuild, GC), the two store adapters and the metrics exporter | `14582dd`, 2026-12-25 |
| [commit-rule.md](commit-rule.md) | A dynamic diagram: one `Complete`, numbered, through those components; intent in Postgres, commit in the bucket, confirm in Postgres (PLAN.md section 2.3) | `14582dd`, 2026-12-25 |
| [agent-components.md](agent-components.md) | Inside `flame-agent`: the session and claim loops, the attempt worker, the blob cache, the runner, cgroups and guards, and the ports to `flamed` and the bucket | `14582dd`, 2026-12-25 |

There is no component diagram of `flame` (a command per file in `internal/cli`, each
calling the typed client), `flame-init` (one file, `cmd/flame-init/main.go`) or the
stores: one would only restate the directory listing.

## Reading a diagram

Each file holds the same picture twice, then two tables.

- **A Mermaid block** for GitHub, which renders it as a graphic. Boxes follow the usual C4
  colours: people dark blue, containers blue, components light blue, stores (drawn as
  cylinders) mid blue, external systems grey. A subgraph is a boundary.
- **A text block** for a terminal or an editor, in Unicode box characters, at most 100
  columns, printed by a script in [diagrams/](diagrams/). A double line is a boundary.
- **Boxes.** Every box: what it stands for and the package, binary, file or Compose
  service it is (`path`, or `path:Symbol` for a function, type or method).
- **Arrows.** Every arrow, numbered `(N)` in both drawings: what it carries (protocol,
  routes, calls) and the code that carries it.

An arrow points from the side that acts: the caller, the side that opens the connection,
or the process that starts the other. So an arrow into `flamed` from `flame-agent` means
the agent dials; there are no arrows into a node from another host because nothing dials
one. Two arrows between the same boxes in opposite directions are two different
interactions, each with its own row.

## Changing a diagram

AGENTS.md section 5 makes it a standing rule: a change that adds, removes or moves a
process, a store, a route between them, a trust boundary or a package's responsibility
updates the affected diagram and its tables in the same change, and the work log's
`## Diagrams` section says which diagram changed or why none did.

1. Change the Mermaid block, the text block and the tables together. Keep the arrow
   numbers the same in all three; renumber in reading order when you add one.
2. The text block of each box diagram is printed by a small script in
   [diagrams/](diagrams/) named in the marker above it (`<!-- c4-text: diagrams/NAME.py
   -->`); [diagrams/canvas.py](diagrams/canvas.py) says how coordinates work. Edit the
   script, not the text, then run `agent_work/scripts/check-diagrams.py --update` to
   rewrite the block. Keep within 100 columns, attach every arrow to a box edge with a
   junction (`┬ ┴ ├ ┤`), mark a boundary crossing with `╪`, and avoid line crossings
   (`┼`); flamed-components has two, both on the `GET /v1/gc` lane.
3. [commit-rule.md](commit-rule.md) is different: its source is
   [diagrams/commit-rule.mmd](diagrams/commit-rule.mmd), the Mermaid block is a copy of
   that file, and the text block is rendered from it by the `draw-visual` skill
   (`render.py --update docs/diagram/commit-rule.md`, `DRAW_VISUAL_MAX_WIDTH=100`). Edit
   the `.mmd` file, copy it into the Mermaid block, then re-render; never edit the
   rendered text.
4. Update the "Checked against" line of each file you rechecked, and its row above.
5. Run `agent_work/scripts/check-diagrams.py`. The gate runs it too. It fails when the
   arrow numbers differ between the two drawings and the table, when a box in the table
   is missing from a drawing, when a cited path, symbol or route no longer exists, or when
   the commit-rule source and its copies disagree. It cannot tell whether a drawing is
   right; that is the reviewer's check against the tables.

GitHub renders Mermaid `flowchart` and `sequenceDiagram` blocks; the diagrams avoid
Mermaid's C4 diagram types, which Mermaid marks experimental. How the rendering was
checked: see the work log `agent_work/worklog/2026-12-25-c4-diagrams-opus.md`.
