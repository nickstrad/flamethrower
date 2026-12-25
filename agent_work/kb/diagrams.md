# docs/diagram: how the C4 diagrams are built and checked

Working notes for the next agent who changes a diagram. The rules are in AGENTS.md
section 5 and `docs/diagram/README.md`; this is how it goes in practice.

- **One picture, three places.** Each file has a Mermaid block (GitHub), a text block
  (terminal) printed by `docs/diagram/diagrams/<name>.py`, and Boxes and Arrows tables.
  The arrow numbers tie them together; `agent_work/scripts/check-diagrams.py` fails when
  they drift, when a cited `path:Symbol` or route is gone, or when a text block is stale
  (`--update` rewrites it). It cannot see a wrong arrow: the reviewer checks the tables
  against the code.
- **Drawing on the grid** (`canvas.py`). A box with n lines is n+2 rows tall: most
  coordinate slips in c4 were from counting only the description lines. `Canvas.box`
  refuses a line wider than w-4, which caught two lines touching their border. Put the
  junction (`┬ ┴ ├ ┤`) on the box edge an arrow leaves and the head (`▲ ▼ ◀ ▶`) one cell
  short of the target edge; `╪` where an arrow crosses a double-line boundary. Write the
  title of a boundary away from the columns arrows cross it in.
- **Avoiding crossings.** Three components each calling two adapters (K3,2) is planar
  only with the adapters on either side of a vertical stack of the three; that is why
  pgstore and objstore flank Use cases, Reaper and Maintenance in flamed-components. Any
  extra arrow into the stack's bottom (here `GET /v1/gc`) has to cross; it crosses twice.
- **Citations that lie quietly.** Two of c4's first citations named the right method in
  the wrong file (`Store.GetAttempt` and `Store.JobAttempts` are in `pgstore.go`, not
  `membership.go`); the checker caught them. It did not catch a wrong attribution: the
  agent's `Release` is called by the attempt worker (`reportStoppedReason` while
  draining), not by the session's `drain`. Grep the call site (`grep -n 'cp\.'
  internal/agent/node.go`) before saying which component makes a call.
- **Not everything in `flame` goes through flamed.** `flame preflight` (service rows)
  and `flame debug audit|bucket-ls|bucket-cat` open Postgres and the bucket with
  flamed's credentials (`internal/cli/audit.go:openAudit`,
  `internal/preflight/services.go:Services`); `run-local` and preflight boot VMs
  locally. They are drawn in `operator-paths.md` so containers.md's "only flamed holds
  the credentials" stays true for every running process.
- **GitHub rendering.** Push, then `agent_work/scripts/github-render-shot.py <branch>
  /tmp/shots docs/diagram/*.md` and open the PNGs. GitHub lays out flowcharts itself
  (dagre); the layout is legible but not the text drawing's.
