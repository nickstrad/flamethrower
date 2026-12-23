// Story: a jailed VMM is confined and still dies with its launcher.
//
// What these tests prove: under the jailer (slice 8) the process the runner started is
// Firecracker itself, running as the jail uid/gid (64000) with no capabilities, in
// seccomp filter mode, in its own mount namespace with the chroot as its root, and still
// inside the attempt's cgroup. When the launching process is SIGKILLed mid-run, the VMM
// is gone and the attempt cgroup is empty within seconds even though the jailer's
// privilege drop cleared the parent-death signal (the watchdog's job). The host-wide VM
// slot stays held for as long as the VMM lives (the watchdog holds it, because the
// jailer closes inherited descriptors).
// How they probe: real VMs (FLAME_TEST_KVM=1). The launcher is this test binary re-run
// as a child (FLAME_TEST_JAIL_CHILD=1) that boots `sleep 600` and blocks; the parent
// finds the VMM through the child's cgroup root, reads /proc, then kills the child by the
// PID it recorded when it started it.
// What they do not prove: that Firecracker's seccomp filter is the right one (that is
// Firecracker's contract), or anything about the SDK launcher's jail beyond the contract
// suite (the child uses the default SDK launcher).
package runnertest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
	"github.com/nickstrad/flamethrower/internal/vmm/firecracker"
)

// TestJailedLauncherChild is the launcher half: it runs only as the child of
// TestJailedVMMConfinedAndDiesWithLauncher and never returns on its own.
func TestJailedLauncherChild(t *testing.T) {
	if os.Getenv("FLAME_TEST_JAIL_CHILD") != "1" {
		t.Skip("child half of TestJailedVMMConfinedAndDiesWithLauncher")
	}
	root, err := cgroup.Open(os.Getenv("FLAME_TEST_JAIL_CGROOT"))
	if err != nil {
		t.Fatal(err)
	}
	bin := os.Getenv("FLAME_FIRECRACKER")
	if bin == "" {
		bin = "/opt/lab-firecracker/bin/firecracker"
	}
	r, err := firecracker.NewSDK(firecracker.Config{Binary: bin, Cgroups: root, Jail: jailCfg(t)})
	if err != nil {
		t.Fatal(err)
	}
	plan := agent.AttemptPlan{AttemptID: domain.NewAttemptID(), Image: FirecrackerImage(t),
		Command: []string{"/bin/sleep", "600"}, Resources: small, RunTimeout: 10 * time.Minute,
		Dir: os.Getenv("FLAME_TEST_JAIL_DIR")}
	_, err = agent.RunAttempt(context.Background(), r, plan)
	t.Fatalf("launcher child returned: %v", err)
}

func procStatus(t *testing.T, pid string) map[string]string {
	t.Helper()
	b, err := os.ReadFile("/proc/" + pid + "/status")
	if err != nil {
		t.Fatalf("read status of %s: %v", pid, err)
	}
	m := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok {
			m[k] = strings.Join(strings.Fields(v), " ")
		}
	}
	return m
}

