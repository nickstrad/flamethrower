// Package firecracker is the shipped vmm.Runner: Firecracker started with
// `--no-api --config-file` (the config-file launcher, PLAN.md section 6.1), born inside
// the attempt's cgroup with a parent-death signal, holding a host-wide VM slot.
package firecracker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
	"github.com/nickstrad/flamethrower/internal/vmm/slots"
	"github.com/nickstrad/flamethrower/internal/vmm/spawn"
)

// Config locates Firecracker and the host resources the runner uses.
type Config struct {
	Binary    string       // explicit path, e.g. /opt/lab-firecracker/bin/firecracker
	Cgroups   *cgroup.Root // per-attempt cgroups are created under it
	SlotDir   string       // host-wide slot locks; "" = slots.DefaultDir
	SlotCount int          // 0 = slots.DefaultCount
	NoSlots   bool         // tests that hold a slot themselves
	KillWait  time.Duration
	InitPath  string // default /sbin/flame-init
	ExtraBoot string // appended to the boot args (e.g. flame.debug=1)
	Jail      Jail   // run under the jailer; zero value = off
}

// Runner is the config-file launcher.
type Runner struct{ cfg Config }

// New validates the configuration.
func New(cfg Config) (*Runner, error) {
	if cfg.Binary == "" {
		return nil, errors.New("firecracker: binary path required")
	}
	if _, err := os.Stat(cfg.Binary); err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	if cfg.Cgroups == nil {
		return nil, errors.New("firecracker: cgroup root required")
	}
	if cfg.SlotDir == "" {
		cfg.SlotDir = slots.DefaultDir
	}
	if cfg.SlotCount == 0 {
		cfg.SlotCount = slots.DefaultCount
	}
	if cfg.KillWait == 0 {
		cfg.KillWait = 10 * time.Second
	}
	if cfg.InitPath == "" {
		cfg.InitPath = "/sbin/flame-init"
	}
	if err := cfg.Jail.validate(); err != nil {
		return nil, err
	}
	return &Runner{cfg: cfg}, nil
}

type fcDrive struct {
	DriveID      string `json:"drive_id"`
	PathOnHost   string `json:"path_on_host"`
	IsRootDevice bool   `json:"is_root_device"`
	IsReadOnly   bool   `json:"is_read_only"`
}

type fcConfig struct {
	BootSource struct {
		KernelImagePath string `json:"kernel_image_path"`
		BootArgs        string `json:"boot_args"`
	} `json:"boot-source"`
	Drives        []fcDrive `json:"drives"`
	MachineConfig struct {
		VCPUCount  int `json:"vcpu_count"`
		MemSizeMiB int `json:"mem_size_mib"`
	} `json:"machine-config"`
	Logger struct {
		LogPath string `json:"log_path"`
		Level   string `json:"level"`
	} `json:"logger"`
}

// BootArgs is the kernel command line the runner passes: the image's arguments plus the
// init and the attempt ID flame-init checks against both drives' commit records.
func BootArgs(base, initPath, attemptID, extra string) string {
	s := base + " init=" + initPath + " flame.attempt=" + attemptID
	if extra != "" {
		s += " " + extra
	}
	return s
}

// vmPaths are the paths Firecracker itself opens: host paths without the jailer,
// in-chroot paths with it.
type vmPaths struct{ kernel, rootfs, input, output, log string }

func hostPaths(spec vmm.Spec) vmPaths {
	return vmPaths{spec.Kernel, spec.Rootfs, spec.InputDrive, spec.OutputDrive, filepath.Join(spec.Dir, "firecracker.log")}
}

func (r *Runner) writeConfig(spec vmm.Spec, vp vmPaths) (string, error) {
	var c fcConfig
	c.BootSource.KernelImagePath = vp.kernel
	c.BootSource.BootArgs = BootArgs(spec.BootArgs, r.cfg.InitPath, spec.AttemptID, r.cfg.ExtraBoot)
	c.Drives = []fcDrive{
		{DriveID: "rootfs", PathOnHost: vp.rootfs, IsRootDevice: true, IsReadOnly: true},
		{DriveID: "input", PathOnHost: vp.input, IsReadOnly: true},
		{DriveID: "output", PathOnHost: vp.output, IsReadOnly: false},
	}
	c.MachineConfig.VCPUCount = spec.VCPUs
	c.MachineConfig.MemSizeMiB = spec.MemMiB
	c.Logger.LogPath = vp.log
	c.Logger.Level = "Warning"
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", err
	}
	p := filepath.Join(spec.Dir, "vm.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return "", fmt.Errorf("firecracker: write config: %w", err)
	}
	return p, nil
}

// createLog makes the empty Firecracker log file in the attempt directory (Firecracker
// requires it to exist).
func createLog(spec vmm.Spec) (string, error) {
	logPath := filepath.Join(spec.Dir, "firecracker.log")
	if err := os.WriteFile(logPath, nil, 0o600); err != nil {
		return "", fmt.Errorf("firecracker: create log: %w", err)
	}
	return logPath, nil
}

// jailedLaunch is what Run needs from the jailer, set up after the cgroup exists.
type jailedLaunch struct {
	jail *jailed
	dog  *watchdog
}

