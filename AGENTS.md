# Agent instructions (`AGENTS.md`)

`CLAUDE.md` is a symlink to this file. Keep every instruction here so all coding agents
follow the same rules. Machine-wide rules (seats, reviews, fresh agent per unit of work,
kill rule, STATE.md) are in `/root/.claude/CLAUDE.md`; this file adds what is specific to
this repository.

Read, in this order, before any work: [STATE.md](STATE.md), [PLAN.md](PLAN.md),
[CODING-APPROACH.md](CODING-APPROACH.md), then `agent_work/` as section 0 says.

---

## 0. `agent_work/` — mandatory for every agent, every unit of work

`agent_work/` is the agents' shared workbench (full rules:
[agent_work/README.md](agent_work/README.md)). Keeping it current is part of the work. A
unit of work that leaves it untouched is not finished and does not pass the gate.

**Before you start**

1. Read `agent_work/kb/README.md` and every kb entry that touches what you are about to
   change, plus the matching notes in `docs/knowledge/`.
2. Read the names of the files in `agent_work/pain-points/` and open the ones in your area.
   If you can fix one cheaply as part of your work, do it and mark it resolved.
3. Read `agent_work/scripts/README.md`. Before writing any script, tool or harness, reuse
   or extend one that is already there.

**While you work**

4. **Pain points are written when they happen**, one file each in
   `agent_work/pain-points/`, not reconstructed at the end. Anything that cost you more
   than a few minutes and would cost the next agent the same: a tooling gap, a confusing
   interface, a flaky step, documentation that was wrong, an environment surprise.
5. **Scripts are kept.** Any command sequence you ran twice, or that another agent could
   rerun (a verifier, a probe, a fixture generator, a log collector, a demo driver), goes
   in `agent_work/scripts/` with an index line in its README. One-off probes stay out of
   the repo.

**Before you finish — every time, no exceptions**

6. Write one work-log file, `agent_work/worklog/YYYY-MM-DD-<item>-<seat>.md`, from
   `agent_work/worklog/TEMPLATE.md`. It must fill in all four sections:
   - `## Pain points` — the files you added or updated, or `none`, with one line saying
     why there were none.
   - `## Scripts` — what you added, changed or reused, or `none`, with one line saying why.
   - `## Knowledge` — the `agent_work/kb/` and `docs/knowledge/` entries you added or
     updated, or `none` with a reason.
   - `## Questions` — anything you could not settle, filed in `agent_work/questions/`.

   When the change touches product code or its deployment (`cmd/`, `internal/` outside
   tests, `compose.yaml`, `deploy/`) or `docs/diagram/`, it also fills in a fifth:
   - `## Diagrams` — the `docs/diagram/` files you changed, or `none` with a reason: why
     the change moves no process, store, route, trust boundary or package responsibility
     (section 5).
7. If you used a script and it was wrong or out of date, fix it or delete it and update
   its index line, including the "last run" note.
8. Run `agent_work/scripts/check-agent-work.sh <base-ref>`. It fails if your change has no
   new work-log file, if the file leaves a section empty (`## Diagrams` included, when
   item 6 requires it), if it names a file that does not exist, or if a script in
   `agent_work/scripts/` has no index line. The standard gate runs it.

"None" is an allowed answer; silence is not. A reviewer treats a work log that says `none`
for pain points on a change that visibly fought the tooling as a defect.

`agent_work/kb/` holds working knowledge: how the work went, gotchas, tool quirks.
`docs/knowledge/` holds durable contracts: what a caller of a package may rely on, and
verified facts about the environment the project depends on. If they disagree,
`docs/knowledge/` and the code win. Environment facts that matter beyond this repository
also go in the machine store (`kb --global`, via the `update-knowledge-store` skill).
Nothing in `agent_work/` is imported by product code.

---

## 1. The plan is the contract

- Build one slice (or one named part of a slice) per unit of work, in the order PLAN.md
  section 8 gives. A slice is finished only when its harness prints `VERDICT: PASS`, its
  properties pass, and every earlier slice's demo still passes.
- The invariants in PLAN.md section 7 are numbered. Tests cite them. Changing, adding or
  dropping one is a plan change: edit PLAN.md in the same commit and say so in the work log.
