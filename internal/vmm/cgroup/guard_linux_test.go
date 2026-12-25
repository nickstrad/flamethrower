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
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	helperEnv = "FLAME_GUARD_TEST_HELPER"
	// hogEnv makes this binary a VMM stand-in that is slow to die, as a real Firecracker
	// is: HogMiB of touched memory spread over several threads. After cgroup.kill it
	// leaves cgroup.procs (its thread group is dying) well before it has finished
	// exiting, so the cgroup is still populated and rmdir fails with EBUSY for a while.
	hogEnv = "FLAME_GUARD_TEST_HOG_MIB"
)

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) != "" {
		guardHelper()
		return
	}
	if v := os.Getenv(hogEnv); v != "" {
		hog(v)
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
	if mib := os.Getenv("GUARD_HOG_MIB"); mib != "" {
		vm = exec.Command(os.Args[0], "-test.run=^$")
		// Not this helper's environment: with helperEnv set it would be another helper.
		vm.Env = []string{"PATH=" + os.Getenv("PATH"), hogEnv + "=" + mib}
		// As the real launchers start a VMM: it dies with its parent, so it is already
		// exiting when the guard reads EOF.
		vm.SysProcAttr = &syscall.SysProcAttr{Setsid: true, UseCgroupFD: true, CgroupFD: grp.FD(), Pdeathsig: syscall.SIGKILL}
	}
	if err := vm.Start(); err != nil {
		fail(err)
	}
	if mib, _ := strconv.Atoi(os.Getenv("GUARD_HOG_MIB")); mib > 0 {
		// Ready only once the stand-in holds most of its memory: a kill before that would
		// not exercise a slow exit.
		deadline := time.Now().Add(20 * time.Second)
		for rssMiB(vm.Process.Pid) < mib*9/10 {
			if time.Now().After(deadline) {
				fail(fmt.Errorf("the stand-in %d never reached %d MiB", vm.Process.Pid, mib))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	fmt.Printf("ready %d %d\n", vm.Process.Pid, g.PID())
	// Not `select {}`: with no goroutine runnable and no timer, the runtime ends this
	// process ("all goroutines are asleep - deadlock!") right after "ready", so the owner
	// died by itself, not by the test's SIGKILL, and its parent-death signal sometimes
	// took the stand-in down before startOwner looked (CI chunk, 2026-12-25).
	for {
		time.Sleep(time.Hour)
	}
}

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
	// pending, the runtime ends the process with "all goroutines are asleep - deadlock!"
	// a moment after the memory is touched, so the stand-in died by itself instead of
	// waiting for cgroup.kill. vm-1 usually finished a trial before that; GitHub's runner
	// did not (the CI chunk, 2026-12-25).
	for {
		time.Sleep(time.Hour)
		runtime.KeepAlive(bufs)
	}
}

// rssMiB is a process's resident set in MiB (0 if it cannot be read).
func rssMiB(pid int) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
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

// procState is pid's /proc stat line after the command name, or why it cannot be read.
func procState(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return err.Error()
	}
	return "stat:" + string(b[strings.LastIndexByte(string(b), ')')+1:])
}

// exiting reports whether pid has PF_EXITING set (/proc/<pid>/stat field 9, flags).
func exiting(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true // gone between the two reads
	}
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	if len(f) < 7 {
		return false
	}
	flags, err := strconv.ParseUint(f[6], 10, 64)
	return err == nil && flags&0x4 != 0 // PF_EXITING
}

func exists(p string) bool { _, err := os.Stat(p); return !errors.Is(err, os.ErrNotExist) }

