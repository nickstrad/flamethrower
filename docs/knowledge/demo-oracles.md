# Demo oracles held to PLAN.md section 8

What each slice demo checks, sentence by sentence against the plan. A demo's `VERDICT: PASS`
covers the rows marked `holds` and nothing else. When a demo or a slice oracle changes,
change its rows in the same commit; a check weaker than the plan's sentence is a filed
question, never a silent choice.

`before` is the state at 2b8d091; `now` is after the strengthening pass of 2026-12-23,
updated by the follow-up batch of the same day (`opus/followups`: slice 4's left-down
cleanup and its cancel leg). Line numbers are of the strengthening change. Quotes are
shortened.

| Verdict | before | now |
|---|---|---|
| holds | 26 | 58 |
| weaker | 26 | 2 |
| missing | 7 | 0 |

The platform became x86_64 only on 2026-12-23 (PLAN.md D26). Every row that was pending
on, or existed only for, another architecture was removed, and slice 5's rows were
rewritten for its x86-only demo; the counts above are over the rows that remain (the new
slice 5 drain row has no "before").

## Negative legs

A check of an absence or a refusal is given a case that must fail. The helpers are in
`scripts/lib-demo.sh` (`expect_fail`, `tamper_audit`, `cg_canary`, `vmm_canary`); their
lines in a demo's output say `negative leg`. The gate's own checks are exercised on canned
input by `agent_work/scripts/gate-selftest.sh`.

Two checks could pass without being able to fail. "The no-VM node was granted nothing"
(slice 4) did: in the run that added the control, no grant at all was made after that node
joined. "No VMM survived its agent" (slice 3) would have passed had no VMM been found.
A check over an empty glob or an empty set needs a positive control beside it.

## Slice 0

| PLAN.md | Check | before | now | Note |
|---|---|---|---|---|
| "each row is pass, fail or `PENDING` with its evidence" | `demo-s0.sh:77` | missing | weaker | Status and evidence are now checked. Two `INFO` rows (`host`, `firecracker version`) are a product deviation: [question](../../agent_work/questions/2026-12-23-preflight-info-rows.md). |
| "the verdict is `PASS` only if every row passed" | `demo-s0.sh:56`, `demo-s0.sh:91` | holds | holds | Negative: a wrong Firecracker, kernel or rootfs digest makes the row and the verdict FAIL. |
| "KVM usable, the pinned Firecracker pair and kernel ... cgroup v2 ... launcher qualification table ... Postgres ... SeaweedFS ... with conditional writes" | `demo-s0.sh:72` | missing | holds | A report that omitted a row used to pass. |
| "one static linux/amd64 artifact ... run with explicit kernel and rootfs paths and digests" | `demo-s0.sh:24`, `demo-s0.sh:52` | holds | holds | Negative: `/bin/ls` fails the static check. |
| "`--remote` adds the checks of section 4.2" | `demo-s0.sh:100`, `demo-s0.sh:104` | missing | holds | Run on vm-1 against this run's flamed; no second host is exercised. |

## Slice 1

| PLAN.md | Check | before | now | Note |
|---|---|---|---|---|
| "fixed fixtures; for each case the expected classification, exit code and the SHA-256 of the expected output payload" | `demo-s1.sh:28`, `demo-s1.sh:60` | holds | holds | `log_truncated` must now also be false outside the chatty case. |
| "No database or bucket is consulted" | `demo-s1.sh:39` | holds | holds | By construction: `flame run-local` takes neither. |
| "one case per row of the classification table ... plus a guest that leaves children running" | `demo-s1.sh:63`, `demo-s1.sh:71` | holds | holds | Row 5 gained a real-guest case in chunk n5-agent (D32): `output_link` (a symlink in `/work/out`) must read `FAILED output_invalid` with exit 0, publish nothing to `--out` (negative leg), and print flame-init's refusal naming the link on the console. Before D32 that guest read `guest_crashed`. Rows 3's new reasons (`stage_failed`, `collect_failed`, `artifact_conflict`) need a control plane and are held by `internal/agent/reasons_test.go`, not by a demo. |
| "killing the launching process mid-run and showing no VMM survives" | `demo-s1.sh:93` | holds | holds | The VMM must be seen before the kill. |
| "leaves the verified output in a directory" | `demo-s1.sh:75`, `demo-s1.sh:78` | missing | holds |  |

