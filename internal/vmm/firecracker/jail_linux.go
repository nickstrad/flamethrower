package firecracker

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"

	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/cgroup"
	"github.com/nickstrad/flamethrower/internal/vmm/slots"
)

// Jail runs Firecracker under the jailer (PLAN.md slice 8, D16): a chroot under the
// attempt's own directory, a new mount namespace, privileges dropped to UID/GID, and
// Firecracker's default seccomp filter (never --no-seccomp). Binary "" means off.
type Jail struct {
	Binary string // e.g. /opt/lab-firecracker/bin/jailer; "" = no jailer
	UID    int    // 0 = DefaultJailID
	GID    int    // 0 = DefaultJailID
}

// DefaultJailID is the uid and gid a jailed VMM runs as when none is configured: an
// unused id with no passwd entry. No system user is created for it.
const DefaultJailID = 64000

// Enabled reports whether the jailer is configured.
func (j Jail) Enabled() bool { return j.Binary != "" }

// IDs is the uid and gid the jailed VMM runs as, defaults applied.
func (j Jail) IDs() (int, int) {
	uid, gid := j.UID, j.GID
	if uid == 0 {
		uid = DefaultJailID
	}
	if gid == 0 {
		gid = DefaultJailID
	}
	return uid, gid
}

func (j Jail) validate() error {
	if !j.Enabled() {
		return nil
	}
	if _, err := os.Stat(j.Binary); err != nil {
		return fmt.Errorf("firecracker: jailer: %w", err)
	}
	if j.UID < 0 || j.GID < 0 {
		return fmt.Errorf("firecracker: jailer: bad uid/gid %d/%d", j.UID, j.GID)
	}
	return nil
}

// jailIDPattern is what the jailer accepts as --id: alphanumerics and hyphens, ≤64.
var jailIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// jailed is one attempt's prepared chroot. Paths named in* are what Firecracker sees
// inside the chroot; host paths are under root.
type jailed struct {
	base   string // --chroot-base-dir: <spec.Dir>/jail; removed after the attempt
	root   string // <base>/<exec name>/<id>/root, the chroot
	uid    int
	gid    int
	kernel string
	rootfs string
	input  string
	output string
	log    string
	conf   string // config-file launcher only
	sock   string // SDK launcher only
}

// HostPath maps an in-chroot path to its host path.
func (p *jailed) HostPath(in string) string { return filepath.Join(p.root, in) }

// prepareJail lays out the chroot for spec. The writable files (input and output drives,
// the log) are hard links to the attempt directory's own files, chowned to the jail ids,
// so the runner reads the output drive back at spec.OutputDrive after the chroot is gone.
// The kernel and the shared rootfs are hard-linked when the jail ids can read them (as
// owner, group or other; the agent's blob cache makes its entries 0440 to the jail's
// group, PLAN.md D36) on the same filesystem, and copied otherwise; they are never
// chowned (the rootfs is shared between VMs and stays root-owned, so a jailed VMM cannot
// write it even by accident).
func prepareJail(fcBinary string, j Jail, spec vmm.Spec, logPath string) (*jailed, error) {
	if !jailIDPattern.MatchString(spec.AttemptID) {
		return nil, fmt.Errorf("firecracker: jailer: attempt id %q is not a valid jail id", spec.AttemptID)
	}
	real, err := filepath.EvalSymlinks(fcBinary)
	if err != nil {
		return nil, fmt.Errorf("firecracker: jailer: %w", err)
	}
	uid, gid := j.IDs()
	p := &jailed{base: filepath.Join(spec.Dir, "jail"), uid: uid, gid: gid}
	p.root = filepath.Join(p.base, filepath.Base(real), spec.AttemptID, "root")
	if err := os.MkdirAll(p.root, 0o755); err != nil {
		return nil, fmt.Errorf("firecracker: jailer: %w", err)
	}
	// Directories above root need no access for the jail user: the jailer pivots into
	// root before dropping privileges.
	type entry struct {
		src, in string
		owned   bool // chown to the jail ids (the VMM reads or writes it)
	}
	entries := []entry{
		{spec.Kernel, "/vmlinux", false},
		{spec.Rootfs, "/rootfs.ext4", false},
		{spec.InputDrive, "/input.drive", true},
		{spec.OutputDrive, "/output.drive", true},
		{logPath, "/firecracker.log", true},
	}
	for _, e := range entries {
		dst := p.HostPath(e.in)
		if e.owned {
			if err := os.Link(e.src, dst); err != nil {
				return p, fmt.Errorf("firecracker: jailer: link %s: %w", e.src, err)
			}
			if err := os.Chown(dst, uid, gid); err != nil {
				return p, fmt.Errorf("firecracker: jailer: chown %s: %w", dst, err)
			}
			continue
		}
		if err := linkOrCopyReadable(e.src, dst, uid, gid); err != nil {
			return p, err
		}
	}
	p.kernel, p.rootfs, p.input, p.output, p.log = "/vmlinux", "/rootfs.ext4", "/input.drive", "/output.drive", "/firecracker.log"
	run := p.HostPath("/run")
	if err := os.Mkdir(run, 0o700); err != nil {
		return p, fmt.Errorf("firecracker: jailer: %w", err)
	}
	if err := os.Chown(run, uid, gid); err != nil {
		return p, fmt.Errorf("firecracker: jailer: %w", err)
	}
	p.sock = "/run/fc.sock"
	return p, nil
}

