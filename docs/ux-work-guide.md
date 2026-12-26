# Giving work to Flamethrower

This guide is for the person who has work to run: how you hand a job to Flamethrower, how
you watch it and how you get its results back. It covers the `flame` command line as it is
built today. Running the cluster itself (starting `flamed`, joining nodes) is covered in
[operating-flamethrower.md](knowledge/operating-flamethrower.md).

Every command and every piece of output below was checked against a running cluster: one
`flamed`, one x86_64 node, the `demo:v1` image built by `make images`. Commands are written
as `flame ...`; in a checkout the binary is `bin/flame`.

## 1. The short version

1. You give Flamethrower **a command, an image to run it in, and some input files**.
2. It runs the command once, inside a fresh, throwaway microVM with no network, on any node
   that has room. If the run fails or the node is lost, it runs the command again, up to a
   limit.
3. Your command reads its inputs from `in/` and writes whatever it wants to keep into `out/`.
4. You get back **exactly one result**: succeeded, failed or cancelled, the exit code, and
   (on success) the contents of `out/`, checked against a SHA-256 digest.
5. You also get the console log (everything the command printed), both live while it runs
   and afterwards.

```sh
J=$(flame job submit --image demo:v1 --input data.bin=./data.bin -- sh -c 'sha256sum in/data.bin > out/sum.txt')
flame job wait "$J"
flame job result "$J" --extract ./results
```

## 2. The pieces, in your terms

**Job.** One command to run, plus everything needed to run it: the image, the input files,
environment variables, resource sizes, a time limit and how many attempts to allow. Once
accepted, a job never changes. It is named by a **job ID**: 32 hex characters such as
`01a2a423e1f87d279403cf2948878cf5`. You use this ID in every later command.

**Image.** A named, tagged Linux kernel and root filesystem (`demo:v1`) that your command
runs inside. Someone pushes it once with `flame image push`. When you submit a job, the tag
is resolved to exact digests and pinned, so moving the tag later does not change jobs
already accepted.

**Blobs and the object store.** Input files, images and outputs all live in one object
store (an S3 bucket). Files are stored by their SHA-256 digest, so an input you have
uploaded before is not uploaded again. You never talk to the bucket directly; `flame` gets
short-lived signed URLs from the control plane and does the transfers for you.

**Attempt.** One try at running the job on one node. Most jobs have exactly one. A job gets
another attempt when an attempt fails, times out or is lost with its node. Each attempt has
its own 32-hex ID, its own console log and its own output. Only one attempt's output ever
becomes the job's result.

**Charged attempts.** `--max-attempts` (default 3) limits the attempts that *count against
the job*: those that failed, timed out or were lost. An attempt that a node handed back
because it was being shut down politely is not charged.

**Node.** A machine running `flame-agent` that runs microVMs. You do not pick nodes; the
oldest pending job that fits goes to the first node with room. You can see them with
`flame node ls`.

**At least once, one result.** Your command can run more than once for the same job, for
example when a node vanishes mid-run and another node starts over. Make the command safe to
repeat. However many times it runs, the job ends with exactly one committed result, and
that result never changes afterwards.

## 3. Preparing work

### What your command sees inside the VM

| Path / thing | What it is |
|---|---|
| `/work` | The working directory your command starts in. A RAM-backed filesystem of `--scratch-mib` MiB. |
| `/work/in/<name>` | Each input file, under the name you gave it. |
| `/work/out/` | Everything you leave here, including subdirectories, becomes the job's output. Regular files and directories only: a symlink, device, FIFO or socket anywhere in it fails the attempt as `output_invalid` (the console log names the file). |
| `/work/tmp/` | Scratch space; not kept. |
| stdout and stderr | Both go to the console log. |
| Network | None. The VM has no network device. |
| Environment | What you pass with `--env KEY=VALUE`. |

When your command exits, every other process in the VM is killed, `/work/out` is packed and
checksummed, and the VM powers off. Exit code 0 means success. 127 means the command could
not be started, and 128+N means it was killed by signal N.

The command is run directly, not through a shell. Use `sh -c '...'` when you want
redirection, pipes or variables: `-- sh -c 'echo $GREETING > out/g.txt'`.

### Getting inputs in

There is no separate upload step. Each `--input NAME=PATH` on `flame job submit` makes
`flame`:

1. read the local file and compute its SHA-256;
2. ask the control plane whether that blob is already stored;
3. upload it through a signed URL if not.

The file then appears in the VM as `/work/in/NAME`. If you write `--input PATH` with no
`NAME=`, the name is the file's base name. Names cannot contain `/`, so a directory has to
be packed into one file (a tar, say) first. A job may have up to 256 inputs.

### Making sure the image exists

```sh
$ flame image push demo:v1 images/out/x86_64
demo:v1 sha256:c627490f803861adea0c6e2e7a92cccef4c84047f1976e1e4a9fe77a52832b9e
$ flame image get demo:v1          # prints the manifest as JSON
```

