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
| D35 "a node bootstrap script installs the pinned Firecracker and jailer release and the guest kernel under `/opt/flamethrower`, each checked against `images/pins.env`" | `demo-install.sh` step 4 | holds | Into a scratch prefix, not `/opt/flamethrower` (absent on vm-1, checked unchanged at step 10). The download leg runs on a cold cache; later runs read the same pinned files from the cache, each checked again. |
| "refuses on mismatch ... before installing anything" | `demo-install.sh` step 8 | holds | Negative leg twice: the tarball pin and the kernel pin edited in a copy of the release; neither prefix, `/etc` dir nor unit exists afterwards. |
| "runs `flame preflight` (and `--remote`) and refuses to enable the unit unless the verdict is `PASS`" | `demo-install.sh` step 4, step 9 | holds | Negative leg: a control URL nothing answers fails `remote: flamed reachable`; the unit is installed, disabled and inactive. |
| "`pins.env` ... shipped with the release artifacts so `preflight` needs no checkout" | `demo-install.sh` step 4 | holds | The `layout` INFO row must say "installed release". |
| "idempotent on rerun; `--uninstall` removes what it installed and nothing else" | `demo-install.sh` step 6d, step 7, step 10 | holds | Rerun twice (rotation, upgrade). Negative leg: a planted file in the uninstalled prefix is found. `/opt/lab-firecracker`, `/usr/local/bin/firecracker` (step 10), `/etc/systemd/system` (step 10) unchanged. |
| D39 "`flamed` runs under a systemd unit that restarts it ... and migrates before serving: ... a user unit" | `demo-install.sh` step 3 (`control_install`), step 6 | holds | Restart forced by terminating the lock's Postgres session: one more `NRestarts`, a new PID, the log line, healthz answering. The system unit is shipped and rendered by the same script but not started by the harness (question filed). |
| "credentials from an environment file, explicit bind addresses and persistent volumes" | `demo-install.sh` step 3 (`control_install`), step 3 | holds | Persistence across restarts: the job survives the lock-loss restart (step 6) and the upgrade (step 7). |
| Brief: "needs no root at any step" (user mode) | `demo-install.sh` step 2 | holds | The installer also refuses `--user` as root. Creating the user, linger and the docker group are root's, and stand for what nickstradlab already has (D40). |
| Brief: "never recreate or stop the development services" | `demo-install.sh` step 3, step 10 | holds | Container IDs and start times compared. |
| D39 "the runbook holds the procedures: install, upgrade, database lost, store full, lock lost" | `demo-install.sh` step 6b, step 6c, step 6d, step 7 | holds | Store full: status and the `gc` report only (`gc --delete` waits 15 minutes; demo-s7 runs it). Negative leg: the old API token is refused after rotation. |
| A job runs on the installed node, jailed | `demo-install.sh` step 5 | holds | VMM uid 64000 under the unit's cgroup. |

Checks are cited by the script's step number (the `step "N. ..."` headings of
`scripts/demo-install.sh`, printed as `-- N. ...` in its output), not by line. The
control-plane steps both `demo-install` and `demo-cluster` run (the copy of the release,
`install-control.sh --user` and what it must leave, the leftover check on the control host)
are functions in `scripts/lib-install-demo.sh` since chunk n1 (`ctl_put_release`,
`control_install`, `ctl_left`); a row whose check is inside one names it.

## Cluster (D40; chunk n1, not a slice)

`make demo-cluster` (`scripts/demo-cluster.sh`) holds PLAN.md section 8's cluster leg and
section 4.2 on two hosts: the control plane on nickstradlab, agents on vm-1. It is new, so
there is no `before`. **It is not in the gate or CI**: it needs the second host. Checks are
cited by the script's step number. The judgments that can be wrong without a second host
(the teardown and its failure paths, the recovery command, the lock rule, the re-register,
cache and inspection judgments, the CLI wrapper) are functions in `scripts/lib-cluster.sh`,
held to failing cases by `agent_work/scripts/demo-cluster-selftest.sh` on vm-1 alone.