## Slice 2

| PLAN.md | Check | before | now | Note |
|---|---|---|---|---|
| "for each job, `result.json` exists" | `demo-s2.sh:60` | holds | holds |  |
| "its winner's `outcome.json` matches it" | `demo-s2.sh:60` | holds | holds |  |
| "`output.tar` hashes to the outcome's digest and to the fixture" | `demo-s2.sh:65` | holds | holds | Negative: a wrong fixture digest. |
| "and the row agrees with the bucket" | `demo-s2.sh:70`, `demo-s2.sh:74` | weaker | holds | The audit compared state and decision bytes only. It now compares every spec and result column (`internal/cli/audit.go`). |
| "submit five jobs (one failing), print the bucket tree and the rows" | `demo-s2.sh:45` | holds | holds |  |
| "runs the object-store contract harness against SeaweedFS and prints its table" | `demo-s2.sh:85`, `demo-s2.sh:92` | weaker | holds | A run that matched no test printed `ok` and passed. |

## Slice 3

| PLAN.md | Check | before | now | Note |
|---|---|---|---|---|
| "every job terminal with exactly one result" | `demo-s3.sh:183`, `demo-s3.sh:199` | holds | holds |  |
| "specs = jobs submitted" | `demo-s3.sh:183`, `demo-s3.sh:178` | weaker | holds | The counts were printed, not compared. |
| "no job charged more than `max_attempts`" | `demo-s3.sh:205` | holds | holds |  |
| "every winner verified as in slice 2" | `demo-s3.sh:199`, `demo-s3.sh:114` | weaker | holds | No fixture digests before: a winner with the wrong bytes passed. |
| "no `ADMITTING` or `FINALIZING` row left" | `demo-s3.sh:203`, `demo-s3.sh:204` | holds | holds |  |
| "every convergence happened with no new user request" | `demo-s3.sh:55`, `demo-s3.sh:97` | weaker | holds | At `submit.after_spec` the client stayed alive and could resend; it is now killed with flamed. |
| "20 jobs including failures and a timeout" | `demo-s3.sh:185` | weaker | holds | Printed before, not checked. |
| "`flamed` killed ... at each named crash point in turn and restarted" | `demo-s3.sh:192` | holds | holds | New: the set of points reached is compared with the source. Strengthening step 3 added `agent.after_register` and `agent.after_session_file`; the demo crashes the agent at each and requires a new registration. Since chunk n5-agent (session file before Register, PLAN.md 13.1) both must re-register within 5 s, half the session TTL; the 13 s wait for `after_register` (deferred minor a6) is gone. |
| "the agent killed mid-run and mid-upload" | `demo-s3.sh:117`, `demo-s3.sh:129` | weaker | holds | A kill with no VMM found passed. Mid-upload is a crash point, the method of section 7. |
| "the object store stopped for ten seconds while heartbeats continue" | `demo-s3.sh:152` | weaker | holds | Only "agent still alive" was checked. |

## Slice 4