`images/out/x86_64` is what `make images` builds: a pinned kernel and an Alpine root
filesystem with Flamethrower's init. Pushing uploads about 110 MB the first time. Pushing the
same contents to a tag again is harmless. Pointing an existing tag at different contents is
refused (`tag_moved`) unless you pass `--expect <current digest>`.

`flame image ls` lists the tags the cluster has, with each manifest's digest (the one
`flame image get` prints), its architectures and when the tag was last written;
`flame image ls NAME` lists one image's tags. It shows 100 tags at a time (`--limit`, at
most 500) and prints the `--after NAME:TAG` for the next page on stderr.

### Bringing your own tools: building an image

The VM has no network, so everything your command runs must already be in the image.
The default image is a bare Alpine. To run anything else, build an image from a root
filesystem you already have and push it:

```sh
$ docker save python:3.12-alpine -o py.tar     # any linux/amd64 image you pulled
$ flame image build py.tar --push py:3.12
```

`flame image build` reads a directory, a tar of a root filesystem (`docker export`
writes one, from a container you `docker create` and never start), a `docker save`
archive or an OCI layout, and writes an ext4 image with Flamethrower's init added.
`--push NAME:TAG` uploads it; `--out DIR` keeps the image directory instead (it is what
`flame image push` and `flame run-local --image` take), and `--verify` boots it once on
your machine first (needs `/dev/kvm`). It needs no root and runs nothing from the
archive. It refuses an archive that tries to write outside its own tree, links out of
it or holds device nodes (`--drop-special` drops those instead), and tells you which
entry and why. It pulls nothing itself: `docker pull` first. What the image must contain
and what the build checks: [docs/knowledge/guest-contract.md](knowledge/guest-contract.md).
Section 9 ends with a complete example.

### What a job looks like

There is no job file to write. A job is described entirely by the flags of
`flame job submit`, and the control plane turns them into a stored spec. This is a real
submission (with `--json`, which prints the spec back) and the spec it produced:

```sh
$ flame job submit --json --image demo:v1 --env GREETING=hi -- sh -c 'echo $GREETING > out/g.txt'
job_id 01a2a423eafc785ebd5758e413c3ff38
{
  "job_id": "01a2a423eafc785ebd5758e413c3ff38",
  "spec": {
    "version": 1,
    "job_id": "01a2a423eafc785ebd5758e413c3ff38",
    "request_sha256": "6ec66072…",
    "accepted_at": "2026-12-23T18:22:27.074418Z",
    "image": { "name": "demo", "tag": "v1", "init_contract": 1, "archs": { "amd64": { "kernel": "sha256:e20e…", "rootfs": "sha256:2cf0…", "boot_args": "…" } }, "version": 1 },
    "command": ["sh", "-c", "echo $GREETING > out/g.txt"],
    "env": { "GREETING": "hi" },
    "inputs": null,
    "resources": { "vcpus": 1, "mem_mib": 256, "scratch_mib": 128, "output_mib": 64, "log_mib": 16 },
    "timeout_s": 300,
    "max_attempts": 3,
    "arch": "any",
    "archs": ["amd64"],
    "requires": ["firecracker"]
  }
}
```

(Digests are shortened here; `>` is printed as `\u003e` in the real output.)

### Sizing: resources and limits

| Flag | Default | What it means for you |
|---|---|---|
| `--vcpus` | 1 | Virtual CPUs (1–32). |
| `--mem-mib` | 256 | VM memory. Must be at least `--scratch-mib` + 64. Running out of memory crashes the VM: the attempt fails as `guest_crashed`. |
| `--scratch-mib` | 128 | Size of `/work`. It holds your inputs, your working files and your outputs, all in memory. Your inputs plus `--output-mib` must fit in it. |
| `--output-mib` | 64 | The most output you can keep. If `out/` is larger, the attempt fails as `output_too_large`. |
| `--log-mib` | 16 | How much console log is recorded. Past this the command keeps running, but further output is dropped. |
| `--timeout` | 300 | Seconds your command may run once the VM has started. Past it the VM is killed and the attempt is `TIMED_OUT` (`run_timeout`). |
| `--max-attempts` | 3 | Charged attempts allowed (1–100). |
| `--env KEY=VALUE` | none | Environment variables (repeatable, up to 128). |
| `--arch` | `any` | Which node architecture may run the job. Leave it alone on an x86_64 cluster. |

Two more time limits exist that you cannot set. Each node has **2 minutes** to fetch the
image and inputs and prepare the VM (the *stage* budget), and **2 minutes** after the VM
stops to verify and upload the output (the *collect* budget). Running out of either fails
the attempt as `stage_timeout` or `collect_timeout`, which is charged and retried like any
other failure. In practice only very large inputs on a slow link come near them. A stage
or collect step that fails before its budget runs out (the store refuses a download or an
upload, a drive cannot be written) is `stage_failed` or `collect_failed` instead, charged
and retried the same way.

The sizing rules are checked when you submit, and a job that breaks them is refused at
once (see section 4). A job that is valid but larger than every node currently in the
cluster is accepted and waits (section 5).

## 4. Submitting