// readableBy reports whether a process with exactly uid and gid (the jailed VMM has no
// supplementary groups and no capabilities) may open fi for reading. Only the file's own
// bits matter: inside the chroot the link is reached through directories the jail owns.
func readableBy(fi os.FileInfo, uid, gid int) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	perm := fi.Mode().Perm()
	switch {
	case int(st.Uid) == uid:
		return perm&0o400 != 0
	case int(st.Gid) == gid:
		return perm&0o040 != 0
	default:
		return perm&0o004 != 0
	}
}

// linkOrCopyReadable puts src at dst for a reader running as uid/gid: a hard link if that
// reader can read the file and it is on the same filesystem, else a private copy owned by
// uid.
func linkOrCopyReadable(src, dst string, uid, gid int) error {
	st, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("firecracker: jailer: %w", err)
	}
	if readableBy(st, uid, gid) {
		if err := os.Link(src, dst); err == nil {
			return nil
		} else if !errors.Is(err, syscall.EXDEV) && !errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("firecracker: jailer: link %s: %w", src, err)
		}
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("firecracker: jailer: %w", err)
	}
	defer in.Close() //nolint:errcheck // read-only
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o400)
	if err != nil {
		return fmt.Errorf("firecracker: jailer: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return fmt.Errorf("firecracker: jailer: copy %s: %w", src, err)
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chown(dst, uid, gid)
}

// cleanup removes the chroot. The attempt directory's own files (drives, log) survive:
// the chroot held only extra links to them.
func (p *jailed) cleanup() error {
	if p == nil {
		return nil
	}
	return os.RemoveAll(p.base)
}

// command builds the jailer invocation for fcArgs. The jailer is not daemonized and gets
// no new PID namespace, so it execs Firecracker in place: the PID the runner started,
// born in the attempt cgroup, is the VMM. No --cgroup or --parent-cgroup is passed, so
// the jailer leaves the process in the cgroup it was born in.
func (p *jailed) command(j Jail, fcBinary, id string, fcArgs ...string) *exec.Cmd {
	args := []string{
		"--id", id,
		"--exec-file", fcBinary,
		"--uid", strconv.Itoa(p.uid),
		"--gid", strconv.Itoa(p.gid),
		"--chroot-base-dir", p.base,
		"--cgroup-version", "2",
		"--",
	}
	return exec.Command(j.Binary, append(args, fcArgs...)...)
}

// watchdog keeps the parent-death guarantee for a jailed VMM. The jailer drops
// privileges with setresuid, and Linux clears a process's parent-death signal when its
// credentials change, so Pdeathsig cannot reach a jailed Firecracker. Instead a tiny
// root shell is born in the attempt cgroup holding the read end of a pipe whose only
// write end the runner keeps (close-on-exec, so no other child inherits it). When the
// runner's process dies for any reason the pipe reaches EOF and the shell writes
// cgroup.kill, killing the VMM and itself. On the normal path the runner's cgroup
// removal kills the shell. The shell also holds the VM slot lock: the jailer closes
// every inherited descriptor above 2, so the VMM cannot.
type watchdog struct {
	cmd *exec.Cmd
	w   *os.File
}

func startWatchdog(grp *cgroup.Group, slot *slots.Slot) (*watchdog, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	kill := filepath.Join(grp.Path, "cgroup.kill")
	cmd := exec.Command("/bin/sh", "-c", `read -r _; echo 1 > "$0"`, kill)
	cmd.Stdin = r
	if slot != nil {
		cmd.ExtraFiles = []*os.File{slot.File}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: grp.FD(), Setsid: true}
	if err := cmd.Start(); err != nil {
		r.Close()
		w.Close()
		return nil, fmt.Errorf("firecracker: jailer watchdog: %w", err)
	}
	r.Close()
	return &watchdog{cmd: cmd, w: w}, nil
}

// stop reaps the shell after the cgroup kill; closing the pipe also ends it if it is
// somehow still alive.
func (d *watchdog) stop() {
	if d == nil {
		return
	}
	d.w.Close()
	_ = d.cmd.Wait()
}
