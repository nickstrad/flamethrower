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

- `--wait`: stay attached and print the outcome when the job finishes, in the same form
  as `flame job wait` (below).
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
`--max-attempts 2`:

```text
$ flame job get 01a2a423eb2075c794070b6b87498e39
job 01a2a423eb2075c794070b6b87498e39  FAILED
charged 2/2  dispatched 2  executions 2
result: attempts_exhausted exit=7
#  ATTEMPT                           NODE      STATE   REASON
1  01a2a423ebf17ceeaebd20a8be4c1cfb  010f686f  FAILED  exit_nonzero
2  01a2a423f1eb7869b02adbd5957c00d8  010f686f  FAILED  exit_nonzero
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

- `attempts_exhausted`: the charged attempts ran out. The result carries the exit code of
  the last attempt that produced one; `-` if none did (a timeout, for example).
- `dispatch_limit`: the 4 × limit was reached without running out of charged attempts.

The result does not repeat *why* each attempt failed. That is on the attempt rows in
`flame job get` (`exit_nonzero`, `run_timeout`, ...).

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

It exits 0 for every final state, including `FAILED` and `CANCELLED`, so check the state
word (or `--json`'s `state`) in scripts.

**`flame job history`** lists every transition of the job and its attempts, with the actor
(`flamed` or the node's `agent`). It is the place to look when a job took longer than
expected:

```text
$ flame job history 01a2a423eb2075c794070b6b87498e39
AT            ACTOR   FROM        TO          REASON                ATTEMPT
18:22:27.109  flamed              ADMITTING   submit
18:22:27.118  flamed  ADMITTING   PENDING     spec_written
18:22:27.303  flamed  PENDING     RUNNING     granted               01a2a423
18:22:28.557  agent   LEASED      RUNNING     vm_started            01a2a423
18:22:28.611  agent   RUNNING     FAILED      exit_nonzero          01a2a423
18:22:28.611  flamed  RUNNING     PENDING     attempt_exit_nonzero
18:22:28.840  flamed  PENDING     RUNNING     granted               01a2a423
18:22:29.904  agent   LEASED      FAILED      exit_nonzero          01a2a423
18:22:29.914  flamed  RUNNING     FINALIZING  decide_failure
18:22:29.926  flamed  FINALIZING  FAILED      attempts_exhausted
```

History is kept for 7 days after a job ends.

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
pages, and `--limit N` changes the page size. There is no filter by state.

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
winning attempt, or of the last attempt if the job did not succeed. Lines from the guest
kernel (`[    0.783678] reboot: Restarting system` after your command exits, and now and
then a few boot messages at the start) appear around your own output; filter them with
`grep -v '^\['` if they are in the way.

**How failure is reported.** A failed job has a result too, with `state` `FAILED`, a reason
(`attempts_exhausted` or `dispatch_limit`) and the last exit code. It has no output you can
extract:

```text
$ flame job result 01a2a423eb2075c794070b6b87498e39 --extract ./out2
01a2a423eb2075c794070b6b87498e39 FAILED reason=attempts_exhausted exit=7 charged=2 executions=2
flame: job has no committed output
```

To find out why it failed, read `flame job get` (each attempt's reason) and
`flame job logs` (what the last attempt printed).

**Before the job is final**, `result` and `logs` (without `-f`) are refused:

```text
flame: not_terminal (not_found): job 01a2a4240943741ab8868338ffa96ea7 has no result yet
```

Use `flame job wait` first, or `logs -f`.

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

A cancelled job has no output.

**Draining** is an operator action, but you will see its effects. `flame node drain NODE_ID`
tells a node to take no new work. Its running attempts get 60 seconds to finish. Whatever is
still running then is handed back (`ABANDONED`, not charged) and runs again elsewhere from
the start, and the node leaves (`LEFT` in `flame node ls`). Stopping an agent with SIGTERM
does the same. For you, a drain is at worst a restart of your job that does not use up its
attempts. `NODE_ID` is the full ID; `flame node ls` shows only its first 8 characters, and
`flame node ls --json` shows it whole.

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

Friction found while checking this guide against the built CLI. Each is how the system
behaves today, not a recommendation.

1. There is no job file: a job exists only as `flame job submit` flags, so saving,
   reviewing or resubmitting a job definition means keeping the shell command.
2. Inputs are uploaded before the job is validated. A submit refused for size has already
   uploaded the file, and that blob stays in the bucket until an operator runs GC.
3. Inputs must be single files with flat names; directories have to be packed first.
4. The default `--max-attempts 3` retries ordinary non-zero exits, so a broken command runs
   three times before the job fails.
5. A failed job's result says `attempts_exhausted`, not why. The cause is only on the
   attempt rows (`flame job get`).
6. A failed attempt's `out/` is stored, but `flame job result --extract` refuses it ("job
   has no committed output"); there is no CLI way to get partial output from a failure.
7. Operator GC (`flamed gc --delete`) deletes the files of every attempt that did not
   win, including the last attempt of a failed job, so `flame job logs` for a failed job
   can come back empty afterwards.
8. `flame job result` and `flame job logs` (without `-f`) fail with
   `not_terminal (not_found)` until the job is final. "Not found" reads as if the job does
   not exist.
9. `flame job wait`, `flame job result` and `submit --wait` exit 0 for `FAILED` and
   `CANCELLED` jobs; scripts must parse the state.
10. `flame job submit --wait` gives up after 10 minutes in total, upload included, with a
    deadline error, even when the job is still running. `flame job wait`
    has no limit and no `--timeout` flag.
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
16. `flame node ls` shows 8-character node IDs, but `flame node drain` and `evict` need
    the full ID from `--json`.
17. `flame job ls` has no filter by state and lists by ID only.
18. The stage and collect budgets (2 minutes each) cannot be set per job. A very large
    input on a slow link fails `stage_timeout` and is retried with the same budget.
19. `flame job result --extract` holds the whole output in memory before unpacking it (up
    to 4 GiB).
20. `flame image get` prints only JSON, with or without `--json`.
21. `flame job history` mixes job transitions (`PENDING → RUNNING`) and attempt
    transitions (`LEASED → RUNNING`) in the same FROM/TO columns.
22. `flame node drain` prints `... drained` as soon as the drain starts; the node keeps
    running work for up to 60 seconds afterwards.
23. Looking up something that does not exist is answered with internals: `flame job get`
    on an unknown job ID prints `not_found (not_found): not found: no rows in result set`,
    and `flame image get` on an unknown tag prints an object-store key with `HTTP 404
    NoSuchKey`.
24. A failed job can report `exit=0`: when the command succeeded but the attempt failed
    afterwards (`output_too_large`, for example), the result is `FAILED
    reason=attempts_exhausted exit=0`.
25. Once a job is final, `flame job logs` prints one attempt only (the winner, or the last).
    There is no way to choose an attempt, so the log of an earlier failed attempt of a job
    that later succeeded cannot be read through the CLI.