```sh
$ flame job submit --image demo:v1 --input a=./a.txt -- sh -c 'sha256sum in/a > out/sum.txt'
job_id 01a2a423e1f87d279403cf2948878cf5        ← stderr, printed before anything is sent
01a2a423e1f87d279403cf2948878cf5               ← stdout, once the job is accepted
```

Everything after `--` is the command. Before sending anything, `flame` picks the job ID
and prints it to stderr, so you have it even if the submit is interrupted. Once the job is
accepted, it prints the ID on stdout. `J=$(flame job submit ...)` captures it cleanly.

**What "accepted" means.** When submit returns, the job's spec is in the object store. It
will not be lost, even if the control plane or its database is restarted or rebuilt.

**Options at submit time:**

- `--wait`: stay attached until the job is final, print its result in the same form as
  `flame job wait` (below) and exit with the code of its state (see "Exit codes"). The
  wait has no limit of its own; `--wait-timeout 30m` gives up after 30 minutes with exit
  status 4 and leaves the job running. Uploading inputs and sending the job are bounded
  by 10 minutes, the wait is not.
- `--json`: print `{"job_id", "spec"}` instead of the bare ID.
- `--id JOB_ID`: send a submission again under the ID you were given. Submits are
  idempotent by ID: resending the same request returns the same job, never a second one.

```sh
$ flame job submit --id 01a2a423e1f87d279403cf2948878cf5 --image demo:v1 --input a=./a.txt -- sh -c 'sha256sum in/a > out/sum.txt'
job_id 01a2a423e1f87d279403cf2948878cf5
01a2a423e1f87d279403cf2948878cf5                         ← the same job, not a new one
$ flame job submit --id 01a2a423e1f87d279403cf2948878cf5 --image demo:v1 -- true
flame: job_id_conflict (conflict): job 01a2a423e1f87d279403cf2948878cf5 exists with a different request
```

If the control plane is briefly unavailable or busy (HTTP 429), `flame job submit` resends
by itself for up to about two minutes and says so on stderr (`...; resending`). If it still
fails, resend with `--id` and the ID it printed.

**Refused submissions** exit with status 1 and write nothing: no job exists afterwards.
Real examples:

```text
flame: image_unknown (validation): image nosuch:v1 not found
flame: validation (validation): validation: inputs (73400320 bytes) plus output_mib (64) exceed scratch_mib (128)
flame: validation (validation): validation: scratch_mib + 64 must be ≤ mem_mib
flame: a command is required after --                  (exit status 2: a usage error)
```

**Connecting.** `flame` talks to the URL in `FLAME_URL` (or `--url`), by default
`http://127.0.0.1:7700`, and presents the token in `FLAME_API_TOKEN`. Every command also
takes `--json`.

**Exit codes.** Scripts can branch on them; `flame --help` prints the same table.

| Code | Meaning |
|---|---|
| 0 | success; for `job wait`, `job result` and `job submit --wait`: the job `SUCCEEDED` |
| 1 | an error: a refused request, an unknown job or node, `flamed` or its stores unreachable |
| 2 | usage: a bad flag or argument, or a node name or ID prefix that matches several nodes |
| 3 | the job is `CANCELLED` (`job wait`, `job result`, `job submit --wait`) |
| 4 | the job is not final yet: `--timeout` or `--wait-timeout` ran out, or `job result` or `job logs` asked for a job still running |
| 5 | the job is `FAILED` (`job wait`, `job result`, `job submit --wait`) |

A failed job is 5, not 1, so a script can tell "the job failed" from "the command could
not find out".

## 5. What happens next

```text
PENDING ──a node claims it──▶ RUNNING ──▶ SUCCEEDED | FAILED | CANCELLED
   ▲                             │
   └── attempt failed, timed out or was lost, and attempts remain
```

1. **Pending.** The job waits in a queue, oldest first. There are no priorities.
2. **Claimed.** A node with room takes it. That creates attempt #1, and the job is
   `RUNNING`.
3. **Running.** The node fetches the image and inputs, boots the VM and runs your command.
   The console log is uploaded in pieces every 2 seconds.
4. **Finished.** The node verifies the output, uploads it and reports. If the command
   exited 0, the job is `SUCCEEDED` and that attempt's output is its result.

**Retries are automatic, and they include your own failures.** A command that exits
non-zero is a failed attempt, and the job goes back to `PENDING` for another try until
`--max-attempts` is used up. A command that always fails therefore runs `--max-attempts`
times. Pass `--max-attempts 1` for work that should not be retried. A real failing job with
`--max-attempts 2` (its command is `sh -c 'echo failing on purpose; echo half >
out/partial.txt; exit 7'`; sections 6 and 7 use it too):

```text
$ flame job get 01a2aeddb1667733978836a9f275e487
job 01a2aeddb1667733978836a9f275e487  FAILED
charged 2/2  dispatched 2  executions 2
result: attempts_exhausted final_attempt=01a2aeddb81b7b78a059e6d4668fb225 attempt_reason=exit_nonzero attempt_exit_code=7
#  ATTEMPT                           NODE      STATE   REASON        EXIT
1  01a2aeddb21c7cf2adf6d4ff55eb7348  7ffc066a  FAILED  exit_nonzero  7
2  01a2aeddb81b7b78a059e6d4668fb225  7ffc066a  FAILED  exit_nonzero  7
```

