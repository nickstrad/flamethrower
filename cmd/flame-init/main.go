// Command flame-init is PID 1 inside a Flamethrower guest (PLAN.md section 4, steps 5–6).
//
// It mounts /proc, /sys, /dev and a tmpfs of flame.scratch_mib at /work; verifies the
// input drive (/dev/vdb) against flame.attempt and unpacks it into /work; reads the job
// descriptor /work/.flame/job.json; runs the command with output on /dev/console, reaping
// every child as PID 1; when the command exits, kills whatever remains; packs /work/out
// onto the output drive (/dev/vdc), payload first and commit record last, each flushed;
// then powers off. If anything fails before the command runs it powers off without
// committing, which the host classifies as guest_crashed. If /work/out holds a link or
// special file (or breaks a tar limit) it commits a record with the invalid flag and no
// payload, which the host classifies as output_invalid (PLAN.md D32).
//
// `flame-init --version` prints its version, commit and protocol number (PLAN.md D38)
// and exits; it is the one invocation that need not be PID 1.
//
// Imports: the standard library, golang.org/x/sys, internal/guestio and internal/version
// only (enforced by agent_work/scripts/check-imports.sh).
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/nickstrad/flamethrower/internal/guestio"
	"github.com/nickstrad/flamethrower/internal/version"
)

const (
	inputDev  = "/dev/vdb"
	outputDev = "/dev/vdc"
	work      = "/work"
)

// jobFile is the guest contract (init_contract 1): written by the host into the input
// payload as .flame/job.json; removed before the command runs.
type jobFile struct {
	Command []string          `json:"command"`
	Env     map[string]string `json:"env"`
}

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "-version") {
		fmt.Println(version.Line("flame-init"))
		return
	}
	if os.Getpid() != 1 {
		fmt.Fprintln(os.Stderr, "flame-init: must run as PID 1")
		os.Exit(2)
	}
	if err := run(); err != nil {
		console(fmt.Sprintf("flame-init: %v", err))
	}
	unix.Sync()
	poweroff()
}

func console(msg string) {
	if f, err := os.OpenFile("/dev/console", os.O_WRONLY, 0); err == nil {
		fmt.Fprintln(f, msg)
		_ = f.Close()
	}
}

func poweroff() {
	for {
		// With reboot=k on the kernel command line, Firecracker exits when the guest reboots.
		_ = unix.Reboot(unix.LINUX_REBOOT_CMD_RESTART)
	}
}

func cmdline() (map[string]string, error) {
	b, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, f := range strings.Fields(string(b)) {
		if k, v, ok := strings.Cut(f, "="); ok && strings.HasPrefix(k, "flame.") {
			m[k] = v
		}
	}
	return m, nil
}

func mounts(scratchMiB int) error {
	for _, m := range []struct{ src, dst, fs, data string }{
		{"proc", "/proc", "proc", ""},
		{"sysfs", "/sys", "sysfs", ""},
		{"devtmpfs", "/dev", "devtmpfs", ""},
		{"work", work, "tmpfs", fmt.Sprintf("size=%dm,mode=0755", scratchMiB)},
	} {
		if err := unix.Mount(m.src, m.dst, m.fs, 0, m.data); err != nil && !errors.Is(err, unix.EBUSY) {
			return fmt.Errorf("mount %s: %w", m.dst, err)
		}
	}
	return nil
}

func deviceSize(f *os.File) (int64, error) {
	n, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, err
	}
	_, err = f.Seek(0, io.SeekStart)
	return n, err
}

