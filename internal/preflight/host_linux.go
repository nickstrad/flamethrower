package preflight

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
	"github.com/nickstrad/flamethrower/internal/vmm/firecracker"
	"github.com/nickstrad/flamethrower/internal/vmm/slots"
)

// Options say what to check.
type Options struct {
	Firecracker, FirecrackerSHA256 string
	Jailer, JailerSHA256           string
	Kernel, KernelSHA256           string
	Rootfs, RootfsSHA256           string
	BootArgs                       string
	CgroupRoot                     string
	SlotDir                        string
	SkipVM                         bool
	// Jailed adds the qualification rows for the SDK launcher under the jailer (slice 8),
	// as uid/gid JailUID/JailGID (0 = firecracker.DefaultJailID).
	Jailed           bool
	JailUID, JailGID int
	Services         func(r *Report) // optional Postgres / object-store rows
	// Layout, when set, is reported as an INFO row: where the defaults came from.
	Layout string
}

const kvmGetAPIVersion = 0xAE00

// Host runs the host rows and the launcher qualification.
func Host(o Options) Report {
	start := time.Now()
	hn, _ := os.Hostname()
	var uts unix.Utsname
	_ = unix.Uname(&uts)
	rep := Report{Host: hn, Arch: runtime.GOARCH}
	if runtime.GOARCH != "amd64" {
		// The platform is x86_64 only (PLAN.md D26). No row on amd64, so its report is unchanged.
		rep.add("arch", Fail, fmt.Sprintf("%s; Flamethrower runs on x86_64 hosts only", runtime.GOARCH))
	}
	rep.add("host", Info, fmt.Sprintf("%s, kernel %s, page size %d, uid %d", unix.ByteSliceToString(uts.Machine[:]),
		unix.ByteSliceToString(uts.Release[:]), os.Getpagesize(), os.Getuid()))
	if o.Layout != "" {
		rep.add("layout", Info, o.Layout)
	}
	if os.Getpagesize() != 4096 {
		rep.add("page size", Fail, fmt.Sprintf("%d; Firecracker validates 4K-page hosts only", os.Getpagesize()))
	} else {
		rep.add("page size", Pass, "4096")
	}

	// KVM.
	kvmOK := false
	if fd, err := unix.Open("/dev/kvm", unix.O_RDWR|unix.O_CLOEXEC, 0); err != nil {
		rep.add("kvm", Fail, fmt.Sprintf("open /dev/kvm read-write: %v (in a sandbox? check from the context that launches VMs)", err))
	} else {
		v, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), kvmGetAPIVersion, 0)
		unix.Close(fd)
		if errno != 0 || v != 12 {
			rep.add("kvm", Fail, fmt.Sprintf("KVM_GET_API_VERSION = %d (errno %v), want 12", v, errno))
		} else {
			kvmOK = true
			rep.add("kvm", Pass, "/dev/kvm read-write, KVM_GET_API_VERSION = 12")
		}
	}

	// Pinned artifacts.
	rep.DigestRow("firecracker binary", o.Firecracker, o.FirecrackerSHA256)
	if o.Firecracker != "" {
		if out, err := exec.Command(o.Firecracker, "--version").Output(); err == nil {
			rep.add("firecracker version", Info, strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)[0])
		}
	}
	rep.DigestRow("jailer binary", o.Jailer, o.JailerSHA256)
	rep.DigestRow("guest kernel", o.Kernel, o.KernelSHA256)
	rep.DigestRow("guest rootfs", o.Rootfs, o.RootfsSHA256)

	// cgroup v2.
	var root *cgroup.Root
	var st unix.Statfs_t
	if err := unix.Statfs("/sys/fs/cgroup", &st); err != nil || st.Type != unix.CGROUP2_SUPER_MAGIC {
		rep.add("cgroup v2", Fail, "/sys/fs/cgroup is not cgroup2")
	} else if r, err := cgroup.Open(o.CgroupRoot); err != nil {
		rep.add("cgroup v2", Fail, err.Error())
	} else if g, err := r.Create("preflight-probe"); err != nil {
		rep.add("cgroup v2", Fail, "subtree not writable: "+err.Error())
	} else {
		_, kerr := os.Stat(filepath.Join(g.Path, "cgroup.kill"))
		rerr := g.Remove(context.Background())
		if kerr != nil || rerr != nil {
			rep.add("cgroup v2", Fail, fmt.Sprintf("cgroup.kill: %v, remove: %v", kerr, rerr))
		} else {
			root = r
			rep.add("cgroup v2", Pass, o.CgroupRoot+" writable; child cgroups have cgroup.kill")
		}
	}

	// Slots.
	ctx, cancel := withTimeout(5 * time.Second)
	if s, err := slots.Acquire(ctx, o.SlotDir, slots.DefaultCount); err != nil {
		rep.add("vm slot locks", Fail, err.Error())
	} else {
		rep.add("vm slot locks", Pass, fmt.Sprintf("took slot %d of %d under %s", s.Index, slots.DefaultCount, o.SlotDir))
		_ = s.Release()
	}
	cancel()

	// Launcher qualification on the job path (PLAN.md section 6.1).
	switch {
	case o.SkipVM:
		rep.pending("launcher qualification", "launcher qualification", "--skip-vm")
	case !kvmOK || root == nil || o.Kernel == "" || o.Rootfs == "":
		rep.add("launcher qualification", Fail, "needs KVM, a cgroup root, a kernel and a rootfs")
	default:
		for _, l := range []string{"sdk", "config-file"} {
			qualify(&rep, l, o, root, firecracker.Jail{})
		}
		if o.Jailed {
			qualify(&rep, "sdk", o, root, firecracker.Jail{Binary: o.Jailer, UID: o.JailUID, GID: o.JailGID})
		}
	}
	if o.Services != nil {
		o.Services(&rep)
	}
	rep.Finish(start)
	return rep
}