| PLAN.md | Check | before | now | Note |
|---|---|---|---|---|
| "every job terminal with one result" | `demo-s4.sh:195`, `demo-s4.sh:271` | holds | holds |  |
| "every grant went to a node that was `ACTIVE` when it was granted (from `job_events`)" | `demo-s4.sh:198`, `demo-s4.sh:204` | weaker | holds | Read `attempts` before (review t5). Negative: planted grants. |
| "each cancelled job's result is `CANCELLED` or the success that beat it, and the CLI printed the same" | `demo-s4.sh:231`, `demo-s4.sh:31` | holds | holds | The race against a finishing job is timed, not forced. |
| "no VMM process ... is left on any node, including the one left down (checked on the host, not in SQL)" | `demo-s4.sh:239`, `demo-s4.sh:242` | holds | holds | New: a host-wide process scan, and planted processes. |
| "no attempt directory or cgroup is left on any node, including the one left down" | `demo-s4.sh` (`leftovers`, a1 included) | weaker | holds | SOL-1 fixed 2026-12-23 (opus/followups): each attempt's guard removes its state when the agent dies; a1 is checked while still down. The guard retries the cgroup's removal until it is gone (F1 repair: a VMM that is still exiting keeps it busy); demo-s4 often kills a1 before its VMM starts, so the running-VMM case is held by `TestLeftDownNodeKeepsNoAttemptState` (slow-dying stand-in) and `agent_work/scripts/sol-left-down.sh`. [answered question](../../agent_work/questions/answered/2026-12-23-slice4-left-down-cleanup.md) |
| "the node without the capability was granted nothing" | `demo-s4.sh:221` | weaker | holds | Vacuous before: a5 joined after every job had been granted. |
| "the copied-identity agent exited and did not loop" | `demo-s4.sh:133` | holds | holds |  |
| "kill one agent with SIGKILL by its recorded PID during launch" | `demo-s4.sh:73` | weaker | holds | The attempt's state at the kill was not checked. |
| "and another during upload" | `demo-s4.sh:51` | weaker | weaker | A crash point, not a SIGKILL (review t5). [question](../../agent_work/questions/2026-12-23-demo-s4-upload-kill.md) |
| "leave one down; start a fourth; drain one; freeze one ...; start a second agent on a copied state directory" | `demo-s4.sh:76`, `demo-s4.sh:95`, `demo-s4.sh:119`, `demo-s4.sh:126` | holds | holds |  |
| "cancel three jobs, one of them just as it finishes" | `demo-s4.sh:232` | holds | holds |  |
| (demonstrable) "a killed node's work is rerun elsewhere; a restarted agent takes its node over; a frozen one is fenced and rejoins" | `demo-s4.sh:263`, `demo-s4.sh:265`, `demo-s4.sh:267` | missing | holds |  |
| (demonstrable) "A drained node hands work back" | `demo-s4.sh:183`, `demo-s4.sh:187` | weaker | holds | Every job finished inside the drain deadline before, so nothing was ever handed back. |
| (property) "cancel against late success ... with `flamed` killed on both sides of the result write" | `internal/clustertest/cancel_crash_int_test.go` (`TestCancelCrashAtResultWrite`, in `make test-int`) | missing | holds | Real `flamed` killed by `FLAME_CRASH_AT` at `decide.after_intent` and `decide.after_result`; each crashed run must settle as the uncrashed baseline. A test, not a demo step. |

## Slice 5

| PLAN.md | Check | before | now | Note |
|---|---|---|---|---|
| "every attempt ran on a node whose architecture is in the job's effective set" | `demo-s5.sh:94`, `demo-s5.sh:103` | holds | holds | Only an amd64 node runs. Negative: a planted empty arch set is counted. |
| "a job no node can hold stays `PENDING` with `no_eligible_node` and is never dispatched" | `demo-s5.sh:84`, `demo-s5.sh:91` | holds | holds | Was an arch pin with no node; now a 4-vCPU job on a 2-vCPU node. |
| "a job pinned to an architecture the platform does not support is refused at submit and writes nothing" | `demo-s5.sh:64`, `demo-s5.sh:88` | weaker | holds | Negative: the same listing shows an accepted job. |
| "stopping the service drains and deregisters the node" | `demo-s5.sh:108` | - | holds |  |
| "the jailer is on by default" (D36, chunk n2-code) and the shipped unit runs it | `demo-s5.sh:71`, `demo-s5.sh:74` | - | holds | The unit is `deploy/systemd/flame-agent.service` with only its three host paths changed (the demo counts the changed lines); its VMM must run as uid 64000 under the unit's cgroup, and no VMM seen there is a FAIL. |

