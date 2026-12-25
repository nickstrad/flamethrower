// Story: a node left down keeps nothing of the attempt it was running (PLAN.md slice 4's
// oracle: "no VMM process and no attempt directory or cgroup is left on any node,
// including the one left down"; SOL-1, fixed 2026-12-23 by the attempt guard of PLAN.md
// section 2.4).
//
// What this test proves: the real flame-agent, SIGKILLed by its recorded PID while its
// launcher runs an attempt and then never restarted, leaves no process in its attempt
// cgroup, no attempt cgroup and no attempt directory, once its job has finished on
// another node; the survivor's success is the job's result. It is Sol's s4-left-down
// host inventory, promoted to the integration gate.
// How it probes: the real flamed and flame-agent binaries on the compose Postgres and
// SeaweedFS (internal/clustertest). The agent's --firecracker is a stand-in script that
// execs this test binary as a VMM that is slow to die, as a real Firecracker is (512 MiB
// of touched memory over several threads: after the kill it leaves cgroup.procs while its
// threads are still exiting, so the cgroup stays populated and rmdir is EBUSY for a
// while; F1 of the 2026-12-23 review, which a stand-in that exits at once, such as
// `sleep`, cannot see). The real config-file launcher runs it in a real attempt cgroup
// with the real parent-death signal, so it is already dying when the guard acts; no VM
// boots and the case runs in the gate. Short lease
// and session TTL let the dead node's attempt be lost and re-granted; the survivor is a
// fake agent (clustertest.Node) that uploads a success and completes.
// What it does not prove: a real VMM or the jailer (demo-s4 kills a real launch, and
// demo-s8 runs jailed agents); systemd's handling of a dead unit (PLAN.md 2.4). Needs
// root, /dev/kvm (the agent checks it at start) and cgroup v2; the gate host has all
// three.
package clustertest_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/clustertest"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
)

func pathExists(p string) bool { _, err := os.Stat(p); return !errors.Is(err, os.ErrNotExist) }

// cgroupProcs lists the PIDs in every attempt cgroup under root.
func cgroupProcs(root string) []string {
	var out []string
	ds, _ := filepath.Glob(filepath.Join(root, "attempt-*"))
	for _, d := range ds {
		if b, err := os.ReadFile(filepath.Join(d, "cgroup.procs")); err == nil {
			out = append(out, strings.Fields(string(b))...)
		}
	}
	return out
}

func procAlive(pid string) bool {
	b, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return false
	}
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	return len(f) > 0 && f[0] != "Z"
}

const (
	hogEnv = "FLAME_CLUSTERTEST_HOG_MIB"
	hogMiB = 512
)

// hog touches mib MiB from several goroutines, so the memory is spread over threads that
// all must exit, then blocks until killed.
func hog(mib string) {
	n, err := strconv.Atoi(mib)
	if err != nil || n <= 0 {
		os.Exit(2)
	}
	const workers = 8
	bufs := make([][]byte, workers)
	done := make(chan struct{})
	for w := range workers {
		go func() {
			b := make([]byte, n<<20/workers)
			for i := 0; i < len(b); i += 4096 {
				b[i] = 1
			}
			bufs[w] = b
			done <- struct{}{}
			select {}
		}()
	}
	for range workers {
		<-done
	}
	// Block on a timer, not on `select {}`: with every goroutine parked and no timer
	// pending, the runtime ends the process with "all goroutines are asleep - deadlock!",
	// so the stand-in died by itself instead of by the guard's cgroup.kill (found by the
	// CI chunk, 2026-12-25; the same fix as internal/vmm/cgroup's hog).
	for {
		time.Sleep(time.Hour)
		runtime.KeepAlive(bufs)
	}
}

// rssMiB is a process's resident set in MiB (0 if it cannot be read).
func rssMiB(pid string) int {
	b, err := os.ReadFile("/proc/" + pid + "/status")
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "VmRSS:" {
			kb, _ := strconv.Atoi(f[1])
			return kb >> 10
		}
	}
	return 0
}

