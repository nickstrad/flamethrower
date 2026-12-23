// Story: the jail layout puts every file a jailed Firecracker opens inside its chroot.
//
// What these tests prove: prepareJail builds the chroot at
// <attempt dir>/jail/<firecracker binary name>/<attempt id>/root, as the jailer derives it;
// the drives and the log are hard links (same inode) chowned to the jail ids, so the
// runner reads the output drive back at its own path after the chroot is removed; a
// world-readable rootfs is linked and left root-owned; a kernel the jail user could not
// read is copied privately; cleanup removes the chroot and nothing else. The jailer
// command line drops to the configured ids and never disables seccomp.
// How they probe: real files in a temp dir, as root (chown needs it); no VM is booted.
// What they do not prove: that the jailer accepts the layout (the jailed runner contract
// in internal/vmm/runnertest does, with FLAME_TEST_KVM=1).
package firecracker

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/nickstrad/flamethrower/internal/vmm"
)

func inode(t *testing.T, p string) (uint64, uint32, os.FileMode) {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	sys := st.Sys().(*syscall.Stat_t)
	return sys.Ino, sys.Uid, st.Mode().Perm()
}

func TestPrepareJailLayout(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to chown into the jail")
	}
	d := t.TempDir()
	write := func(name, body string, mode os.FileMode) string {
		p := filepath.Join(d, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// The jailer names the chroot after the exec file's real name, through symlinks.
	fc := write("firecracker-v1", "#!", 0o755)
	link := filepath.Join(d, "fc-link")
	if err := os.Symlink(fc, link); err != nil {
		t.Fatal(err)
	}
	attempt := filepath.Join(d, "attempt")
	if err := os.Mkdir(attempt, 0o700); err != nil {
		t.Fatal(err)
	}
	spec := vmm.Spec{
		AttemptID:   "0123456789abcdef0123456789abcdef",
		Kernel:      write("vmlinux", "kernel-bytes", 0o600), // not world-readable: copied
		Rootfs:      write("rootfs.ext4", "rootfs-bytes", 0o644),
		InputDrive:  write("attempt/input.drive", "in", 0o600),
		OutputDrive: write("attempt/output.drive", "out", 0o600),
		Dir:         attempt,
	}
	logPath := write("attempt/firecracker.log", "", 0o600)
	p, err := prepareJail(link, Jail{Binary: "/bin/true"}, spec, logPath)
	if err != nil {
		t.Fatal(err)
	}
	wantRoot := filepath.Join(attempt, "jail", "firecracker-v1", spec.AttemptID, "root")
	if p.root != wantRoot {
		t.Fatalf("chroot %s, want %s", p.root, wantRoot)
	}
	// Owned, linked files: same inode as the original, owner DefaultJailID (64000).
	for in, orig := range map[string]string{p.input: spec.InputDrive, p.output: spec.OutputDrive, p.log: logPath} {
		ino, uid, _ := inode(t, p.HostPath(in))
		oino, _, _ := inode(t, orig)
		if ino != oino || uid != DefaultJailID {
			t.Fatalf("%s: inode %d uid %d, want inode %d (link to %s) uid %d", in, ino, uid, oino, orig, DefaultJailID)
		}
	}
	// The shared rootfs: linked, still root-owned.
	if ino, uid, _ := inode(t, p.HostPath(p.rootfs)); uid != 0 {
		t.Fatalf("rootfs in jail owned by %d, want 0", uid)
	} else if oino, _, _ := inode(t, spec.Rootfs); ino != oino {
		t.Fatalf("rootfs copied (inode %d), want a link to %d", ino, oino)
	}
	// The unreadable kernel: a private copy, mode 0400, owned by the jail user.
	kino, kuid, kmode := inode(t, p.HostPath(p.kernel))
	if oino, _, _ := inode(t, spec.Kernel); kino == oino || kuid != DefaultJailID || kmode != 0o400 {
		t.Fatalf("kernel in jail: inode %d (orig %d) uid %d mode %o, want a copy owned by %d mode 400", kino, oino, kuid, kmode, DefaultJailID)
	}
	if b, _ := os.ReadFile(p.HostPath(p.kernel)); string(b) != "kernel-bytes" {
		t.Fatalf("kernel copy holds %q", b)
	}
	if _, uid, mode := inode(t, p.HostPath("/run")); uid != DefaultJailID || mode != 0o700 {
		t.Fatalf("/run uid %d mode %o, want %d 700", uid, mode, DefaultJailID)
	}

	// Command line: hand-written expectation, for a jail configured with ids 7/8.
	p.uid, p.gid = 7, 8
	cmd := p.command(Jail{Binary: "/opt/j/jailer"}, link, spec.AttemptID, "--no-api", "--config-file", "/vm.json")
	want := []string{"/opt/j/jailer", "--id", spec.AttemptID, "--exec-file", link, "--uid", "7", "--gid", "8",
		"--chroot-base-dir", filepath.Join(attempt, "jail"), "--cgroup-version", "2", "--", "--no-api", "--config-file", "/vm.json"}
	if !slices.Equal(cmd.Args, want) {
		t.Fatalf("jailer args\n got %q\nwant %q", cmd.Args, want)
	}
	if slices.Contains(cmd.Args, "--no-seccomp") || slices.Contains(cmd.Args, "--daemonize") {
		t.Fatalf("jailer args disable seccomp or daemonize: %q", cmd.Args)
	}

	// Cleanup removes the chroot; the attempt's own files survive with their contents.
	if err := os.WriteFile(p.HostPath(p.output), []byte("written-by-vm"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(attempt, "jail")); !os.IsNotExist(err) {
		t.Fatalf("chroot still present: %v", err)
	}
	if b, _ := os.ReadFile(spec.OutputDrive); string(b) != "written-by-vm" {
		t.Fatalf("output drive after cleanup holds %q", b)
	}
	for _, f := range []string{spec.Kernel, spec.Rootfs, spec.InputDrive, logPath} {
		if _, err := os.Stat(f); err != nil {
			t.Fatalf("cleanup removed %s: %v", f, err)
		}
	}
}

func TestPrepareJailRejectsBadID(t *testing.T) {
	_, err := prepareJail("/bin/true", Jail{Binary: "/bin/true"}, vmm.Spec{AttemptID: "../escape", Dir: t.TempDir()}, "")
	if err == nil {
		t.Fatal("prepareJail accepted attempt id ../escape")
	}
}

func TestJailIDs(t *testing.T) {
	for _, c := range []struct {
		j        Jail
		uid, gid int
	}{
		{Jail{}, 64000, 64000},
		{Jail{UID: 1234}, 1234, 64000},
		{Jail{UID: 5, GID: 6}, 5, 6},
	} {
		if u, g := c.j.IDs(); u != c.uid || g != c.gid {
			t.Fatalf("%+v ids = %d/%d, want %d/%d", c.j, u, g, c.uid, c.gid)
		}
	}
}