func TestJailedVMMConfinedAndDiesWithLauncher(t *testing.T) {
	_ = NewFirecracker(t) // skips unless FLAME_TEST_KVM=1
	_ = jailCfg(t)
	_ = FirecrackerImage(t)
	cgRoot := filepath.Join(cgroup.DefaultRoot, "test-jailkill-"+strconv.Itoa(os.Getpid()))
	dir := filepath.Join(t.TempDir(), "attempt")
	child := exec.Command(os.Args[0], "-test.run=^TestJailedLauncherChild$", "-test.count=1")
	child.Env = append(os.Environ(), "FLAME_TEST_JAIL_CHILD=1", "FLAME_TEST_JAIL_CGROOT="+cgRoot, "FLAME_TEST_JAIL_DIR="+dir)
	child.Stdout, child.Stderr = os.Stderr, os.Stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	launcher := child.Process.Pid // recorded: the only PID this test kills
	killed := false
	t.Cleanup(func() {
		if !killed {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
		// What a restarting agent does with leftovers: kill by cgroup, remove the dirs.
		if r, err := cgroup.Open(cgRoot); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			// A killed cgroup can refuse rmdir (EBUSY) for a moment while its last
			// task is torn down; retry until the deadline.
			for ctx.Err() == nil {
				if _, err := r.Sweep(ctx); err == nil && os.Remove(cgRoot) == nil {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
	})

	// Find the VMM: the process in the attempt cgroup whose comm is "firecracker".
	var vmmPID, attemptCG string
	deadline := time.Now().Add(30 * time.Second)
	for vmmPID == "" && time.Now().Before(deadline) {
		groups, _ := filepath.Glob(filepath.Join(cgRoot, "attempt-*"))
		for _, g := range groups {
			pids, _ := cgroup.Procs(g)
			for _, p := range pids {
				if c, _ := os.ReadFile("/proc/" + p + "/comm"); strings.TrimSpace(string(c)) == "firecracker" {
					// The jailer execs Firecracker under the same comm only after the
					// privilege drop; wait until the uid has changed.
					if procStatus(t, p)["Uid"] != "0 0 0 0" {
						vmmPID, attemptCG = p, g
					}
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if vmmPID == "" {
		t.Fatal("no jailed VMM appeared in the attempt cgroup within 30 s")
	}

	st := procStatus(t, vmmPID)
	// Uid/Gid lines are real, effective, saved, filesystem: all four the jail id.
	if want := "64000 64000 64000 64000"; st["Uid"] != want || st["Gid"] != want {
		t.Fatalf("VMM %s runs as Uid %q Gid %q, want %q", vmmPID, st["Uid"], st["Gid"], want)
	}
	if st["CapEff"] != "0000000000000000" || st["CapPrm"] != "0000000000000000" {
		t.Fatalf("VMM %s keeps capabilities: CapEff %s CapPrm %s", vmmPID, st["CapEff"], st["CapPrm"])
	}
	// Seccomp: 2 = filter mode (Firecracker installs its default filter per thread; the
	// main thread has it after the API/config stage).
	if st["Seccomp"] != "2" {
		t.Fatalf("VMM %s Seccomp %q, want 2 (filter)", vmmPID, st["Seccomp"])
	}
	self, _ := os.Readlink("/proc/self/ns/mnt")
	theirs, err := os.Readlink("/proc/" + vmmPID + "/ns/mnt")
	if err != nil || theirs == self {
		t.Fatalf("VMM %s shares the host mount namespace (%s, %v)", vmmPID, theirs, err)
	}
	// In its own namespace the jail is "/": the binary it runs is the jailer's copy.
	if exe, _ := os.Readlink("/proc/" + vmmPID + "/exe"); exe != "/firecracker" {
		t.Fatalf("VMM %s exe %q, want /firecracker inside the chroot", vmmPID, exe)
	}
	// The chroot is under the attempt directory and holds the drives as links.
	jailRoot := filepath.Join(dir, "jail", "firecracker")
	if _, err := os.Stat(jailRoot); err != nil {
		t.Fatalf("no chroot under the attempt directory: %v", err)
	}
	// The VMM holds no slot lock descriptor (the jailer closed it); the watchdog does.
	slotHolders := 0
	pids, _ := cgroup.Procs(attemptCG)
	for _, p := range pids {
		fds, _ := filepath.Glob("/proc/" + p + "/fd/*")
		for _, fd := range fds {
			if l, _ := os.Readlink(fd); strings.HasPrefix(l, "/run/lock/flamethrower-vm-slots/") {
				slotHolders++
				if p == vmmPID {
					t.Logf("note: VMM %s holds a slot descriptor %s", p, l)
				}
			}
		}
	}
	if slotHolders == 0 {
		t.Fatalf("no process in %s holds a VM slot lock", attemptCG)
	}

	t.Logf("VMM %s: Uid %s, Seccomp %s, NoNewPrivs %s, mnt ns %s (host %s), %d slot holder(s) in %s",
		vmmPID, st["Uid"], st["Seccomp"], st["NoNewPrivs"], theirs, self, slotHolders, attemptCG)

	// Kill the launcher by its recorded PID; its cwd is this package directory.
	if cwd, err := os.Readlink("/proc/" + strconv.Itoa(launcher) + "/cwd"); err != nil {
		t.Fatalf("launcher %d: %v", launcher, err)
	} else if wd, _ := os.Getwd(); cwd != wd {
		t.Fatalf("launcher %d cwd %s is not ours (%s); refusing to kill", launcher, cwd, wd)
	}
	if err := syscall.Kill(launcher, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	killed = true
	_ = child.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := cgroup.WaitEmpty(ctx, attemptCG); err != nil {
		t.Fatalf("attempt cgroup not empty 5 s after the launcher was SIGKILLed: %v", err)
	}
	if _, err := os.Stat("/proc/" + vmmPID); err == nil {
		t.Fatalf("VMM %s survived its launcher", vmmPID)
	}
	t.Logf("launcher %d SIGKILLed; VMM %s gone; %s empty", launcher, vmmPID, attemptCG)
}

// TestJailedRunRemovesChroot: after a jailed attempt the chroot is gone and the output
// the runner read back came through the attempt directory's own drive.
func TestJailedRunRemovesChroot(t *testing.T) {
	r, _ := newJailed(t, true)
	c := Cases(time.Second)[0] // success: verified output copy.txt
	rep := RunCase(t, r, FirecrackerImage(t), c)
	dir := filepath.Dir(rep.OutputPath)
	if _, err := os.Stat(filepath.Join(dir, "jail")); !os.IsNotExist(err) {
		t.Fatalf("chroot left under %s: %v", dir, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "output.drive")); err != nil {
		t.Fatalf("output drive gone with the chroot: %v", err)
	}
}