func run() error {
	// /dev/console may not exist until devtmpfs is mounted; mount first.
	if err := unix.Mount("proc", "/proc", "proc", 0, ""); err != nil && !errors.Is(err, unix.EBUSY) {
		return fmt.Errorf("mount /proc: %w", err)
	}
	args, err := cmdline()
	if err != nil {
		return err
	}
	attempt := args["flame.attempt"]
	scratch, err := strconv.Atoi(args["flame.scratch_mib"])
	if err != nil || scratch < 1 {
		return fmt.Errorf("flame.scratch_mib missing or invalid: %q", args["flame.scratch_mib"])
	}
	if err := mounts(scratch); err != nil {
		return err
	}
	lim := guestio.DefaultLimits()

	in, err := os.Open(inputDev)
	if err != nil {
		return fmt.Errorf("open input drive: %w", err)
	}
	size, err := deviceSize(in)
	if err != nil {
		return fmt.Errorf("input drive size: %w", err)
	}
	inRec, payload, err := guestio.ReadDrive(in, size, attempt, lim)
	if err != nil {
		return fmt.Errorf("input drive: %w", err)
	}
	if inRec.Flags != 0 {
		return fmt.Errorf("input drive: record carries flags %#x; an input has a payload", inRec.Flags)
	}
	_ = in.Close()
	if err := guestio.ExtractTar(payload, inRec.EntryCount, work, lim); err != nil {
		return fmt.Errorf("unpack input: %w", err)
	}
	jb, err := os.ReadFile(work + "/.flame/job.json")
	if err != nil {
		return fmt.Errorf("job descriptor: %w", err)
	}
	var job jobFile
	if err := json.Unmarshal(jb, &job); err != nil || len(job.Command) == 0 {
		return fmt.Errorf("job descriptor invalid: %v", err)
	}
	if err := os.RemoveAll(work + "/.flame"); err != nil {
		return err
	}
	for _, d := range []string{work + "/in", work + "/out", work + "/tmp"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}

	code := runCommand(job)

	// Kill whatever the command left behind, then reap everything.
	_ = unix.Kill(-1, unix.SIGKILL)
	reapAll()

	out, err := os.OpenFile(outputDev, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open output drive: %w", err)
	}
	osize, err := deviceSize(out)
	if err != nil {
		return fmt.Errorf("output drive size: %w", err)
	}
	if _, err := guestio.WriteDrive(out, attempt, int32(code), work+"/out", osize, lim); errors.Is(err, guestio.ErrOutputRejected) {
		// Committed with the invalid flag: say why on the console, where the user reads it.
		console(fmt.Sprintf("flame-init: /work/out not published: %v", err))
	} else if err != nil {
		return fmt.Errorf("commit output: %w", err)
	}
	return out.Close()
}

func runCommand(job jobFile) int {
	con, err := os.OpenFile("/dev/console", os.O_WRONLY, 0)
	if err != nil {
		return 126
	}
	defer con.Close()
	env := []string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"HOME=" + work, "TMPDIR=" + work + "/tmp",
	}
	for k, v := range job.Env {
		env = append(env, k+"="+v)
	}
	path := job.Command[0]
	if !strings.Contains(path, "/") {
		for _, dir := range []string{"/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
			if st, err := os.Stat(dir + "/" + path); err == nil && !st.IsDir() {
				path = dir + "/" + path
				break
			}
		}
	}
	devnull, _ := os.Open("/dev/null")
	p, err := os.StartProcess(path, job.Command, &os.ProcAttr{
		Dir:   work,
		Env:   env,
		Files: []*os.File{devnull, con, con},
		Sys:   &syscall.SysProcAttr{Setsid: true},
	})
	if err != nil {
		fmt.Fprintf(con, "flame-init: start %s: %v\n", job.Command[0], err)
		return 127
	}
	// PID 1 reaps every child; the command's own status is the one we keep.
	for {
		var ws unix.WaitStatus
		pid, err := unix.Wait4(-1, &ws, 0, nil)
		if err != nil {
			if errors.Is(err, unix.EINTR) {
				continue
			}
			return 126
		}
		if pid == p.Pid {
			switch {
			case ws.Exited():
				return ws.ExitStatus()
			case ws.Signaled():
				return 128 + int(ws.Signal())
			}
			return 126
		}
	}
}

func reapAll() {
	for {
		var ws unix.WaitStatus
		_, err := unix.Wait4(-1, &ws, 0, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return
		}
	}
}