## Slice 6

| PLAN.md | Check | before | now | Note |
|---|---|---|---|---|
| "the bytes the CLI showed equal the concatenation of the uploaded segments" | `demo-s6.sh:62`, `demo-s6.sh:13` | weaker | holds | Compared the follower with the CLI's own second read before. The harness now reads the segment objects itself. |
| "a job that prints for a minute, followed live ..., with the delay" | `demo-s6.sh:51`, `demo-s6.sh:74` | holds | holds | The plan gives no delay bound; it is printed. |
| "`flame top` shows nodes, queue depth, queue age and running attempts; metrics are exported" | `demo-s6.sh:38`, `demo-s6.sh:42` | weaker | holds | Printed, not checked. Queue depth and age are 0 in this run. |

## Slice 7

| PLAN.md | Check | before | now | Note |
|---|---|---|---|---|
| "the rebuilt rows equal the projection in section 3.2 computed from the bucket" | `demo-s7.sh:75`, `demo-s7.sh:74` | weaker | holds | Only state and decision bytes were compared. |
| "the second rebuild changes nothing" | `demo-s7.sh:79`, `demo-s7.sh:88` | weaker | holds | The digest skipped columns; it now covers whole rows. |
| "agents from the old epoch were fenced and their late completions refused" | `demo-s7.sh:101`, `demo-s7.sh:114`, `demo-s7.sh:115` | weaker | holds | The fence count was computed and ignored; any 409 passed. |
| "unfinished jobs ran again and finished" | `demo-s7.sh:108` | weaker | holds | Only "all terminal" was checked. |
| "after GC every retained spec, image tag and winning attempt was read back and verified, blob by blob" | `demo-s7.sh:142`, `demo-s7.sh:145` | holds | holds |  |
| "Never: specs, results, manifests, winners"; deletes "blobs unreachable" | `demo-s7.sh:148`, `demo-s7.sh:150` | missing | holds |  |
| "`flamed gc --delete` ... cannot run beside a serving `flamed`" | `demo-s7.sh:130`, `demo-s7.sh:137` | weaker | holds | Only the other direction was tried. |

## Slice 8

| PLAN.md | Check | before | now | Note |
|---|---|---|---|---|
| "running jobs finished correctly through the flood" | `demo-s8.sh:128`, `demo-s8.sh:186` | weaker | holds | No fixture digests; nothing required a job to be running. |
| "a rejected submit left no `spec.json` and no `jobs` row" | `demo-s8.sh:168`, `demo-s8.sh:175` | holds | holds |  |
| "a job that tries to exhaust memory and a fork bomb, both contained" | `demo-s8.sh:100`, `demo-s8.sh:103`, `demo-s8.sh:109` | weaker | holds | A missing cgroup root skipped the leftover check silently. |
| "a host disk filled to the reserve" | `demo-s8.sh:88`, `demo-s8.sh:91` | weaker | holds | A dead agent would also have been "offered no work". `probe-s8` holds the boundary to the block; since chunk n5-agent its window under the reserve requires no claim at all (PLAN.md section 4 step 3: "the agent claims nothing"), and its window above the reserve still requires claims, so the zero is not a blind counter. Drives already staged are subtracted too (`internal/agent/diskgate_test.go`; no demo stages a drive while filling the disk). |
| "a submit flood answered with fast rejections while running work is unaffected" | `demo-s8.sh:162`, `demo-s8.sh:182` | holds | holds |  |
| "Firecracker under the jailer" | `demo-s8.sh:137`, `demo-s8.sh:140`, `demo-s8.sh:25` | weaker | holds | With `DEMO_JAILER=` the demo printed `PASS`; now `PENDING (jailer)`. |