// startOwner starts the helper and returns it with the PIDs of its VMM stand-in and guard.
// env adds variables for the helper (GUARD_HOG_MIB=<n>: a slow-dying stand-in, see hog).
func startOwner(t *testing.T, r *Root, name, dir string, env ...string) (*exec.Cmd, int, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), helperEnv+"=1", "GUARD_ROOT="+r.Path, "GUARD_NAME="+name, "GUARD_DIR="+dir)
	cmd.Env = append(cmd.Env, env...)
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
	if a, c, d := alive(vm), exists(filepath.Join(r.Path, name)), exists(filepath.Join(dir, "output.drive")); !a || !c || !d {
		t.Fatalf("invalid trial: the attempt state is not all there before the kill (VMM %d alive %v, cgroup %v, directory %v; %s)",
			vm, a, c, d, procState(vm))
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

// F1 (2026-12-23 review): a real VMM is slow to die. After cgroup.kill its thread group
// leaves cgroup.procs while its threads are still exiting, so the cgroup is still
// populated and the first rmdir fails with EBUSY. A guard that took an empty
// cgroup.procs for an empty cgroup, or gave up after one rmdir, left the cgroup behind.
func TestGuardRemovesCgroupOfASlowDyingVMM(t *testing.T) {
	r := needCgroups(t)
	for i := range 5 {
		id := fmt.Sprintf("%04d", 10+i)
		name, dir := AttemptName(id), filepath.Join(t.TempDir(), "attempts", id)
		owner, vm, guard := startOwner(t, r, name, dir, "GUARD_HOG_MIB=256")
		killOwner(t, owner)
		waitGone(t, "the guard", func() bool { return !alive(guard) })
		// The guard has finished: whatever it left is what a node left down keeps.
		if exists(filepath.Join(r.Path, name)) {
			t.Fatalf("trial %d: the guard exited and left the attempt cgroup %s", i, name)
		}
		if exists(dir) {
			t.Fatalf("trial %d: the guard exited and left the attempt directory", i)
		}
		// The cgroup is gone, so the kernel has detached every task from it; a stand-in
		// still in /proc must be in its last steps of exiting (PF_EXITING). Newer
		// kernels (GitHub's runner, 7.0) show that window; vm-1's 6.8 rarely did. A
		// stand-in that is alive and not exiting escaped the kill: that fails at once.
		if alive(vm) {
			if !exiting(vm) {
				t.Fatalf("trial %d: the VMM stand-in %d is still alive and not exiting", i, vm)
			}
			t.Logf("trial %d: the stand-in %d was still exiting when the guard finished", i, vm)
			waitGone(t, "the exiting VMM stand-in", func() bool { return !alive(vm) })
		}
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

// startHog starts the slow-dying stand-in in grp and waits until it holds its memory.
func startHog(t *testing.T, grp *Group, mib int) *exec.Cmd {
	t.Helper()
	vm := exec.Command(os.Args[0], "-test.run=^$")
	vm.Env = []string{"PATH=" + os.Getenv("PATH"), hogEnv + "=" + strconv.Itoa(mib)}
	vm.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: grp.FD()}
	if err := vm.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for rssMiB(vm.Process.Pid) < mib*9/10 {
		if time.Now().After(deadline) {
			_ = vm.Process.Kill()
			_ = vm.Wait()
			t.Fatal("the stand-in never reached its memory")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return vm
}

// The same mistake on the Go side (F1): Group.Remove and Root.Sweep must not conclude from
// an empty cgroup.procs, nor give up on the first EBUSY. Here the stand-in is already dying
// when Remove starts, as a VMM is when the launcher or a startup sweep cleans up after it.
func TestRemoveWaitsOutASlowDyingProcess(t *testing.T) {
	r := needCgroups(t)
	for i := range 5 {
		grp, err := r.Create(AttemptName(fmt.Sprintf("r%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		vm := startHog(t, grp, 256)
		_ = vm.Process.Signal(syscall.SIGKILL) // our own child, by its PID
		if err := grp.Remove(t.Context()); err != nil {
			t.Fatalf("trial %d: Remove: %v", i, err)
		}
		_ = vm.Wait()
		if exists(grp.Path) {
			t.Fatalf("trial %d: Remove returned nil and left %s", i, grp.Path)
		}
	}
	for i := range 5 {
		grp, err := r.Create(AttemptName(fmt.Sprintf("s%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		vm := startHog(t, grp, 256)
		_ = vm.Process.Signal(syscall.SIGKILL)
		if _, err := r.Sweep(t.Context()); err != nil {
			t.Fatalf("trial %d: Sweep: %v", i, err)
		}
		_ = vm.Wait()
		if exists(grp.Path) {
			t.Fatalf("trial %d: Sweep returned nil and left %s", i, grp.Path)
		}
	}
}

// A cgroup that cannot be removed (here: it has a child cgroup, so rmdir is EBUSY for
// good) is an error, not silence: Remove returns it, and the guard reports it on stderr
// and exits 1, after still removing the attempt directory.
func TestCgroupThatCannotBeRemovedIsReported(t *testing.T) {
	r := needCgroups(t)
	grp, err := r.Create(AttemptName("busy"))
	if err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(grp.Path, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(child); _ = os.Remove(grp.Path) })

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := grp.Remove(ctx); err == nil || !strings.Contains(err.Error(), "still busy") {
		t.Fatalf("Remove of a cgroup that stays busy: got %v, want a 'still busy' error", err)
	}

	dir := filepath.Join(t.TempDir(), "busy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = pw // startGuard hands the guard os.Stderr
	g, err := startGuard(grp.Path, dir, 300*time.Millisecond)
	os.Stderr = saved
	pw.Close()
	if err != nil {
		t.Fatal(err)
	}
	g.w.Close() // the owner dies without standing the guard down
	werr := g.cmd.Wait()
	msg, _ := io.ReadAll(pr)
	var ee *exec.ExitError
	if !errors.As(werr, &ee) || ee.ExitCode() != 1 {
		t.Fatalf("guard exit: got %v, want exit status 1", werr)
	}
	if !strings.Contains(string(msg), "cannot remove cgroup "+grp.Path) {
		t.Fatalf("guard stderr: %q, want a report naming %s", msg, grp.Path)
	}
	if exists(dir) {
		t.Fatal("the guard left the attempt directory")
	}
	if !exists(grp.Path) {
		t.Fatal("invalid trial: the busy cgroup was removed")
	}
}