**How each kind of attempt ending counts:**

| Attempt ends as | Why | Charged? | What you see |
|---|---|---|---|
| `SUCCEEDED` (`ok`) | exit 0, output verified | n/a | the job succeeds |
| `FAILED` | `exit_nonzero`, `guest_crashed` (VM died, often out of memory), `output_too_large`, `output_invalid` (`out/` held a link or special file, or a bad record), `stage_timeout` / `collect_timeout` (a budget ran out), `stage_failed` / `collect_failed` (a step failed before its budget did), `blob_corrupt`, `artifact_conflict` (the attempt's own key in the store held a different object) | yes | retried while attempts remain |
| `TIMED_OUT` (`run_timeout`) | ran past `--timeout` | yes | retried while attempts remain |
| `LOST` | the node stopped answering (crashed, lost power, cut off) or stopped the VM itself | yes, even if your command never started | retried on another node |
| `ABANDONED` | the node was drained and handed the job back | no | retried, not counted |
| `CANCELLED` | the job was decided while this attempt ran (cancelled, or another attempt won) | no | the VM is stopped |

`charged` is what counts against `--max-attempts`. `dispatched` is every attempt created.
`executions` is how many attempts actually started your command. A node that dies while
still downloading inputs costs you a charged attempt with no execution. Handed-back
attempts are not charged, but a job may be dispatched at most 4 × `--max-attempts` times
in total, so endless drains cannot loop it forever.

**When the job gives up**, its result reason says how:

- `attempts_exhausted`: the charged attempts ran out.
- `dispatch_limit`: the 4 × limit was reached without running out of charged attempts.

Next to that, the result names the job's **final attempt** (the charged attempt that used
up the budget) with that attempt's own reason and its command's exit code:
`final_attempt=… attempt_reason=run_timeout attempt_exit_code=-`. A failed job never
prints `exit=`: a command can exit 0 and its attempt still fail (`output_too_large`, for
example), and the job has no exit status of its own. Every attempt's reason and exit code
are on the attempt rows in `flame job get`. Results written before this field existed
show `final_attempt=-`.

**A late finisher can still win.** If a node was declared lost but had actually finished
your command, its success is accepted as long as the job is still undecided, and the
replacement attempt is stopped. Either way there is one result.

**A job no node can run waits.** If no node in the cluster has enough CPU, memory or disk
for the job, it stays `PENDING` and says why, because a bigger node may join:

```text
$ flame job get 01a2a4240943741ab8868338ffa96ea7
job 01a2a4240943741ab8868338ffa96ea7  PENDING (no_eligible_node)
charged 0/3  dispatched 0  executions 0
```

It waits until such a node joins or you cancel it.

## 6. Watching

| You want to know | Use |
|---|---|
| Is it finished, and how did it end? Block until it is. | `flame job wait JOB_ID` |
| Where is my job, how many attempts, why is it waiting? | `flame job get JOB_ID` |
| Everything that happened to it, with times | `flame job history JOB_ID` |
| What is it printing right now? | `flame job logs -f JOB_ID` |
| What is the whole cluster doing? | `flame top` |
| What jobs exist? | `flame job ls` |

**`flame job get`** shows the state, a wait reason if it is waiting, the attempt counters
and one row per attempt:

```text
$ flame job get 01a2a42419637c64b850d55ec69ba626
job 01a2a42419637c64b850d55ec69ba626  RUNNING
charged 0/3  dispatched 1  executions 1
#  ATTEMPT                           NODE      STATE    REASON
1  01a2a42419a77232a3aaaeaf966824ce  010f686f  RUNNING
```

**`flame job wait`** polls every half second and prints one line when the job is final.
`attempts=` there is the number dispatched:

```text
$ flame job wait 01a2a423e1f87d279403cf2948878cf5
01a2a423e1f87d279403cf2948878cf5 SUCCEEDED reason=succeeded exit=0 attempts=1
```

It exits 0 only for `SUCCEEDED`: 5 for `FAILED`, 3 for `CANCELLED` (the "Exit codes"
table in section 4). It waits as long as the job takes; `--timeout 10m` gives up after
ten minutes with exit status 4. If `flamed` restarts meanwhile, the wait carries on.