// setupJail prepares the chroot and starts the parent-death watchdog in grp. The
// returned cleanup reaps the watchdog and removes the chroot; it is safe on a partial
// setup.
func setupJail(cfg Config, spec vmm.Spec, grp *cgroup.Group, slot *slots.Slot) (*jailedLaunch, func() error, error) {
	jl := &jailedLaunch{}
	cleanup := func() error {
		jl.dog.stop()
		return jl.jail.cleanup()
	}
	logPath, err := createLog(spec)
	if err != nil {
		return nil, cleanup, err
	}
	if jl.jail, err = prepareJail(cfg.Binary, cfg.Jail, spec, logPath); err != nil {
		return nil, cleanup, err
	}
	if jl.dog, err = startWatchdog(grp, slot); err != nil {
		return nil, cleanup, err
	}
	return jl, cleanup, nil
}

// Run boots the VM and returns once every process of it has exited.
func (r *Runner) Run(ctx context.Context, spec vmm.Spec) (res vmm.Result, err error) {
	res = vmm.Result{VMMExit: -1}
	if spec.VCPUs < 1 || spec.MemMiB < 64 {
		return res, fmt.Errorf("firecracker: bad machine size %d vCPU / %d MiB", spec.VCPUs, spec.MemMiB)
	}
	var slot *slots.Slot
	if !r.cfg.NoSlots {
		slot, err = slots.Acquire(ctx, r.cfg.SlotDir, r.cfg.SlotCount)
		if err != nil {
			return res, err
		}
		defer slot.Release() //nolint:errcheck // closing our copy of a lock descriptor
	}
	grp, err := r.cfg.Cgroups.Create(cgroup.AttemptName(spec.AttemptID))
	if err != nil {
		return res, err
	}
	defer func() {
		kctx, cancel := context.WithTimeout(context.Background(), r.cfg.KillWait)
		defer cancel()
		if rerr := grp.Remove(kctx); rerr != nil && err == nil {
			err = rerr
		}
	}()

	var cmd *exec.Cmd
	if r.cfg.Jail.Enabled() {
		jl, cleanup, jerr := setupJail(r.cfg, spec, grp, slot)
		defer func() {
			if cerr := cleanup(); cerr != nil && err == nil {
				err = cerr
			}
		}()
		if jerr != nil {
			return res, jerr
		}
		p := jl.jail
		cfgPath, werr := r.writeConfig(spec, vmPaths{p.kernel, p.rootfs, p.input, p.output, p.log})
		if werr != nil {
			return res, werr
		}
		if err = os.Link(cfgPath, p.HostPath("/vm.json")); err != nil {
			return res, fmt.Errorf("firecracker: jailer: %w", err)
		}
		if err = os.Chown(p.HostPath("/vm.json"), p.uid, p.gid); err != nil {
			return res, fmt.Errorf("firecracker: jailer: %w", err)
		}
		cmd = p.command(r.cfg.Jail, r.cfg.Binary, spec.AttemptID, "--no-api", "--config-file", "/vm.json", "--level", "Warning")
	} else {
		if _, err = createLog(spec); err != nil {
			return res, err
		}
		cfgPath, werr := r.writeConfig(spec, hostPaths(spec))
		if werr != nil {
			return res, werr
		}
		cmd = exec.Command(r.cfg.Binary, "--no-api", "--config-file", cfgPath, "--level", "Warning")
		if slot != nil {
			cmd.ExtraFiles = []*os.File{slot.File}
		}
	}
	cmd.Dir = spec.Dir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return res, err
	}
	errf, err := os.OpenFile(filepath.Join(spec.Dir, "firecracker.stderr"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return res, err
	}
	defer errf.Close() //nolint:errcheck
	cmd.Stderr = errf
	if err = spawn.Start(cmd, grp.FD()); err != nil {
		return res, err
	}
	res.Started = time.Now()
	pidFile := filepath.Join(spec.Dir, "vmm.pid")
	_ = os.WriteFile(pidFile, []byte(fmt.Sprintf("%d\n", cmd.Process.Pid)), 0o600)

	console := spec.Console
	if console == nil {
		console = io.Discard
	}
	drained := make(chan int64, 1)
	go func() {
		n, _ := io.Copy(console, bufio.NewReaderSize(stdout, 64<<10))
		drained <- n
	}()
	waited := make(chan error, 1)
	go func() {
		<-drainedWait(drained, &res)
		waited <- cmd.Wait()
	}()

	var timer <-chan time.Time
	if spec.RunTimeout > 0 {
		t := time.NewTimer(spec.RunTimeout)
		defer t.Stop()
		timer = t.C
	}
	kill := func(cause vmm.KillCause) error {
		res.Killed = cause
		kctx, cancel := context.WithTimeout(context.Background(), r.cfg.KillWait)
		defer cancel()
		return grp.Kill(kctx)
	}
	var werr error
	select {
	case werr = <-waited:
	case <-ctx.Done():
		if kerr := kill(vmm.CauseOf(context.Cause(ctx))); kerr != nil {
			return res, kerr
		}
		werr = <-waited
	case <-timer:
		if kerr := kill(vmm.KilledRunDeadline); kerr != nil {
			return res, kerr
		}
		werr = <-waited
	}
	res.Ended = time.Now()
	if cmd.ProcessState != nil {
		res.VMMExit = cmd.ProcessState.ExitCode()
	}
	var ee *exec.ExitError
	if werr != nil && !errors.As(werr, &ee) {
		return res, fmt.Errorf("firecracker: wait: %w", werr)
	}
	return res, nil
}

// drainedWait waits for the console copy to finish (stdout EOF) before cmd.Wait, as
// os/exec requires for StdoutPipe, and records the byte count.
func drainedWait(drained <-chan int64, res *vmm.Result) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		res.ConsoleLen = <-drained
		close(done)
	}()
	return done
}
