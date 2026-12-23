package firecracker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	sdk "github.com/firecracker-microvm/firecracker-go-sdk"
	"github.com/firecracker-microvm/firecracker-go-sdk/client/models"
	"github.com/sirupsen/logrus"

	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/slots"
	"github.com/nickstrad/flamethrower/internal/vmm/spawn"
)

// SDKRunner drives Firecracker through the Go SDK over its API socket (the second
// candidate of the slice 0 launcher qualification, PLAN.md section 6.1). It keeps the
// same ownership rules as the config-file launcher: per-attempt cgroup, parent-death
// signal from the locked spawn thread, host-wide slot.
type SDKRunner struct{ cfg Config }

// NewSDK validates the configuration.
func NewSDK(cfg Config) (*SDKRunner, error) {
	r, err := New(cfg)
	if err != nil {
		return nil, err
	}
	return &SDKRunner{cfg: r.cfg}, nil
}

func (r *SDKRunner) Run(ctx context.Context, spec vmm.Spec) (res vmm.Result, err error) {
	res = vmm.Result{VMMExit: -1}
	var slot *slots.Slot
	if !r.cfg.NoSlots {
		if slot, err = slots.Acquire(ctx, r.cfg.SlotDir, r.cfg.SlotCount); err != nil {
			return res, err
		}
		defer slot.Release() //nolint:errcheck
	}
	grp, err := r.cfg.Cgroups.Create("attempt-" + spec.AttemptID)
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
	sock := filepath.Join(spec.Dir, "fc.sock")
	errf, err := os.OpenFile(filepath.Join(spec.Dir, "firecracker.stderr"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return res, err
	}
	defer errf.Close() //nolint:errcheck
	pr, pw := io.Pipe()
	console := spec.Console
	if console == nil {
		console = io.Discard
	}
	drained := make(chan int64, 1)
	go func() {
		n, _ := io.Copy(console, pr)
		drained <- n
	}()
	// Firecracker's own log goes to a file, never to stdout: stdout is the guest console,
	// which is the job's log.
	fcLog := filepath.Join(spec.Dir, "firecracker.log")
	if err := os.WriteFile(fcLog, nil, 0o600); err != nil {
		return vmm.Result{}, err
	}
	cmd := sdk.VMCommandBuilder{}.WithBin(r.cfg.Binary).WithSocketPath(sock).AddArgs("--log-path", fcLog, "--level", "Warning").
		WithStdout(pw).WithStderr(errf).Build(context.Background())
	spawn.Prepare(cmd, grp.FD())
	if slot != nil {
		cmd.ExtraFiles = []*os.File{slot.File}
	}
	logger := logrus.New()
	logger.SetOutput(io.Discard)
	cfg := sdk.Config{
		SocketPath:      sock,
		KernelImagePath: spec.Kernel,
		KernelArgs:      BootArgs(spec.BootArgs, r.cfg.InitPath, spec.AttemptID, r.cfg.ExtraBoot),
		Drives: []models.Drive{
			{DriveID: sdk.String("rootfs"), PathOnHost: sdk.String(spec.Rootfs), IsRootDevice: sdk.Bool(true), IsReadOnly: sdk.Bool(true)},
			{DriveID: sdk.String("input"), PathOnHost: sdk.String(spec.InputDrive), IsRootDevice: sdk.Bool(false), IsReadOnly: sdk.Bool(true)},
			{DriveID: sdk.String("output"), PathOnHost: sdk.String(spec.OutputDrive), IsRootDevice: sdk.Bool(false), IsReadOnly: sdk.Bool(false)},
		},
		MachineCfg: models.MachineConfiguration{VcpuCount: sdk.Int64(int64(spec.VCPUs)), MemSizeMib: sdk.Int64(int64(spec.MemMiB))},
		// No ForwardSignals: the agent's signals must not reach the VMM.
		ForwardSignals: []os.Signal{},
	}
	m, err := sdk.NewMachine(context.Background(), cfg, sdk.WithProcessRunner(cmd), sdk.WithLogger(logrus.NewEntry(logger)))
	if err != nil {
		pw.Close()
		return res, fmt.Errorf("firecracker sdk: %w", err)
	}
	// The SDK (v1.0.0) kills the VMM when the context given to Start ends, so this
	// context must live as long as the VM: it is cancelled only after the VM is gone.
	startCtx, cancelStart := context.WithCancel(context.Background())
	defer cancelStart()
	if err := spawn.Do(func() error { return m.Start(startCtx) }); err != nil {
		_ = grp.Kill(context.Background())
		pw.Close()
		<-drained
		return res, fmt.Errorf("firecracker sdk: start: %w", err)
	}
	res.Started = time.Now()
	waited := make(chan error, 1)
	go func() {
		werr := m.Wait(context.Background())
		pw.Close()
		res.ConsoleLen = <-drained
		waited <- werr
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
	select {
	case <-waited:
	case <-ctx.Done():
		if kerr := kill(vmm.CauseOf(context.Cause(ctx))); kerr != nil {
			return res, kerr
		}
		<-waited
	case <-timer:
		if kerr := kill(vmm.KilledRunDeadline); kerr != nil {
			return res, kerr
		}
		<-waited
	}
	res.Ended = time.Now()
	if cmd.ProcessState != nil {
		res.VMMExit = cmd.ProcessState.ExitCode()
	}
	return res, nil
}

var _ = errors.New