**`flame job history`** lists every transition of the job and its attempts, with the actor
(`flamed` or the node's `agent`). It is the place to look when a job took longer than
expected:

```text
$ flame job history 01a2aeddb1667733978836a9f275e487
AT            ACTOR   FROM        TO          REASON                ATTEMPT
20:21:34.187  flamed              ADMITTING   submit
20:21:34.195  flamed  ADMITTING   PENDING     spec_written
20:21:34.357  flamed  PENDING     RUNNING     granted               01a2aeddb21c7cf2adf6d4ff55eb7348
20:21:34.502  agent   LEASED      RUNNING     vm_started            01a2aeddb21c7cf2adf6d4ff55eb7348
20:21:35.599  agent   RUNNING     FAILED      exit_nonzero          01a2aeddb21c7cf2adf6d4ff55eb7348
20:21:35.599  flamed  RUNNING     PENDING     attempt_exit_nonzero
20:21:35.896  flamed  PENDING     RUNNING     granted               01a2aeddb81b7b78a059e6d4668fb225
20:21:36.546  agent   LEASED      RUNNING     vm_started            01a2aeddb81b7b78a059e6d4668fb225
20:21:37.044  agent   RUNNING     FAILED      exit_nonzero          01a2aeddb81b7b78a059e6d4668fb225
20:21:37.059  flamed  RUNNING     FINALIZING  decide_failure
20:21:37.081  flamed  FINALIZING  FAILED      attempts_exhausted
```

History is kept for 7 days after a job ends. The ATTEMPT column is the attempt's full ID,
which `job logs --attempt` and `job result --attempt` take (section 7).

**`flame job logs -f`** follows the console of the job's current attempt as it runs, about
2 seconds behind the guest. It exits by itself once the job is final and everything has
been printed. If the job moves to a new attempt, it prints
`--- now following attempt <id>` on stderr and starts that attempt's log from the
beginning, so after a retry you may see the same lines twice. It works on a job that is
still pending; it waits for the first attempt.

```text
$ flame job logs -f 01a2a42419637c64b850d55ec69ba626
tick 0
tick 1
tick 2
...
```

The console is a slow serial line, about 20 KB/s. A command that prints a lot is slowed
down by its own output.

**`flame top`** is a full-screen view, refreshed every 2 s (`--interval`). It shows job
counts, queue depth and the age of the oldest waiting job, every node with its capacity and
what is in use, and every running attempt. `--once` prints one frame and exits, and
`--json` prints the same data once. Job IDs are printed in full so you can paste them into
`flame job ...`.

```text
$ flame top --once
flame top  2026-12-23T18:22:46Z   queue depth 0   queue age 0s   running 1
jobs: 0 pending, 1 running, 2 succeeded, 2 failed, 1 cancelled   reaper: 26 ticks, 0 errors

NAME                     ARCH   STATE   SESSION   CAPACITY        USED          LAST BEAT
uxdoc_182220_2160580-a1  amd64  ACTIVE  98d79277  2c/1024M/8192M  1c/256M/208M  0s ago

JOB                               ATTEMPT      NODE                     STATE    AGE
01a2a42419637c64b850d55ec69ba626  01a2a424 #1  uxdoc_182220_2160580-a1  RUNNING  8s
```

Capacity and use are `vCPUs / memory MiB / disk MiB`. A job reserves disk equal to its
`--output-mib` + `--log-mib` + `--scratch-mib`.

**`flame job ls`** lists jobs in ID order (oldest first), 100 at a time. `--after JOB_ID`
pages (the next page's `--after` is printed on stderr, and as `next` with `--json`), and
`--limit N` changes the page size. `--state FAILED` (or any job state) lists only the jobs
in that state.

## 7. Getting results

A job's result exists once it is `SUCCEEDED`, `FAILED` or `CANCELLED`, and never changes
after that.

```text
$ flame job result 01a2a423e1f87d279403cf2948878cf5
01a2a423e1f87d279403cf2948878cf5 SUCCEEDED reason=succeeded exit=0 charged=0 executions=1

$ flame job result 01a2a423e1f87d279403cf2948878cf5 --extract ./out1
01a2a423e1f87d279403cf2948878cf5 SUCCEEDED reason=succeeded exit=0 charged=0 executions=1
extracted 1 entries to ./out1 (sha256 verified)

$ cat out1/sum.txt
fc9c9df815f252ebb178356495ea239047c8ce852f65e1b5458505e29804b0f7  in/a
```

`--extract DIR` downloads the winning attempt's output, checks it against the digest in the
result and unpacks it into `DIR`, which is created if needed. The files are exactly what
your command left in `/work/out`. Ownership and timestamps are not kept.

`--json` prints the full result record:

```json
{
  "version": 1,
  "job_id": "01a2a423e1f87d279403cf2948878cf5",
  "state": "SUCCEEDED",
  "reason": "succeeded",
  "winning_attempt": "01a2a423e29d7481af51744fcb38c270",
  "exit_code": 0,
  "output_digest": "sha256:f6fda128eafed898e3f476ff39da1973a3e87ba4b2514f5585587055e9c74743",
  "charged_attempts": 0,
  "executions": 1,
  "dispatches": 1,
  "decided_at": "2026-12-23T18:22:26.749412Z",
  "epoch": "01a2a423d0d47169b419da44d89fcf19"
}
```

**The finished log.** `flame job logs JOB_ID` (without `-f`) prints the console log of the
winning attempt, or of a failed job's final attempt. Lines from the guest
kernel (`[    0.783678] reboot: Restarting system` after your command exits, and now and
then a few boot messages at the start) appear around your own output; filter them with
`grep -v '^\['` if they are in the way.

**How failure is reported.** A failed job has a result too, with `state` `FAILED`, a reason
(`attempts_exhausted` or `dispatch_limit`), and its final attempt with that attempt's
reason and exit code (`final_attempt_id`, `final_attempt_reason`,
`final_attempt_exit_code` in `--json`). `flame job result` exits 5. The job has no
committed output; `--extract` says so and names the attempt whose output you can read:

```text
$ flame job result 01a2aeddb1667733978836a9f275e487 --extract ./out2
01a2aeddb1667733978836a9f275e487 FAILED reason=attempts_exhausted charged=2 executions=2 final_attempt=01a2aeddb81b7b78a059e6d4668fb225 attempt_reason=exit_nonzero attempt_exit_code=7
flame: job 01a2aeddb1667733978836a9f275e487 FAILED with no committed output; its final attempt's output: flame job result 01a2aeddb1667733978836a9f275e487 --attempt 01a2aeddb81b7b78a059e6d4668fb225 --extract ./out2
```

The final attempt's files are kept for as long as the result, like a winner's: garbage
collection does not delete them.

**Any attempt's log, outcome and output.** `--attempt` picks one attempt of the job: its
ordinal (`2` or `#2`), its full ID (as `flame job get` and `flame job history` print it) or
a unique prefix of the ID. It reaches every attempt whose files are still stored, whether
it won, failed, was lost or is still running.

```text
$ flame job logs 01a2aeddb1667733978836a9f275e487 --attempt 1
[    0.077959] SELinux: CONFIG_SECURITY_SELINUX_CHECKREQPROT_VALUE is non-zero.  This is deprecated and will be rejected in a future kernel release.
[    0.077959] SELinux: https://github.com/SELinuxProject/selinux-kernel/wiki/DEPRECATE-checkreqprot
[    0.081656] PCI: Fatal: No config space access function found
failing on purpose
[    0.891816] reboot: Restarting system
$ flame job result 01a2aeddb1667733978836a9f275e487 --attempt 1
01a2aeddb1667733978836a9f275e487 attempt 01a2aeddb21c7cf2adf6d4ff55eb7348 FAILED reason=exit_nonzero exit_code=7 output=2048 bytes log_segments=1
$ flame job result 01a2aeddb1667733978836a9f275e487 --attempt '#2' --extract ./partial
01a2aeddb1667733978836a9f275e487 attempt 01a2aeddb81b7b78a059e6d4668fb225 FAILED reason=exit_nonzero exit_code=7 output=2048 bytes log_segments=1
extracted 1 entries to ./partial (sha256 verified)
$ cat partial/partial.txt
half
```

`job result --attempt` prints the attempt's own outcome (`--json`: its `outcome.json`)
and exits 0 when it could read it. With `--extract` it unpacks that attempt's `out/`, after
checking it against the digest in that attempt's outcome: this is how to get partial
output from a failed attempt. An attempt with no outcome (still running, or lost before it
reported) has a log but nothing to extract.

**Before the job is final**, `result` and `logs` (without `-f` or `--attempt`) say the job
is still running and exit 4:

```text
$ flame job result 01a2aeddd7927199a733fea16541c702
flame: job 01a2aeddd7927199a733fea16541c702 is still PENDING and has no result yet; flame job wait 01a2aeddd7927199a733fea16541c702 waits for it
```

Use `flame job wait` first, `logs -f`, or `--attempt`.

## 8. Cancelling and draining

**Cancelling.**

```text
$ flame job cancel 01a2a42419637c64b850d55ec69ba626
01a2a42419637c64b850d55ec69ba626 CANCELLED (cancelled)
```

A cancel takes effect as soon as it is recorded: the job is `CANCELLED` and nothing can
change that. The running VM is stopped afterwards, at the node's next heartbeat (within a
few seconds). Until the node confirms, `flame job get` and `flame top` can still show the
attempt as `RUNNING` and its resources in use. A pending job is cancelled before it ever
runs.

`cancel` always answers with the job's actual result. If the job had already finished, or
a success got there first, you get that result instead, and the job is not cancelled:

```text
$ flame job cancel 01a2a423e1f87d279403cf2948878cf5
01a2a423e1f87d279403cf2948878cf5 SUCCEEDED (succeeded)
```

A cancelled job has no output. Like submit, `cancel` resends by itself for up to about two
minutes when the control plane is unavailable or a reply is lost (`...; resending` on
stderr): a cancel is answered with the published result however often it is sent.

**Draining** is an operator action, but you will see its effects. `flame node drain NODE`
tells a node to take no new work. Its running attempts get 60 seconds to finish. Whatever is
still running then is handed back (`ABANDONED`, not charged) and runs again elsewhere from
the start, and the node leaves (`LEFT` in `flame node ls`). Stopping an agent with SIGTERM
does the same. For you, a drain is at worst a restart of your job that does not use up its
attempts. `NODE` is the node's name, its full ID, or a unique prefix of the ID (the 8
characters `flame node ls` shows are enough); a name or prefix that matches several nodes
is refused with exit status 2 and the candidates listed. `drain` returns once the drain
has started (`... drain started`); `drain --wait` returns when the node has left
(`... drained: LEFT`), and `--timeout` bounds that wait (exit status 4).

