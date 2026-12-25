// Package vmmtest is the scripted vmm.Runner (PLAN.md section 6.2): a test-only runner
// that plays back a behaviour instead of booting a VM. It reads the input drive and
// writes the output drive with the same guestio code flame-init uses, so everything
// around the runner is exercised for real. It is linked into no binary
// (agent_work/scripts/check-imports.sh enforces that) and passes the same runner
// contract suite as the Firecracker runner (internal/vmm/runnertest).
package vmmtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/nickstrad/flamethrower/internal/guestio"
	"github.com/nickstrad/flamethrower/internal/vmm"
)

// GuestJob is the job descriptor the guest would read (init_contract 1).
type GuestJob struct {
	Command []string          `json:"command"`
	Env     map[string]string `json:"env"`
}

// Behaviour is what the scripted guest does.
type Behaviour struct {
	Run      time.Duration     // how long the "command" runs
	Console  []byte            // what it prints
	ExitCode int32             // committed exit code
	Files    map[string][]byte // written under /work/out
	Crash    bool              // die without committing (guest_crashed)
	Garbage  bool              // write a corrupt commit record (output_invalid)
	Overflow bool              // commit an overflow record
	Link     bool              // leave a symlink in /work/out (the guest commits an invalid record)
	Hang     bool              // never finish (until killed)
}

// Script decides a behaviour from the job and its unpacked inputs (name → bytes).
type Script func(job GuestJob, inputs map[string][]byte) Behaviour

// Clock is the time source a Runner may use instead of the wall clock: a subset of
// agent.Clock (internal/agent/agenttest.Clock satisfies it), declared here so this
// package does not import the agent.
type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) (<-chan time.Time, func() bool)
}

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

func (wallClock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	t := time.NewTimer(d)
	return t.C, t.Stop
}

// Runner plays back Script. Started counts VM starts (the "command executions" a test
// can count).
type Runner struct {
	Script  Script
	Started atomic.Int64
	// Clock, if set, times the run (Behaviour.Run, RunTimeout) and the Started/Ended
	// stamps; nil means the wall clock.
	Clock Clock
	// Waiting, if set, is called with true just before the guest starts waiting for its
	// run time, its deadline or its kill, and with false when the wait ends. A test that
	// waits for quiescence counts a waiting guest as idle.
	Waiting func(attemptID string, waiting bool)
}

func (r *Runner) clock() Clock {
	if r.Clock == nil {
		return wallClock{}
	}
	return r.Clock
}

func (r *Runner) Run(ctx context.Context, spec vmm.Spec) (vmm.Result, error) {
	clk := r.clock()
	res := vmm.Result{VMMExit: -1, Started: clk.Now()}
	r.Started.Add(1)
	inF, err := os.Open(spec.InputDrive)
	if err != nil {
		return res, err
	}
	st, err := inF.Stat()
	if err != nil {
		inF.Close()
		return res, err
	}
	lim := guestio.DefaultLimits()
	inRec, payload, err := guestio.ReadDrive(inF, st.Size(), spec.AttemptID, lim)
	inF.Close()
	if err != nil {
		return res, fmt.Errorf("vmmtest: input drive: %w", err)
	}
	tmp, err := os.MkdirTemp(spec.Dir, "guest-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(tmp)
	if err := guestio.ExtractTar(payload, inRec.EntryCount, tmp, lim); err != nil {
		return res, fmt.Errorf("vmmtest: unpack: %w", err)
	}
	var job GuestJob
	jb, err := os.ReadFile(filepath.Join(tmp, ".flame", "job.json"))
	if err != nil {
		return res, err
	}
	if err := json.Unmarshal(jb, &job); err != nil {
		return res, err
	}
	inputs := map[string][]byte{}
	ents, _ := os.ReadDir(filepath.Join(tmp, "in"))
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(tmp, "in", e.Name()))
		if err == nil {
			inputs[e.Name()] = b
		}
	}
	b := r.Script(job, inputs)
	if spec.Console != nil && len(b.Console) > 0 {
		n, _ := spec.Console.Write(b.Console)
		res.ConsoleLen = int64(n)
	}
	var deadline <-chan time.Time
	if spec.RunTimeout > 0 {
		c, stop := clk.NewTimer(spec.RunTimeout)
		defer stop()
		deadline = c
	}
	var done <-chan time.Time
	if !b.Hang {
		c, stop := clk.NewTimer(b.Run)
		defer stop()
		done = c
	}
	if r.Waiting != nil {
		r.Waiting(spec.AttemptID, true)
	}
	var end string
	select {
	case <-ctx.Done():
		end = "killed"
	case <-deadline:
		end = "deadline"
	case <-done:
	}
	if r.Waiting != nil {
		r.Waiting(spec.AttemptID, false)
	}
	switch end {
	case "killed":
		res.Killed = vmm.CauseOf(context.Cause(ctx))
		res.Ended = clk.Now()
		return res, nil
	case "deadline":
		res.Killed = vmm.KilledRunDeadline
		res.Ended = clk.Now()
		return res, nil
	}
	res.Ended = clk.Now()
	res.VMMExit = 0
	if b.Crash {
		return res, nil
	}
	out, err := os.OpenFile(spec.OutputDrive, os.O_RDWR, 0)
	if err != nil {
		return res, err
	}
	defer out.Close()
	ost, err := out.Stat()
	if err != nil {
		return res, err
	}
	if b.Garbage {
		junk := make([]byte, guestio.BlockSize)
		for i := range junk {
			junk[i] = byte(i*7 + 1)
		}
		_, err := out.WriteAt(junk, 0)
		return res, err
	}
	outDir := filepath.Join(tmp, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return res, err
	}
	for name, data := range b.Files {
		p := filepath.Join(outDir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return res, err
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return res, err
		}
	}
	size := ost.Size()
	if b.Overflow {
		// Write a tree bigger than the device so WriteDrive commits an overflow record.
		big := make([]byte, size+guestio.BlockSize)
		if err := os.WriteFile(filepath.Join(outDir, "big"), big, 0o644); err != nil {
			return res, err
		}
	}
	if b.Link {
		if err := os.Symlink("/etc/passwd", filepath.Join(outDir, "link")); err != nil {
			return res, err
		}
	}
	if _, err := guestio.WriteDrive(out, spec.AttemptID, b.ExitCode, outDir, size, lim); err != nil &&
		!errors.Is(err, guestio.ErrOutputRejected) { // committed as invalid, as flame-init does
		return res, fmt.Errorf("vmmtest: commit: %w", err)
	}
	return res, nil
}
