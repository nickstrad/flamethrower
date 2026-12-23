// Package spawn starts VMM processes from one OS thread locked for the life of the
// process, so a parent-death signal (Pdeathsig, which Linux ties to the creating thread,
// not the process) fires only when the launching process itself dies (PLAN.md section
// 2.4, S3). Children are born inside a cgroup (clone3 CLONE_INTO_CGROUP).
package spawn

import (
	"fmt"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
)

type request struct {
	fn    func() error
	reply chan error
}

var (
	once sync.Once
	reqs chan request
)

func loop() {
	runtime.LockOSThread() // never unlocked: this goroutine and its thread live forever
	for r := range reqs {
		r.reply <- r.fn()
	}
}

// Start starts cmd on the dedicated thread with Pdeathsig SIGKILL and, if cgroupFD ≥ 0,
// directly inside that cgroup. It returns once the child exists (or failed to start).
func Start(cmd *exec.Cmd, cgroupFD int) error {
	Prepare(cmd, cgroupFD)
	if err := Do(cmd.Start); err != nil {
		return fmt.Errorf("spawn %s: %w", cmd.Path, err)
	}
	return nil
}

// Prepare sets the parent-death signal and cgroup birth on cmd without starting it, for
// launchers (the Firecracker SDK) that call cmd.Start themselves; they must then be
// driven from Do so the start happens on the locked thread.
func Prepare(cmd *exec.Cmd, cgroupFD int) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	if cgroupFD >= 0 {
		cmd.SysProcAttr.UseCgroupFD = true
		cmd.SysProcAttr.CgroupFD = cgroupFD
	}
}

// Do runs fn on the dedicated locked thread and returns its error. fn must not block for
// long: every VMM launch on this host waits behind it.
func Do(fn func() error) error {
	once.Do(func() {
		reqs = make(chan request)
		go loop()
	})
	reply := make(chan error, 1)
	reqs <- request{fn: fn, reply: reply}
	return <-reply
}