## 9. A complete worked example

This is the first job of the cluster demo (`scripts/demo-s2.sh`, job `sum-a`): hash an
input file inside a VM and bring the hash back. The setup assumes a cluster is up (see
[the README](../README.md)). Set `FLAME_URL` and `FLAME_API_TOKEN` if your cluster is not on
the default address or requires a token; the README's local cluster needs neither.

**Prepare.** Check there is a node, push the image (once per cluster) and make an input.

```text
$ flame node ls
NAME                     NODE      ARCH   STATE   SESSION   CAPACITY        CAPS           LAST BEAT
uxdoc_182220_2160580-a1  010f686f  amd64  ACTIVE  98d79277  2c/1024M/8192M  [firecracker]  1s ago

$ flame image push demo:v1 images/out/x86_64
demo:v1 sha256:c627490f803861adea0c6e2e7a92cccef4c84047f1976e1e4a9fe77a52832b9e

$ printf 'hello flamethrower\n' > a.txt
```

**Submit.** The input is hashed and uploaded as part of the submit.

```text
$ J=$(flame job submit --image demo:v1 --input a=a.txt -- sh -c 'sha256sum in/a > out/sum.txt')
job_id 01a2a423e1f87d279403cf2948878cf5
```

**Watch.**

```text
$ flame job get $J
job 01a2a423e1f87d279403cf2948878cf5  PENDING
charged 0/3  dispatched 0  executions 0
#  ATTEMPT  NODE  STATE  REASON

$ flame job wait $J
01a2a423e1f87d279403cf2948878cf5 SUCCEEDED reason=succeeded exit=0 attempts=1

$ flame job history $J
AT            ACTOR   FROM        TO          REASON          ATTEMPT
18:22:24.780  flamed              ADMITTING   submit
18:22:24.790  flamed  ADMITTING   PENDING     spec_written
18:22:24.921  flamed  PENDING     RUNNING     granted         01a2a423
18:22:26.542  agent   LEASED      RUNNING     vm_started      01a2a423
18:22:26.749  flamed  RUNNING     FINALIZING  decide_success  01a2a423
18:22:26.763  flamed  FINALIZING  SUCCEEDED   succeeded       01a2a423
```