func TestLeftDownNodeKeepsNoAttemptState(t *testing.T) {
	cfg := clustertest.Require(t)
	if os.Geteuid() != 0 {
		t.Skip("needs root: the agent creates cgroups")
	}
	if f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err != nil {
		t.Skipf("the agent refuses to start without /dev/kvm: %v", err)
	} else {
		f.Close()
	}
	c := clustertest.New(t, cfg, binaries(t))
	// The dead node's session must expire and its attempt be lost within the test.
	c.Env["FLAME_LEASE"], c.Env["FLAME_SESSION_TTL"] = "3s", "3s"
	flamed := c.StartFlamed("flamed", "")
	c.WaitHealthy(flamed, 30*time.Second)
	c.PublishImage("leftdown", "v1")

	// The stand-in VMM: the config-file launcher runs it with Firecracker's arguments in
	// the attempt cgroup, with the parent-death signal, which survives exec. It is this
	// test binary in hog mode, slow to die (see hog).
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(c.Dir, "fake-firecracker")
	script := fmt.Sprintf("#!/bin/sh\n%s=%d exec %q -test.run='^$'\n", hogEnv, hogMiB, self)
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	name := c.ID + "-dead"
	state := filepath.Join(c.Dir, "state", "dead")
	cgRoot := filepath.Join(cgroup.DefaultRoot, "agent-"+name)
	t.Cleanup(func() {
		// After the inventory: a failed run must not leave its cgroups on the host.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = (&cgroup.Root{Path: cgRoot}).Sweep(ctx)
		_ = os.Remove(cgRoot)
	})

	job := c.Submit(httpapi.SubmitRequest{Image: "leftdown:v1", Command: []string{"true"}, MaxAttempts: 3})
	dead := c.Start("dead", map[string]string{"FLAME_STATE_DIR": state, "FLAME_NODE_NAME": name},
		c.Bin.Path(t, "flame-agent"), "--launcher", "config-file", "--firecracker", fake, "--jailer=off", // a stand-in VMM: unjailed on purpose
		"--vcpus", "1", "--mem-mib", "512", "--disk-reserve-mib", "0")

	// Barrier: the attempt is running on the dead node — its directory holds the drives
	// and its cgroup holds the stand-in VMM, which holds its memory (a kill before that
	// would not exercise a slow exit).
	var attemptDir string
	var vmm []string
	clustertest.Poll(t, 60*time.Second, "the dead node's launcher running an attempt", func() bool {
		if dead.Exited() {
			t.Fatalf("flame-agent exited before running anything:\n%s", dead.LogText())
		}
		ds, _ := filepath.Glob(filepath.Join(state, "attempts", "*", "input.drive"))
		vmm = cgroupProcs(cgRoot)
		if len(ds) == 1 && len(vmm) > 0 && rssMiB(vmm[0]) >= hogMiB*9/10 {
			attemptDir = filepath.Dir(ds[0])
			return true
		}
		return false
	})
	attempt := filepath.Base(attemptDir)
	attemptCG := filepath.Join(cgRoot, cgroup.AttemptName(attempt))
	if !pathExists(attemptCG) {
		t.Fatalf("invalid trial: no cgroup %s for attempt %s", attemptCG, attempt)
	}

	if err := dead.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL the dead node's agent: %v", err)
	}
	if _, ok := dead.WaitExit(10 * time.Second); !ok {
		t.Fatal("the SIGKILLed agent did not exit")
	}

	// The job finishes elsewhere while the dead node stays down: its attempt is lost
	// when its session expires, and the survivor, registered only then (it does not
	// heartbeat, and its session has the same short TTL), is granted the retry.
	clustertest.Poll(t, 30*time.Second, "the dead node's attempt LOST", func() bool {
		return c.SQL("select state from attempts where attempt_id='"+attempt+"'") == string(domain.AttemptLost)
	})
	survivor := c.NewNode("survivor")
	retry := survivor.ClaimOne()
	if retry.Job != job {
		t.Fatalf("the survivor was granted job %s, want %s", retry.Job, job)
	}
	if retry.ID.String() == attempt {
		t.Fatalf("invalid trial: the survivor was granted the dead node's attempt %s", attempt)
	}
	survivor.UploadSuccess(retry, []byte("survivor output"))
	ans := survivor.CompleteUntilAnswered(retry, 30*time.Second)
	if ans.Err != nil {
		t.Fatalf("survivor Complete: %v", ans.Err)
	}
	var st string
	clustertest.Poll(t, 30*time.Second, "the job SUCCEEDED by the survivor", func() bool {
		st = c.SQL("select state || ' ' || coalesce(winner, '') from jobs where job_id='" + job.String() + "'")
		return st == "SUCCEEDED "+retry.ID.String()
	})

	// The inventory, with the dead node still down (never restarted, so no startup sweep
	// ran): nothing of its attempt is left on the host.
	for deadline := time.Now().Add(15 * time.Second); pathExists(attemptDir) || pathExists(attemptCG); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			procs, _ := os.ReadFile(filepath.Join(attemptCG, "cgroup.procs"))
			t.Fatalf("15 s after the job finished, the node left down still holds its attempt state: directory %v, cgroup %v (procs %q)",
				pathExists(attemptDir), pathExists(attemptCG), strings.TrimSpace(string(procs)))
		}
	}
	for _, pid := range vmm {
		if procAlive(pid) {
			t.Errorf("the dead node's stand-in VMM %s is still alive", pid)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(state, "attempts", "*")); len(left) != 0 {
		t.Errorf("attempt directories left on the node left down: %v", left)
	}
	if left, _ := filepath.Glob(filepath.Join(cgRoot, "attempt-*")); len(left) != 0 {
		t.Errorf("attempt cgroups left on the node left down: %v", left)
	}
	if !dead.Exited() {
		t.Fatal("the dead node came back during the inventory")
	}
	t.Logf("attempt %s on the node left down: directory, cgroup and VMM %v gone; job %s won by %s",
		attempt, vmm, job, retry.ID)
}
