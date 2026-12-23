// Package vmm defines the Runner interface: start one microVM for one attempt, watch it,
// and kill it through its cgroup. Implementations live in subpackages: firecracker/
// (shipped) and vmmtest/ (scripted, test-only, linked into no binary).
package vmm

import (
	"context"
	"errors"
	"io"
	"time"
)

// KillCause says why the runner killed a VM. The zero value means it was not killed: the
// VM exited on its own.
type KillCause int

const (
	NotKilled         KillCause = iota
	KilledStop                  // a stop request from the control plane (or a cancel)
	KilledSelfFence             // the agent lost contact with the control plane
	KilledRunDeadline           // the job's run budget (timeout_s) ran out
	KilledShutdown              // the launching process is shutting down
)

func (c KillCause) String() string {
	switch c {
	case NotKilled:
		return "not_killed"
	case KilledStop:
		return "stop"
	case KilledSelfFence:
		return "self_fence"
	case KilledRunDeadline:
		return "run_deadline"
	case KilledShutdown:
		return "shutdown"
	}
	return "unknown"
}

// KillError carries a KillCause through context.WithCancelCause.
type KillError struct{ Cause KillCause }

func (e *KillError) Error() string { return "vm killed: " + e.Cause.String() }

// CauseOf extracts the kill cause from a context error cause; unrecognised causes map
// to KilledShutdown.
func CauseOf(err error) KillCause {
	var ke *KillError
	if errors.As(err, &ke) {
		return ke.Cause
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return KilledRunDeadline
	}
	return KilledShutdown
}

// Spec is everything a runner needs to boot one attempt.
type Spec struct {
	AttemptID   string // 32 hex
	Kernel      string // path
	Rootfs      string // path; attached read-only, shared between VMs
	BootArgs    string // without init= and flame.* arguments; the runner adds them
	InputDrive  string // path; attached read-only
	OutputDrive string // path; attached read-write
	VCPUs       int
	MemMiB      int
	Dir         string    // the attempt's own directory (config, logs)
	Console     io.Writer // receives every console byte; must not block for long
	RunTimeout  time.Duration
}

// Result is what happened to the VM.
type Result struct {
	Killed     KillCause // NotKilled if the VM exited by itself
	VMMExit    int       // the VMM's exit status, -1 if killed by signal
	Started    time.Time
	Ended      time.Time
	ConsoleLen int64
}

// Runner boots one microVM and returns when it is gone. Cancelling ctx kills the VM; the
// cancel cause (a *KillError) is reported in Result.Killed. RunTimeout is enforced by the
// runner itself as KilledRunDeadline. Run returns only after every process of the VM has
// exited.
type Runner interface {
	Run(ctx context.Context, spec Spec) (Result, error)
}