From submit to result took about two seconds, most of it booting the VM. On a job this
short the `vm_started` row is sometimes absent from the history.

**Collect.**

```text
$ flame job result $J --extract ./out1
01a2a423e1f87d279403cf2948878cf5 SUCCEEDED reason=succeeded exit=0 charged=0 executions=1
extracted 1 entries to ./out1 (sha256 verified)

$ cat out1/sum.txt
fc9c9df815f252ebb178356495ea239047c8ce852f65e1b5458505e29804b0f7  in/a

$ sha256sum a.txt
fc9c9df815f252ebb178356495ea239047c8ce852f65e1b5458505e29804b0f7  a.txt
```

For a long-running job, add `flame job logs -f $J` in another terminal, as
`scripts/demo-s6.sh` does with a job that prints one line a second for a minute.

### With your own image: curl, from a Docker image

The same cluster, with a tool the default image does not have. `curlimages/curl` was
already on the machine (`docker pull curlimages/curl` otherwise). The job prints curl's
version and copies the input through a `file://` URL, so both output files exist only if
curl ran inside the VM (run on vm-1 on 2026-12-25; IDs and digests will differ).

```text
$ docker save curlimages/curl:latest -o curl.tar

$ flame image build curl.tar --push tools:curl
image build: docker-save input, 627 entries, 24235293 bytes of files; image 39 MiB, 662 inodes
image build: guest contract checked without booting: /sbin/flame-init static x86_64, identical to --init; /proc, /sys, /dev, /work are directories
flame: built image (rootfs sha256:d6dcccb2a48f6ab2f3631067267bb6895f78d29d8e88b46fd02563456e95f664, 39 MiB)
tools:curl sha256:b3e98c8fa7769ab848dbe997dfbc81e21376d105205ed5f82fe129ed9e8b4971

$ flame image ls
NAME   TAG   DIGEST                                                                   ARCHS  WRITTEN
tools  curl  sha256:b3e98c8fa7769ab848dbe997dfbc81e21376d105205ed5f82fe129ed9e8b4971  amd64  0s ago

$ printf 'hello from the host\n' > note.txt
$ J=$(flame job submit --image tools:curl --input note.txt=note.txt -- \
      sh -c 'curl --version | head -1 > out/version.txt; curl -sS file:///work/in/note.txt -o out/copy.txt')
$ flame job wait $J
01a2ae778598728d8f25be7a137e4d94 SUCCEEDED reason=succeeded exit=0 attempts=1

$ flame job result $J --extract ./out
01a2ae778598728d8f25be7a137e4d94 SUCCEEDED reason=succeeded exit=0 charged=0 executions=1
extracted 2 entries to ./out (sha256 verified)

$ cat out/version.txt out/copy.txt
curl 8.23.0 (x86_64-pc-linux-musl) libcurl/8.23.0 OpenSSL/3.5.9 zlib/1.3.2 brotli/1.2.1 zstd/1.5.7 libidn2/2.3.8 libpsl/0.21.5 libssh2/1.11.1 nghttp2/1.70.0 mit-krb5/1.22.2
hello from the host
```