| PLAN.md | Check | now | Note |
|---|---|---|---|
| D40 "control plane on nickstradlab and agents on vm-1 ... everything crosses the tailnet" | steps 2, 3, 4 | holds | The control-plane steps run over ssh as a uid that is not 0, with no passwordless sudo; the nodes are installed as root on vm-1 into the real prefixes. |
| 4.2 item 1 "it binds the interface named, not every interface" | step 3 | holds | Listeners read on the control host: `flamed` and S3 on the tailnet address only, Postgres and the metrics on `127.0.0.1` only. |
| 4.2 item 2 "`flame preflight --remote` ... checks both addresses, DNS and a signed round trip before an agent is started there" | step 4 | holds | Run from the release on vm-1 with zero nodes registered, then again by `install-node.sh` before it enables each unit. |
| 4.2 item 2 "a Compose service name or a loopback address is not an advertised endpoint" | steps 0, 4, 12 | holds | Three ways: the text of every signed URL from the routes the CLI uses (blob PUT, blob GET, two results' output, outcome and log segments); the addresses dialed from the agents' slice and from the CLI's cgroup, recorded by an nftables table added on vm-1 in step 0, before anything can dial; a host-wide counter of TCP dials to either port number on any other address. **What is observed:** both agent units run in one slice of the run's (`flamecluster<pid>.slice`, a runtime drop-in written before each install; step 4 fails if a unit is found elsewhere), and the rule names that slice, so it holds from before an agent's first process and through every restart; every CLI and `curl` call of the harness goes through a wrapper that joins the CLI's cgroup and does not run the command when it cannot (step 12 fails if that ever happened). **Not observed by cgroup:** `install-node.sh`'s own preflight and downloads, and the harness's ssh. Negative leg: a dial to `127.0.0.1` planted in the CLI's cgroup fails the checks. |
| 4.2 item 3 "only `flamed` reaches Postgres" | steps 3, 12 | holds | Postgres' port refuses a connection from vm-1 while `flamed`'s accepts one (the positive control); the harness's one refused probe is the only SYN vm-1 sent to that port. |
| 4.2 item 4 "nodes accept no inbound connections" | steps 4 to 12 | holds, as sampled | No process in either agent's cgroup holds a listening TCP or bound UDP socket at any of the instants sampled (after each install and each leg, and at the oracle: at least six; negative leg: a planted listener is seen). No new IPv4 flow from the control host's address reached vm-1 while the table was up: no TCP connection, and a counter for other protocols is zero (negative leg: a connection opened from there on purpose is counted). IPv6 and other source addresses are not watched; a socket opened and closed between two samples would not be seen. |
| Cluster leg: "the control host's own `flame debug audit --blobs` ... passes with the expected state and output digest of every job, and there is one `result.json` per job" | step 12 | holds | Run on the control host with `control.env`, so it reads that host's Postgres and bucket directly. Digests are computed on vm-1 (`flame debug pack-sha`). Negative leg: one digest changed fails the audit. |
| "the job running when an agent was killed ... ran again" | step 9 | holds | SIGKILL by the unit's recorded main PID after checking its exe; systemd restarts it; the job has a `LOST` attempt and one `SUCCEEDED`. |
| "the one running when `flamed` was killed finished on its first attempt" | step 10 | holds | SIGKILL through the user unit; one more `NRestarts`, a new PID; neither agent registered again nor fenced itself. The outage is printed. |
| "during the cut `flamed` shows both nodes `LOST` and the agent kills its VM by itself" | step 11 | holds | The cut is an nftables drop rule on vm-1 for the two ports (the control host's network is not touched; ssh stays up to read the other side). The VMM's PID is found before the cut and must be gone while the link is still cut; the `self-fencing: no heartbeat accepted` line is read from the agent's journal since the moment the cut began, not from the whole run. Both agents are on vm-1, so both are cut. |
| "the one running when the link was cut ... ran again and [has] one result" | steps 11, 12 | holds | Both agents are the processes they were before the cut: main PID, that process's start time and `NRestarts` are read before the cut and after the link returns and must be equal (`unit_ident`, `cut_judge` in `scripts/lib-cluster.sh`); both waits for `ACTIVE` must succeed; each node has a session ID before and a different one after. Negative leg: the same judgment given one more restart fails. The job has a `LOST` attempt and one `SUCCEEDED`; the result extracts. |
| "no VMM, attempt directory or cgroup is left on vm-1" | steps 12, 13 | holds | Checked with both agents still running: attempt cgroups are looked for where the agent makes them, `<unit cgroup>/agent-<node name>/attempt-*` (`attempt_cgroups`; negative leg: an empty attempt cgroup planted there is found, which no process scan would see), state directories, a host scan under `/var/lib/flamethrower` (negative leg: a planted `firecracker` process is found); and again after the uninstall. |
| "after the uninstall nothing of the run is left on either host and the control host's other services are as they were" | step 13 | holds, with two things kept on purpose | One teardown, `cluster_teardown` in `scripts/lib-cluster.sh`, also run by `scripts/demo-cluster-recover.sh`: each uninstaller's exit status is checked and each host inspected before anything a retry needs is deleted. It works from the run's state file, `/var/lib/flamethrower-demo/cluster/<run>/state`: every component of that path must be root's, not a link and not writable by group or others (the root and its parent mode 0700), and the file is parsed as `KEY=VALUE` lines against a fixed list of keys, never sourced; a path or file that fails is refused and left as it is, by the demo, by the listing and by the recovery alike. The nftables table counts as gone only when `nft list tables` ran and does not show it (an nft that fails keeps the state and fails the teardown). vm-1: prefixes, `/etc` directories, state, units, enable links, cgroups, the slice and its drop-ins, the CLI's cgroup, the nftables table, and the two agents' cgroup-root lock files (removed by an exact rule, `lock_sweep`: the file named for this run's cgroup root, holding that path, the cgroup gone, the lock free). Control host: the install directory (removed only when it carries this run's marker; a directory without it is never removed, empty or not, and the run gives up its claim on the path only when the control host answers that nothing was made there), `control.env`, both user units and their enable links, the Compose project's containers, volumes and network, by an inspection that must run to its end (a failed ssh or Docker is not "clean"). A snapshot of the control host taken before the run (listening sockets, containers, volumes, networks, running user services with PIDs and restart counts, the k3s unit, running pods when the user can list them) must be identical afterwards. **Kept:** the download cache on vm-1 (`/var/tmp/flamethrower-install-cache`, shared between runs) and the two pulled images on the control host, both printed. The leftover check's negative leg plants its file in a throwaway prefix under the run's scratch directory, before the teardown, never in a real prefix. Failure paths (an uninstall that fails, an unreachable control host, a shell killed during the cut, an nft that fails, a lost ssh reply, foreign state files) are held by `agent_work/scripts/demo-cluster-selftest.sh` with stand-ins, never against the control host. |
| Cluster leg: a cold cache, then a warm one | step 5 | holds | Not read from the jobs succeeding. Before the first job the image's two files are absent from the first agent's cache directory; after it both are there, each matching its digest, and at least the image's size arrived from the store's port (a byte counter in the nftables table). After the second job they are the same files (inode, time, size) and under 1 MiB arrived: the image did not cross the link again (`cache_judge`; negative leg: the judgment fails given an image's worth of bytes). The `MEASURE` line for a signed GET is the harness's own `curl` from vm-1, one stream, and is labelled as not the agent's fetch. |
| Brief: drain a node and see it leave | step 8 | holds | The node running a job is drained: the job finishes there on its one attempt, a job submitted after the drain runs on the other node, the node is `LEFT`, its unit exited 0 and was not restarted; started again it is `ACTIVE` under the same node ID. |
| Staged: "an agent on nickstradlab is a staged leg, named in the harness as `PENDING`" | `make demo-cluster-lab-agent` | pending | Its own target and verdict. A read-only probe and nothing else: it reads who the login user is, `/dev/kvm` and whether a node installed by root is present, changes and grants nothing, prints no privilege command, and always ends `VERDICT: PENDING (agent on the control host: ...)`. It has no "prerequisites met" half: the leg that would run a job on that node is not written. The node install is the owner's: as root, from a release directory root owns, or another bounded method the owner approves. |

Measurements the harness prints (`MEASURE` lines) are recorded in
`agent_work/kb/cluster-leg.md`.

Slice 9 is not built.