- The contracts in PLAN.md section 2 (identities, the commit rule, `Decide`, sessions,
  the wire replay rules) and the drive format in section 4.1 are settled. Build them as
  written.
- Decisions in PLAN.md section 10 stand until the plan is changed. If evidence shows one is
  wrong, stop, write the evidence in `agent_work/questions/` marked `owner` or `planner`,
  and carry on with whatever does not depend on it.
- Questions in PLAN.md section 11 belong to Nick. Do not answer them yourself.

## 2. Testing

- Property-driven development with `pgregory.net/rapid`, as CODING-APPROACH.md section 8
  describes. Write the property first.
- **No deterministic simulation testing in this repository.** No simulated network, no
  virtual scheduler. Stateful properties run the real code against real Postgres with an
  injected clock. Races are tested with real concurrent calls held at I/O barriers, and
  crashes with the real binaries and `FLAME_CRASH_AT` (PLAN.md section 7).
- A harness verdict is `PASS`, `FAIL` or `PENDING (<leg>)`. Never report a leg that did
  not run as a pass.
- Every `*_test.go` file starts with the story header.

## 3. Dependencies and boundaries

- Use the approved libraries (PLAN.md section 5). Adding one follows CODING-APPROACH.md
  section 2 and adds its row to that table in the same change.
- `internal/domain`, `internal/control`, `internal/agent` and `internal/guestio` import no
  adapter, driver or SDK. `agent_work/scripts/check-imports.sh` enforces it once slice 0
  lands.

## 4. This host

- vm-1 is shared and small (4 vCPUs, 7 GiB). Serialize tests and demos that boot VMs. Do
  not run more than four microVMs at once: every launch takes one of the four slot locks
  in `/run/lock/flamethrower-vm-slots/` (PLAN.md section 2.4), in every worktree.
- **Kill rule.** Never kill by pattern: no `pkill`, no `killall`, no `pgrep -f`. Kill only
  a PID you recorded when you started the process, after checking `/proc/<pid>/cwd` is your
  worktree or attempt directory; or a VMM through the per-attempt cgroup your own agent
  created for it. Then confirm other runs on the host are still alive.
- Firecracker for this project is the v1.19.0 pair under `/opt/lab-firecracker` with
  guest kernel 6.1.155, used by explicit path and checked by digest (PLAN.md section 6.1).
  It belongs to lab-tools: never modify it. `/usr/local/bin/firecracker` (v1.17.0) is for
  `kvm-smoke.sh` only.
- Flamethrower is x86_64 only (PLAN.md D26). Do not add builds, images, demo legs or
  code paths for another architecture without a plan change.
- Never pull a node's power as a test without Nick's word (PLAN.md section 11, question 4).
- Ports 5432, 8333 and 18333 belong to other projects. Use the ports in this repository's
  `compose.yaml` and never stop a container you did not start.
- `/dev/kvm` can look absent inside a sandbox when it is present on the host. Check with
  `agent_work/scripts/kvm-smoke.sh` from the context that will launch the VM before
  concluding anything.
- The shared images in `/var/lib/firecracker/` are read-only for everyone. Copy, never
  boot them writable in place.
- Scratch files go under `/tmp/flamethrower-<task>/`; detached runs write an exit file
  under `/root/runs/`.

## 5. Documentation

Whenever a command, flag, `make` target, table, bucket key or API route is added or
changed, update in the same change: `README.md` (what works, how to run each demo),
PLAN.md if the layout or schema in sections 3–5 changed, and `STATE.md`.

The C4 diagrams in [docs/diagram/](docs/diagram/README.md) show the code as it is on
`main`. Any change that adds, removes or moves a process, a store, a route between them, a
trust boundary or a package's responsibility updates the affected diagram and its
traceability tables in the same change, and the work log's `## Diagrams` section names the
diagram that changed or says why none did. Planned work is not drawn until it is built.
`agent_work/scripts/check-diagrams.py`, which the gate runs, fails when a cited path,
symbol or route no longer exists or a drawing disagrees with its tables; whether the
picture is still true is for you and the reviewer to check.

## 6. The gate

```sh
agent_work/scripts/gate.sh <base-ref>
```

Defined in CODING-APPROACH.md section 9 and built in slice 0. Until it exists, run
`agent_work/scripts/check-agent-work.sh <base-ref>` by hand.