type qcase struct {
	row   string
	cmd   []string
	stop  time.Duration
	tmo   time.Duration
	check func(agent.AttemptReport, string) error
}

func qualify(rep *Report, launcher string, o Options, root *cgroup.Root, jail firecracker.Jail) {
	cfg := firecracker.Config{Binary: o.Firecracker, Cgroups: root, SlotDir: o.SlotDir, Jail: jail}
	var runner vmm.Runner
	var err error
	if launcher == "sdk" {
		runner, err = firecracker.NewSDK(cfg)
	} else {
		runner, err = firecracker.New(cfg)
	}
	label := launcher
	if jail.Enabled() {
		label = launcher + " (jailer)"
	}
	if err != nil {
		rep.add(label+": construct", Fail, err.Error())
		return
	}
	img := agent.Image{Kernel: o.Kernel, Rootfs: o.Rootfs, BootArgs: o.BootArgs}
	ok := func(want domain.AttemptState) func(agent.AttemptReport, string) error {
		return func(r agent.AttemptReport, _ string) error {
			if r.Class.State != want {
				return fmt.Errorf("classified %+v, want %s", r.Class, want)
			}
			return nil
		}
	}
	cases := []qcase{
		{row: "two extra drives, verified output, clean power-off (exit 0), console capture",
			cmd: []string{"/bin/sh", "-c", "cp /work/in/probe.txt /work/out/probe.txt; echo console-probe"},
			tmo: 30 * time.Second,
			check: func(r agent.AttemptReport, log string) error {
				if err := ok(domain.AttemptSucceeded)(r, log); err != nil {
					return err
				}
				if r.VMMExit != 0 {
					return fmt.Errorf("VMM exit %d, want 0", r.VMMExit)
				}
				if !strings.Contains(log, "console-probe") {
					return fmt.Errorf("console lacks the probe line")
				}
				out, err := agent.ReadOutputTar(r.OutputPath)
				if err != nil || out["probe.txt"] != "flamethrower-probe\n" {
					return fmt.Errorf("output %v, %v", out, err)
				}
				return nil
			}},
		{row: "read-only rootfs, no network device",
			cmd: []string{"/bin/sh", "-c", "touch /rootfs-probe 2>/dev/null && exit 9; [ \"$(ls /sys/class/net)\" = lo ] || exit 8"},
			tmo: 30 * time.Second, check: ok(domain.AttemptSucceeded)},
		{row: "kill on cancel (through the cgroup)", cmd: []string{"/bin/sleep", "600"}, tmo: 60 * time.Second, stop: 2 * time.Second,
			check: func(r agent.AttemptReport, _ string) error {
				if !r.Class.Stopped {
					return fmt.Errorf("classified %+v, want stopped", r.Class)
				}
				return nil
			}},
		{row: "kill on timeout", cmd: []string{"/bin/sleep", "600"}, tmo: 3 * time.Second, check: ok(domain.AttemptTimedOut)},
	}
	// Measured, not assumed: while each case runs, the attempt cgroup is sampled and must
	// hold the VMM at least once.
	seenIn, cases0 := 0, 0
	for _, c := range cases {
		name := label + ": " + c.row
		dir, err := os.MkdirTemp("", "flamethrower-preflight-")
		if err != nil {
			rep.add(name, Fail, err.Error())
			continue
		}
		in := filepath.Join(dir, "probe.txt")
		_ = os.WriteFile(in, []byte("flamethrower-probe\n"), 0o644)
		plan := agent.AttemptPlan{AttemptID: domain.NewAttemptID(), Image: img, Command: c.cmd,
			Inputs:     []agent.InputFile{{Name: "probe.txt", Path: in}},
			Resources:  agent.Resources{VCPUs: 1, MemMiB: 128, ScratchMiB: 16, OutputMiB: 4, LogMiB: 1},
			RunTimeout: c.tmo, Dir: filepath.Join(dir, "attempt")}
		ctx, cancel := context.WithCancelCause(context.Background())
		if c.stop > 0 {
			time.AfterFunc(c.stop, func() { cancel(&vmm.KillError{Cause: vmm.KilledStop}) })
		}
		t0 := time.Now()
		cg := filepath.Join(root.Path, cgroup.AttemptName(plan.AttemptID.String()))
		sampled := make(chan bool, 1)
		stopSample := make(chan struct{})
		go func() {
			seen := false
			for !seen {
				if ps, _ := cgroup.Procs(cg); len(ps) > 0 {
					seen = true
					break
				}
				select {
				case <-stopSample:
					sampled <- false
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
			<-stopSample
			sampled <- seen
		}()
		r, err := agent.RunAttempt(ctx, runner, plan)
		cancel(nil)
		close(stopSample)
		cases0++
		if <-sampled {
			seenIn++
		}
		log, _ := os.ReadFile(filepath.Join(plan.Dir, "log", "000001.log"))
		left, _ := cgroup.Procs(filepath.Join(root.Path, cgroup.AttemptName(plan.AttemptID.String())))
		switch {
		case err != nil:
			rep.add(name, Fail, err.Error())
		case len(left) > 0:
			rep.add(name, Fail, fmt.Sprintf("%d processes left in the attempt cgroup", len(left)))
		default:
			if cerr := c.check(r, string(log)); cerr != nil {
				rep.add(name, Fail, cerr.Error())
			} else {
				rep.add(name, Pass, fmt.Sprintf("%s in %s, cgroup empty afterwards", string(r.Class.State)+"/"+r.Class.Reason, time.Since(t0).Round(10*time.Millisecond)))
			}
		}
		_ = os.RemoveAll(dir)
	}
	if seenIn != cases0 {
		rep.add(label+": launch inside a per-attempt cgroup", Fail,
			fmt.Sprintf("the VMM was seen in its attempt cgroup under %s in %d of %d runs", root.Path, seenIn, cases0))
		return
	}
	if jail.Enabled() {
		uid, gid := jail.IDs()
		rep.add(label+": launch inside a per-attempt cgroup", Pass,
			fmt.Sprintf("seen in its attempt cgroup in all %d runs; every jailed VMM above was born in %s/attempt-<id> (clone3) and started by the jailer with --uid %d --gid %d, a chroot under its attempt directory and Firecracker's default seccomp filter", cases0, root.Path, uid, gid))
		return
	}
	rep.add(label+": launch inside a per-attempt cgroup", Pass,
		fmt.Sprintf("seen in its attempt cgroup in all %d runs; every VMM above was born in %s/attempt-<id> (clone3) as uid %d; a dedicated service user is set up with the systemd packaging (slice 5)", cases0, root.Path, os.Getuid()))
}
