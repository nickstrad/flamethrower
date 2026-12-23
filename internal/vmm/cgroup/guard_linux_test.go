// Story: an attempt's directory and cgroup do not outlive the agent that owns them
// (PLAN.md slice 4: "no VMM process and no attempt directory or cgroup is left on any
// node, including the one left down"; SOL-1).
//
// What these tests prove: when the owning process is SIGKILLed mid-attempt, the attempt's
// guard kills what is left in the attempt cgroup (here a process that ignores its
// parent's death, as a jailed VMM would without its watchdog), then removes the cgroup and
// the attempt directory; a guard that was released does nothing; a guard and a restarted
// agent's startup sweep acting on the same leftovers at once both succeed and leave
// nothing.
// How they probe: a real helper process (this test binary re-executed) creates a real
// cgroup v2 directory under the agent cgroup root, an attempt directory with files, a
// guard and a `sleep` born in the cgroup; the test kills the helper by its own child PID
// and inventories the host.
// What they do not prove: the agent wiring (internal/agent runGrant, cmd/flame-agent) and
// a real VMM; the real-process left-down case (internal/clustertest) and demo-s4 cover
// those. Needs root and cgroup v2 with cgroup.kill; skips otherwise.
package cgroup

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const helperEnv = "FLAME_GUARD_TEST_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) != "" {
		guardHelper()
		return
	}
	os.Exit(m.Run())
}

// guardHelper plays the agent: it creates the attempt's state and its guard, reports
// what it started, and blocks until it is killed.
func guardHelper() {
	root, name, dir := &Root{Path: os.Getenv("GUARD_ROOT")}, os.Getenv("GUARD_NAME"), os.Getenv("GUARD_DIR")
	fail := func(err error) { fmt.Println("error", err); os.Exit(2) }
	if err := os.MkdirAll(filepath.Join(dir, "log"), 0o700); err != nil {
		fail(err)
	}
	for _, f := range []string{"input.drive", "output.drive", "log/000001.log"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o600); err != nil {
			fail(err)
		}
	}
	grp, err := root.Create(name)
	if err != nil {
		fail(err)
	}
	g, err := root.StartGuard(name, dir)
	if err != nil {
		fail(err)
	}
	// No parent-death signal and its own session: it survives this process, so only the
	// guard's cgroup.kill can end it.
	vm := exec.Command("sleep", "300")
	vm.SysProcAttr = &syscall.SysProcAttr{Setsid: true, UseCgroupFD: true, CgroupFD: grp.FD()}
	if err := vm.Start(); err != nil {
		fail(err)
	}
	fmt.Printf("ready %d %d\n", vm.Process.Pid, g.PID())
	select {}
}

func needCgroups(t *testing.T) *Root {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root (cgroup v2 directories)")
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	r, err := Open(filepath.Join(DefaultRoot, "guardtest-"+hex.EncodeToString(b)))
	if err != nil {
		t.Skipf("no usable cgroup v2 root: %v", err)
	}
	t.Cleanup(func() {
		// Not t.Context(): it is already cancelled when cleanups run.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = r.Sweep(ctx)
		_ = os.Remove(r.Path)
	})
	return r
}

func alive(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	// A zombie has exited; its parent has not reaped it yet.
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	return len(f) > 0 && f[0] != "Z"
}

func exists(p string) bool { _, err := os.Stat(p); return !errors.Is(err, os.ErrNotExist) }

// startOwner starts the helper and returns it with the PIDs of its VMM stand-in and guard.
func startOwner(t *testing.T, r *Root, name, dir string) (*exec.Cmd, int, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), helperEnv+"=1", "GUARD_ROOT="+r.Path, "GUARD_NAME="+name, "GUARD_DIR="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	f := strings.Fields(line)
	if err != nil || len(f) != 3 || f[0] != "ready" {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("helper did not start: %q %v", line, err)
	}
	vm, _ := strconv.Atoi(f[1])
	guard, _ := strconv.Atoi(f[2])
	if !alive(vm) || !exists(filepath.Join(r.Path, name)) || !exists(filepath.Join(dir, "output.drive")) {
		t.Fatalf("invalid trial: the attempt state is not all there before the kill")
	}
	return cmd, vm, guard
}

// killOwner SIGKILLs the helper (this test's own child, by its PID) and reaps it.
func killOwner(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
}

func waitGone(t *testing.T, what string, gone func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !gone() {
		if time.Now().After(deadline) {
			t.Fatalf("%s still present 15 s after the owner died", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestGuardRemovesAttemptStateWhenOwnerDies(t *testing.T) {
	r := needCgroups(t)
	name, dir := AttemptName("0001"), filepath.Join(t.TempDir(), "attempts", "0001")
	other := filepath.Join(filepath.Dir(dir), "0002") // a later attempt's state: untouched
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	owner, vm, guard := startOwner(t, r, name, dir)
	killOwner(t, owner)
	waitGone(t, "the process in the attempt cgroup", func() bool { return !alive(vm) })
	waitGone(t, "the attempt cgroup", func() bool { return !exists(filepath.Join(r.Path, name)) })
	waitGone(t, "the attempt directory", func() bool { return !exists(dir) })
	waitGone(t, "the guard", func() bool { return !alive(guard) })
	if !exists(other) {
		t.Fatal("the guard removed another attempt's directory")
	}
}

func TestReleasedGuardTouchesNothing(t *testing.T) {
	r := needCgroups(t)
	name, dir := AttemptName("0003"), filepath.Join(t.TempDir(), "0003")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	grp, err := r.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	g, err := r.StartGuard(name, dir)
	if err != nil {
		t.Fatal(err)
	}
	pid := g.PID()
	g.Release()
	g.Release() // idempotent
	if alive(pid) {
		t.Fatal("a released guard is still running")
	}
	// Give a misbehaving guard time it does not need, then require both still present.
	time.Sleep(200 * time.Millisecond)
	if !exists(dir) || !exists(grp.Path) {
		t.Fatalf("a released guard removed state (dir %v, cgroup %v)", exists(dir), exists(grp.Path))
	}
	if err := grp.Remove(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// A restarted agent sweeps the same leftovers the guard is removing: both must succeed.
func TestGuardAndStartupSweepRace(t *testing.T) {
	r := needCgroups(t)
	name, dir := AttemptName("0004"), filepath.Join(t.TempDir(), "attempts", "0004")
	owner, vm, _ := startOwner(t, r, name, dir)
	killOwner(t, owner)
	if _, err := r.Sweep(t.Context()); err != nil {
		t.Fatalf("startup sweep beside a guard: %v", err)
	}
	if err := os.RemoveAll(filepath.Dir(dir)); err != nil {
		t.Fatalf("startup removal beside a guard: %v", err)
	}
	waitGone(t, "the process in the attempt cgroup", func() bool { return !alive(vm) })
	waitGone(t, "the attempt cgroup", func() bool { return !exists(filepath.Join(r.Path, name)) })
	waitGone(t, "the attempt directory", func() bool { return !exists(dir) })
}

func TestStartGuardRefusesBadPaths(t *testing.T) {
	r := &Root{Path: "/nonexistent"}
	for _, c := range []struct{ name, dir string }{{"", "/tmp/x"}, {"a/b", "/tmp/x"}, {"..", "/tmp/x"}, {"ok", "rel"}, {"ok", "/"}} {
		if _, err := r.StartGuard(c.name, c.dir); err == nil {
			t.Errorf("StartGuard(%q, %q) accepted", c.name, c.dir)
		}
	}
}