## Install (D35, D39; chunk n2-install, not a slice)

`make demo-install` (`scripts/demo-install.sh`) holds PLAN.md section 13.2's D35 and D39
and the brief's acceptance list. It is new, so there is no `before`.

| PLAN.md / brief | Check | now | Note |
|---|---|---|---|
| D35 "a node bootstrap script installs the pinned Firecracker and jailer release and the guest kernel under `/opt/flamethrower`, each checked against `images/pins.env`" | `demo-install.sh:177`, `demo-install.sh:180` | holds | Into a scratch prefix, not `/opt/flamethrower` (absent on vm-1, checked unchanged at `:333`). The download leg runs on a cold cache; later runs read the same pinned files from the cache, each checked again. |
| "refuses on mismatch ... before installing anything" | `demo-install.sh:294` | holds | Negative leg twice: the tarball pin and the kernel pin edited in a copy of the release; neither prefix, `/etc` dir nor unit exists afterwards. |
| "runs `flame preflight` (and `--remote`) and refuses to enable the unit unless the verdict is `PASS`" | `demo-install.sh:179`, `demo-install.sh:307` | holds | Negative leg: a control URL nothing answers fails `remote: flamed reachable`; the unit is installed, disabled and inactive. |
| "`pins.env` ... shipped with the release artifacts so `preflight` needs no checkout" | `demo-install.sh:180` | holds | The `layout` INFO row must say "installed release". |
| "idempotent on rerun; `--uninstall` removes what it installed and nothing else" | `demo-install.sh:255`, `demo-install.sh:271`, `demo-install.sh:325`, `demo-install.sh:329` | holds | Rerun twice (rotation, upgrade). Negative leg: a planted file in the uninstalled prefix is found. `/opt/lab-firecracker`, `/usr/local/bin/firecracker` (`:332`), `/etc/systemd/system` (`:334`) unchanged. |
| D39 "`flamed` runs under a systemd unit that restarts it ... and migrates before serving: ... a user unit" | `demo-install.sh:147`, `demo-install.sh:157`, `demo-install.sh:158`, `demo-install.sh:213`, `demo-install.sh:214` | holds | Restart forced by terminating the lock's Postgres session: one more `NRestarts`, a new PID, the log line, healthz answering. The system unit is shipped and rendered by the same script but not started by the harness (question filed). |
| "credentials from an environment file, explicit bind addresses and persistent volumes" | `demo-install.sh:142`, `demo-install.sh:144`, `demo-install.sh:145`, `demo-install.sh:154` | holds | Persistence across restarts: the job survives the lock-loss restart (`:215`) and the upgrade (`:281`). |
| Brief: "needs no root at any step" (user mode) | `demo-install.sh:131`, `demo-install.sh:133` | holds | The installer also refuses `--user` as root. Creating the user, linger and the docker group are root's, and stand for what nickstradlab already has (D40). |
| Brief: "never recreate or stop the development services" | `demo-install.sh:159`, `demo-install.sh:331` | holds | Container IDs and start times compared. |
| D39 "the runbook holds the procedures: install, upgrade, database lost, store full, lock lost" | `demo-install.sh:226`, `demo-install.sh:237`, `demo-install.sh:240`, `demo-install.sh:242`, `demo-install.sh:243`, `demo-install.sh:248`, `demo-install.sh:252`, `demo-install.sh:257`, `demo-install.sh:268`, `demo-install.sh:275` | holds | Store full: status and the `gc` report only (`gc --delete` waits 15 minutes; demo-s7 runs it). Negative leg: the old API token is refused after rotation. |
| A job runs on the installed node, jailed | `demo-install.sh:194`, `demo-install.sh:199` | holds | VMM uid 64000 under the unit's cgroup. |

Slice 9 is not built.
