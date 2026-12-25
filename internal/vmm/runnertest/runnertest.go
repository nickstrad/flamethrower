// Package runnertest is the runner contract suite (PLAN.md section 7, layer 5): the same
// cases run against every vmm.Runner — the scripted runner (vmmtest) and the Firecracker
// runner — through the real attempt executor (internal/agent.RunAttempt), so the fake is
// known to behave like the real thing. Cases are defined by guest commands that the real
// guest runs with busybox sh; ScriptFor teaches the scripted runner the same commands.
package runnertest

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/vmmtest"
)

// Case is one contract case.
type Case struct {
	Name       string
	Command    []string
	Inputs     map[string]string
	Res        agent.Resources
	RunTimeout time.Duration
	StopAfter  time.Duration // >0: cancel with KilledStop after this long
	Want       domain.Classification
	WantExit   *int32
	WantFiles  map[string]string // expected files in output.tar
	WantLog    string            // substring of the recorded console log
	WantTrunc  bool
	LogCap     int64 // bytes; 0 = Res.LogMiB
}

func i32(v int32) *int32 { return &v }

var small = agent.Resources{VCPUs: 1, MemMiB: 128, ScratchMiB: 32, OutputMiB: 4, LogMiB: 1}

// Cases is the contract. timeoutScale stretches run timeouts for real VMs (boot time).
func Cases(timeoutScale time.Duration) []Case {
	tiny := small
	tiny.OutputMiB = 1
	return []Case{
		{Name: "success", Command: []string{"/bin/sh", "-c", "cat /work/in/data.txt > /work/out/copy.txt; echo contract-hello"},
			Inputs: map[string]string{"data.txt": "payload-bytes\n"}, Res: small, RunTimeout: 30 * timeoutScale,
			Want: domain.Classification{State: domain.AttemptSucceeded, Reason: domain.ReasonOK}, WantExit: i32(0),
			WantFiles: map[string]string{"copy.txt": "payload-bytes\n"}, WantLog: "contract-hello"},
		{Name: "empty_output", Command: []string{"/bin/true"}, Res: small, RunTimeout: 30 * timeoutScale,
			Want: domain.Classification{State: domain.AttemptSucceeded, Reason: domain.ReasonOK}, WantExit: i32(0),
			WantFiles: map[string]string{}},
		{Name: "exit_nonzero", Command: []string{"/bin/sh", "-c", "echo partial > /work/out/x.txt; exit 3"}, Res: small,
			RunTimeout: 30 * timeoutScale,
			Want:       domain.Classification{State: domain.AttemptFailed, Reason: domain.ReasonExitNonzero}, WantExit: i32(3),
			WantFiles: map[string]string{"x.txt": "partial\n"}},
		{Name: "run_timeout", Command: []string{"/bin/sleep", "600"}, Res: small, RunTimeout: 2 * timeoutScale,
			Want: domain.Classification{State: domain.AttemptTimedOut, Reason: domain.ReasonRunTimeout}},
		{Name: "stop", Command: []string{"/bin/sleep", "600"}, Res: small, RunTimeout: 60 * timeoutScale,
			StopAfter: 1 * timeoutScale, Want: domain.Classification{Stopped: true, Reason: domain.ReasonStopped}},
		{Name: "guest_crash", Command: []string{"/bin/sh", "-c", "echo c > /proc/sysrq-trigger; sleep 60"}, Res: small,
			RunTimeout: 30 * timeoutScale,
			Want:       domain.Classification{State: domain.AttemptFailed, Reason: domain.ReasonGuestCrashed}},
		{Name: "output_too_large", Command: []string{"/bin/sh", "-c", "head -c 2000000 /dev/zero > /work/out/big"}, Res: tiny,
			RunTimeout: 30 * timeoutScale,
			Want:       domain.Classification{State: domain.AttemptFailed, Reason: domain.ReasonOutputTooLarge}, WantExit: i32(0)},
		// D32: a link in /work/out is committed as an invalid record, not left uncommitted.
		{Name: "output_link", Command: []string{"/bin/sh", "-c", "echo kept > /work/out/a.txt; ln -s /etc/passwd /work/out/link"},
			Res: small, RunTimeout: 30 * timeoutScale,
			Want: domain.Classification{State: domain.AttemptFailed, Reason: domain.ReasonOutputInvalid}, WantExit: i32(0)},
		{Name: "children_left_running", Command: []string{"/bin/sh", "-c", "sleep 1000 & echo spawned; echo done > /work/out/d.txt"},
			Res: small, RunTimeout: 30 * timeoutScale,
			Want: domain.Classification{State: domain.AttemptSucceeded, Reason: domain.ReasonOK}, WantExit: i32(0),
			WantFiles: map[string]string{"d.txt": "done\n"}, WantLog: "spawned"},
		{Name: "isolation", Command: []string{"/bin/sh", "-c",
			"if touch /rootfs-write-probe 2>/dev/null; then echo rootfs-writable; exit 9; fi; " +
				"ls /sys/class/net > /work/out/net.txt; [ \"$(cat /work/out/net.txt)\" = lo ] || exit 8; echo isolated"},
			Res: small, RunTimeout: 30 * timeoutScale,
			Want: domain.Classification{State: domain.AttemptSucceeded, Reason: domain.ReasonOK}, WantExit: i32(0),
			WantFiles: map[string]string{"net.txt": "lo\n"}, WantLog: "isolated"},
		{Name: "log_cap", Command: []string{"/bin/sh", "-c", "yes chatty-guest-line | head -c 200000; echo"}, Res: small,
			RunTimeout: 60 * timeoutScale,
			Want:       domain.Classification{State: domain.AttemptSucceeded, Reason: domain.ReasonOK}, WantExit: i32(0),
			WantTrunc: true, WantLog: "chatty-guest-line", LogCap: 64 << 10},
	}
}

