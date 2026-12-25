package agent

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/guestio"
	"github.com/nickstrad/flamethrower/internal/vmm"
)

// Image is a resolved guest image on local disk.
type Image struct {
	Kernel   string
	Rootfs   string
	BootArgs string
}

// InputFile is one input: its name under /work/in and its local path (already verified
// against its digest by the blob cache, or given by the user for run-local).
type InputFile struct {
	Name string
	Path string
}

// Resources are the job's resource request (PLAN.md section 2.1).
type Resources struct {
	VCPUs      int
	MemMiB     int
	ScratchMiB int
	OutputMiB  int
	LogMiB     int
}

// AttemptPlan is everything needed to run one attempt on this host.
type AttemptPlan struct {
	AttemptID  domain.AttemptID
	Image      Image
	Command    []string
	Env        map[string]string
	Inputs     []InputFile
	Resources  Resources
	RunTimeout time.Duration
	Dir        string // the attempt directory; created by RunAttempt
	// LogSegmentSize defaults to 1 MiB.
	LogSegmentSize int64
	// LogFlush, if > 0, seals the current log segment at this interval while the VM runs,
	// and OnSegment is called with each sealed segment (live log following, slice 6).
	// The last segment is sealed by the end of the run and is not passed to OnSegment.
	LogFlush  time.Duration
	OnSegment func(seq int, path string)
	// LogCapBytes, if > 0, replaces Resources.LogMiB as the cap (contract tests use a
	// small cap: the Firecracker serial console moves only ~20 KB/s).
	LogCapBytes int64
	// Console, if set, also receives every console byte (run-local echoes it).
	Console io.Writer
	// Clock drives the log flush ticker (nil: RealClock). The run deadline is the
	// runner's own.
	Clock Clock
}

// AttemptReport is what happened, ready to become outcome.json.
type AttemptReport struct {
	Class        domain.Classification
	ExitCode     *int32 // from a valid commit record
	Record       *guestio.Record
	OutputPath   string // the verified payload (output.tar), if any
	OutputDigest domain.Digest
	OutputLen    int64
	Entries      uint32
	LogRecorded  int64
	LogDropped   int64
	LogSegments  int
	LogTruncated bool
	Started      time.Time
	Ended        time.Time
	VMMExit      int
	DriveErr     string // why the drive was judged invalid
}

// guestJob is the descriptor flame-init reads from .flame/job.json (init_contract 1).
type guestJob struct {
	Command []string          `json:"command"`
	Env     map[string]string `json:"env"`
}

// BootArgsFor adds the per-attempt guest arguments to an image's boot arguments.
func BootArgsFor(base string, r Resources) string {
	return fmt.Sprintf("%s flame.scratch_mib=%d", base, r.ScratchMiB)
}

// BuildInputDrive writes the input drive for plan into path.
func BuildInputDrive(plan AttemptPlan, path string) error {
	jb, err := json.Marshal(guestJob{Command: plan.Command, Env: plan.Env})
	if err != nil {
		return err
	}
	entries := []guestio.Entry{
		{Name: ".flame", Dir: true, Mode: 0o755},
		{Name: ".flame/job.json", Mode: 0o644, Data: jb},
		{Name: "in", Dir: true, Mode: 0o755},
	}
	var total int64 = int64(len(jb))
	ins := append([]InputFile(nil), plan.Inputs...)
	sort.Slice(ins, func(i, j int) bool { return ins[i].Name < ins[j].Name })
	for _, in := range ins {
		b, err := os.ReadFile(in.Path)
		if err != nil {
			return fmt.Errorf("input %s: %w", in.Name, err)
		}
		total += int64(len(b))
		entries = append(entries, guestio.Entry{Name: "in/" + in.Name, Mode: 0o644, Data: b})
	}
	// Tar overhead: two 512-byte headers per entry at most, plus padding and trailer.
	size := guestio.DriveSizeFor(total + int64(len(entries))*2048 + 16384)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := f.Truncate(size); err != nil {
		f.Close()
		return err
	}
	if _, err := guestio.WriteDriveEntries(f, plan.AttemptID.String(), 0, entries, size, guestio.DefaultLimits()); err != nil {
		f.Close()
		return fmt.Errorf("write input drive: %w", err)
	}
	return f.Close()
}

// ErrStageFailed wraps an error RunAttempt met while staging the attempt's drives, log
// spool or directory, before the runner started: the attempt is FAILED stage_failed
// (PLAN.md D32). ErrCollectFailed wraps an error met reading the output drive back after
// the VM ended: FAILED collect_failed. Any other error is the runner's.
var (
	ErrStageFailed   = errors.New("stage failed")
	ErrCollectFailed = errors.New("collect failed")
)

func stageErr(err error) error { return fmt.Errorf("%w: %w", ErrStageFailed, err) }