The image keeps the archive's owners (curl's `curl_user` and its home directory are
there), but the command runs as root. `make demo-image` repeats this with three inputs
(a directory, `docker export`, `docker save`) and checks every output digest.

## 10. Rough edges

Friction found while checking this guide against the built CLI. Each open item is how the
system behaves today, not a recommendation. The numbering is stable: an item closed since
is marked **Closed** with what changed and where, and keeps its number.

1. There is no job file: a job exists only as `flame job submit` flags, so saving,
   reviewing or resubmitting a job definition means keeping the shell command.
2. Inputs are uploaded before the job is validated. A submit refused for size has already
   uploaded the file, and that blob stays in the bucket until an operator runs GC.
3. Inputs must be single files with flat names; directories have to be packed first.
4. The default `--max-attempts 3` retries ordinary non-zero exits, so a broken command runs
   three times before the job fails.
5. **Closed (N6, D41).** A failed job's result now names its final attempt with that
   attempt's reason and exit code next to `attempts_exhausted` (section 5). Was: the cause
   was only on the attempt rows.
6. **Closed (N6).** `flame job result --attempt N --extract DIR` unpacks any attempt's
   stored `out/`, checked against that attempt's outcome (section 7). Was: no CLI way to
   get partial output from a failure.
7. **Closed (N6, D41).** GC keeps a failed job's final attempt like a winner, so
   `flame job logs` of a failed job still prints it after `flamed gc --delete`. Earlier
   attempts that did not win are still collected. Was: GC deleted the last attempt of a
   failed job too.
8. **Closed (N6).** A job that exists and is not final is answered `409 not_terminal`
   (kind `conflict`); the CLI says the job is still running and exits 4. Was:
   `not_terminal (not_found)`, which read as if the job did not exist.
9. **Closed (N6).** `job wait`, `job result` and `submit --wait` exit 0 only for
   `SUCCEEDED`, 5 for `FAILED`, 3 for `CANCELLED`, 4 when not final (section 4, "Exit
   codes"). Was: 0 for every final state.
10. **Closed (N6).** `submit --wait` waits until the job is final unless `--wait-timeout`
    is given, and `job wait` has `--timeout`; both exit 4 when it runs out. Was: submit
    gave up after 10 minutes in total; wait had no bound.
11. The counters are named differently in each view: `attempts=` in `wait` is
    *dispatched*, `charged` is 0 on a success, and `executions` is attempts that started
    the command.
12. The console log mixes guest kernel messages with the job's own output:
    `reboot: Restarting system` follows the output of every command that exits, and some
    runs also start with an SELinux deprecation notice and
    `PCI: Fatal: No config space access function found`.
13. After a cancel, the attempt still shows `RUNNING` in `flame job get` and in
    `flame top`'s running list until the node confirms the stop.
14. `flame job logs -f` replays from the start of each new attempt, so a retried job's
    followed output repeats lines.
15. Error messages repeat themselves: `validation (validation): validation: ...`.
16. **Closed (N6).** `node drain` and `evict` take a node name or a unique ID prefix; an
    ambiguous one is refused with the candidates (section 8). Was: the full ID only.
17. **Closed (N6).** `flame job ls --state STATE`, filtered by `flamed` and paged
    (section 6). It still lists by ID only.
18. The stage and collect budgets (2 minutes each) cannot be set per job. A very large
    input on a slow link fails `stage_timeout` and is retried with the same budget.
19. `flame job result --extract` holds the whole output in memory before unpacking it (up
    to 4 GiB).
20. `flame image get` prints only JSON, with or without `--json`.
21. `flame job history` mixes job transitions (`PENDING → RUNNING`) and attempt
    transitions (`LEASED → RUNNING`) in the same FROM/TO columns.
22. **Closed (N6).** `node drain` says `drain started`; `drain --wait` returns when the
    node has left (section 8). Was: `... drained` as soon as the drain started.
23. Looking up something that does not exist is answered with internals: `flame job get`
    on an unknown job ID prints `not_found (not_found): not found: no rows in result set`,
    and `flame image get` on an unknown tag prints an object-store key with `HTTP 404
    NoSuchKey`.
24. **Closed (N6, D41).** A failed job never prints `exit=`; it prints its final
    attempt's reason and exit code (`attempt_reason=output_too_large
    attempt_exit_code=0`). Was: `FAILED reason=attempts_exhausted exit=0`.
25. **Closed (N6).** `flame job logs --attempt N` prints any attempt's log whose files are
    stored (section 7). Was: one attempt only.