// ScriptFor teaches the scripted runner the contract's commands.
func ScriptFor() vmmtest.Script {
	return func(job vmmtest.GuestJob, in map[string][]byte) vmmtest.Behaviour {
		cmd := strings.Join(job.Command, " ")
		switch {
		case strings.Contains(cmd, "contract-hello"):
			return vmmtest.Behaviour{Console: []byte("contract-hello\n"), Files: map[string][]byte{"copy.txt": in["data.txt"]}}
		case cmd == "/bin/true":
			return vmmtest.Behaviour{}
		case strings.Contains(cmd, "exit 3"):
			return vmmtest.Behaviour{ExitCode: 3, Files: map[string][]byte{"x.txt": []byte("partial\n")}}
		case strings.HasPrefix(cmd, "/bin/sleep"):
			return vmmtest.Behaviour{Hang: true}
		case strings.Contains(cmd, "sysrq"):
			return vmmtest.Behaviour{Crash: true}
		case strings.Contains(cmd, "/dev/zero"):
			return vmmtest.Behaviour{Overflow: true}
		case strings.Contains(cmd, "ln -s"):
			return vmmtest.Behaviour{Files: map[string][]byte{"a.txt": []byte("kept\n")}, Link: true}
		case strings.Contains(cmd, "spawned"):
			return vmmtest.Behaviour{Console: []byte("spawned\n"), Files: map[string][]byte{"d.txt": []byte("done\n")}}
		case strings.Contains(cmd, "rootfs-write-probe"):
			return vmmtest.Behaviour{Console: []byte("isolated\n"), Files: map[string][]byte{"net.txt": []byte("lo\n")}}
		case strings.Contains(cmd, "chatty"):
			return vmmtest.Behaviour{Console: bytes.Repeat([]byte("chatty-guest-line\n"), 200000/18)}
		}
		return vmmtest.Behaviour{Crash: true}
	}
}

// Run executes every case against runner with img.
func Run(t *testing.T, runner vmm.Runner, img agent.Image, timeoutScale time.Duration) {
	for _, c := range Cases(timeoutScale) {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			RunCase(t, runner, img, c)
		})
	}
}

// RunCase runs one case and checks it.
func RunCase(t *testing.T, runner vmm.Runner, img agent.Image, c Case) agent.AttemptReport {
	t.Helper()
	dir := t.TempDir()
	var inputs []agent.InputFile
	for name, body := range c.Inputs {
		p := filepath.Join(dir, "src-"+name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, agent.InputFile{Name: name, Path: p})
	}
	plan := agent.AttemptPlan{
		AttemptID: domain.NewAttemptID(), Image: img, Command: c.Command, Inputs: inputs,
		Resources: c.Res, RunTimeout: c.RunTimeout, Dir: filepath.Join(dir, "attempt"), LogCapBytes: c.LogCap,
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	if c.StopAfter > 0 {
		tm := time.AfterFunc(c.StopAfter, func() { cancel(&vmm.KillError{Cause: vmm.KilledStop}) })
		defer tm.Stop()
	}
	rep, err := agent.RunAttempt(ctx, runner, plan)
	if err != nil {
		t.Fatalf("RunAttempt: %v", err)
	}
	if rep.Class != c.Want {
		log, _ := os.ReadFile(filepath.Join(plan.Dir, "log", "000001.log"))
		if len(log) > 2000 {
			log = log[len(log)-2000:]
		}
		t.Fatalf("classification %+v, want %+v (drive: %s)\nconsole tail:\n%s", rep.Class, c.Want, rep.DriveErr, log)
	}
	if c.WantExit != nil {
		if rep.ExitCode == nil || *rep.ExitCode != *c.WantExit {
			t.Fatalf("exit code %v, want %d", rep.ExitCode, *c.WantExit)
		}
	}
	if c.WantFiles != nil {
		got, err := agent.ReadOutputTar(rep.OutputPath)
		if err != nil {
			t.Fatalf("read output: %v", err)
		}
		if len(got) != len(c.WantFiles) {
			t.Fatalf("output files %v, want %v", keys(got), keys(c.WantFiles))
		}
		for k, v := range c.WantFiles {
			if got[k] != v {
				t.Fatalf("output %s = %q, want %q", k, got[k], v)
			}
		}
	}
	if c.WantLog != "" {
		log, _ := os.ReadFile(filepath.Join(plan.Dir, "log", "000001.log"))
		if !bytes.Contains(log, []byte(c.WantLog)) {
			t.Fatalf("console log lacks %q", c.WantLog)
		}
	}
	if os.Getenv("FLAME_TEST_DEBUG") != "" {
		t.Logf("%s: recorded %d dropped %d in %s", c.Name, rep.LogRecorded, rep.LogDropped, rep.Ended.Sub(rep.Started))
	}
	if rep.LogTruncated != c.WantTrunc {
		t.Fatalf("log truncated = %v (recorded %d, dropped %d), want %v", rep.LogTruncated, rep.LogRecorded, rep.LogDropped, c.WantTrunc)
	}
	if want := c.LogCap; c.WantTrunc && rep.LogRecorded != want {
		t.Fatalf("recorded %d bytes, want exactly the cap %d", rep.LogRecorded, want)
	}
	return rep
}

func keys[V any](m map[string]V) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}