// RunAttempt stages, boots, watches and collects one attempt (PLAN.md section 4, steps
// 3–8, without the control plane). ctx cancellation with a *vmm.KillError cause kills the
// VM for that reason. The attempt directory is left in place for the caller to upload
// from and then remove.
func RunAttempt(ctx context.Context, runner vmm.Runner, plan AttemptPlan) (AttemptReport, error) {
	var rep AttemptReport
	// Launchers may change directory: every path they see is absolute.
	for _, p := range []*string{&plan.Dir, &plan.Image.Kernel, &plan.Image.Rootfs} {
		abs, err := filepath.Abs(*p)
		if err != nil {
			return rep, stageErr(err)
		}
		*p = abs
	}
	if err := os.MkdirAll(plan.Dir, 0o700); err != nil {
		return rep, stageErr(err)
	}
	in := filepath.Join(plan.Dir, "input.drive")
	if err := BuildInputDrive(plan, in); err != nil {
		return rep, stageErr(err)
	}
	out := filepath.Join(plan.Dir, "output.drive")
	outSize := guestio.DriveSizeFor(int64(plan.Resources.OutputMiB) << 20)
	f, err := os.OpenFile(out, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return rep, stageErr(err)
	}
	if err := f.Truncate(outSize); err != nil { // sparse: reads as zeros = not committed
		f.Close()
		return rep, stageErr(err)
	}
	if err := f.Close(); err != nil {
		return rep, stageErr(err)
	}
	logCap := int64(plan.Resources.LogMiB) << 20
	if plan.LogCapBytes > 0 {
		logCap = plan.LogCapBytes
	}
	spool, err := NewLogSpool(filepath.Join(plan.Dir, "log"), logCap, plan.LogSegmentSize)
	if err != nil {
		return rep, stageErr(err)
	}
	stopFlush := func() {}
	if plan.OnSegment != nil {
		spool.OnSeal(func(seq int) { plan.OnSegment(seq, spool.SegmentPath(seq)) })
	}
	if plan.LogFlush > 0 {
		tick, stopTick := clockOr(plan.Clock).NewTicker(plan.LogFlush)
		done := make(chan struct{})
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			for {
				select {
				case <-done:
					return
				case <-tick:
					spool.Flush()
				}
			}
		}()
		stopFlush = func() { stopTick(); close(done); <-stopped }
	}
	var console io.Writer = spool
	if plan.Console != nil {
		console = io.MultiWriter(spool, plan.Console)
	}
	res, runErr := runner.Run(ctx, vmm.Spec{
		AttemptID:   plan.AttemptID.String(),
		Kernel:      plan.Image.Kernel,
		Rootfs:      plan.Image.Rootfs,
		BootArgs:    BootArgsFor(plan.Image.BootArgs, plan.Resources),
		InputDrive:  in,
		OutputDrive: out,
		VCPUs:       plan.Resources.VCPUs,
		MemMiB:      plan.Resources.MemMiB,
		Dir:         plan.Dir,
		Console:     console,
		RunTimeout:  plan.RunTimeout,
	})
	stopFlush()
	spool.OnSeal(nil)
	if _, err := spool.Close(); err != nil && runErr == nil {
		runErr = fmt.Errorf("log spool: %w", err)
	}
	rep.LogRecorded, rep.LogDropped, rep.LogSegments = spool.Stats()
	rep.LogTruncated = rep.LogDropped > 0
	rep.Started, rep.Ended, rep.VMMExit = res.Started, res.Ended, res.VMMExit
	if runErr != nil {
		return rep, runErr
	}
	ev := domain.HostVMExited
	switch res.Killed {
	case vmm.KilledStop, vmm.KilledShutdown:
		ev = domain.HostKilledStop
	case vmm.KilledSelfFence:
		ev = domain.HostKilledSelfFence
	case vmm.KilledRunDeadline:
		ev = domain.HostKilledDeadline
	}
	status, code, err := collect(plan, out, outSize, &rep)
	if err != nil {
		return rep, fmt.Errorf("%w: %w", ErrCollectFailed, err)
	}
	rep.Class = domain.Classify(ev, status, int(code))
	return rep, nil
}

// collect verifies the output drive and, if it holds a valid payload, writes it to
// output.tar in the attempt directory.
func collect(plan AttemptPlan, out string, outSize int64, rep *AttemptReport) (domain.DriveStatus, int32, error) {
	f, err := os.Open(out)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	rec, payload, err := guestio.ReadDrive(f, outSize, plan.AttemptID.String(), guestio.DefaultLimits())
	switch {
	case errors.Is(err, guestio.ErrNotCommitted):
		return domain.DriveNotCommitted, 0, nil
	case err != nil:
		rep.DriveErr = err.Error()
		return domain.DriveInvalid, 0, nil
	}
	rep.Record = &rec
	code := rec.ExitCode
	rep.ExitCode = &code
	if rec.Invalid() {
		// The guest refused /work/out (a link or special file): PLAN.md D32, row 5.
		rep.DriveErr = "the guest committed an invalid record: /work/out held a link, a special file or a tree past the limits"
		return domain.DriveInvalid, code, nil
	}
	if rec.Overflow() {
		return domain.DriveOverflow, code, nil
	}
	p := filepath.Join(plan.Dir, "output.tar")
	if err := os.WriteFile(p, payload, 0o600); err != nil {
		return 0, 0, err
	}
	rep.OutputPath = p
	rep.OutputDigest = domain.DigestFromSum(sha256.Sum256(payload))
	rep.OutputLen = int64(len(payload))
	rep.Entries = rec.EntryCount
	return domain.DriveValid, code, nil
}

// ReadOutputTar reads a verified output.tar into a map of regular files (path → content).
// An empty path means no output.
func ReadOutputTar(path string) (map[string]string, error) {
	out := map[string]string{}
	if path == "" {
		return out, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(tr, 64<<20))
		if err != nil {
			return nil, err
		}
		out[strings.TrimPrefix(h.Name, "./")] = string(b)
	}
}
