// Story: a jailed attempt links its kernel and rootfs from the agent's cache instead of
// copying about 110 MB into every chroot.
//
// What these tests prove (PLAN.md D36): a kernel and rootfs laid out as the agent's blob
// cache keeps them when the jailer is on (mode 0440, owner root, group the jail's gid, in
// a 0700 directory) are hard-linked into the chroot: same inode, still root-owned and
// 0440, so the jailed VMM can read them and cannot write them. Laid out as a private
// cache entry (mode 0600, the agent's own group: the cache before D36, and the cache of
// an agent with --jailer=off) they are still copied. The measurement logs, for each
// layout, the bytes this process wrote to storage (/proc/self/io write_bytes) and the time
// prepareJail took, and holds the linked layout to under 1 MiB written.
// How they probe: real files of the image's size (40 MiB kernel, 64 MiB rootfs, non-zero
// data) in a temp dir on the same filesystem as the attempt directory, as root; no VM is
// booted.
// What they do not prove: that a jailed Firecracker boots from the links (the jailed
// runner contract with FLAME_TEST_KVM=1, and demo-s8 through real agents); readableBy's
// three classes are pinned by TestReadableBy.
package firecracker

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/vmm"
)

// writeBytes is this process's write_bytes from /proc/self/io: bytes it caused to be
// sent to storage, counted when the pages are dirtied.
func writeBytes(t *testing.T) int64 {
	t.Helper()
	b, err := os.ReadFile("/proc/self/io")
	if err != nil {
		t.Skipf("no /proc/self/io: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "write_bytes: "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
	}
	t.Skip("no write_bytes in /proc/self/io")
	return 0
}

func TestJailStagingLinksCacheEntries(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to chown into the jail")
	}
	const kernelMiB, rootfsMiB = 40, 64
	d := t.TempDir()
	cache := filepath.Join(d, "cache")
	if err := os.Mkdir(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	mk := func(name string, mib int) string {
		p := filepath.Join(cache, name)
		block := bytes.Repeat([]byte(name+"-0123456789abcdef"), 4096)[:1<<16]
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < mib*16; i++ {
			if _, err := f.Write(block); err != nil {
				t.Fatal(err)
			}
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}
	kernel, rootfs := mk("vmlinux", kernelMiB), mk("rootfs", rootfsMiB)
	total := int64(kernelMiB+rootfsMiB) << 20

	stage := func(name string, mode os.FileMode, gid int) (linked bool, wrote int64, took time.Duration) {
		t.Helper()
		for _, p := range []string{kernel, rootfs} {
			if err := os.Chown(p, 0, gid); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, mode); err != nil {
				t.Fatal(err)
			}
		}
		attempt := filepath.Join(d, name)
		if err := os.Mkdir(attempt, 0o700); err != nil {
			t.Fatal(err)
		}
		spec := vmm.Spec{AttemptID: "0123456789abcdef0123456789abcdef", Kernel: kernel, Rootfs: rootfs, Dir: attempt,
			InputDrive: filepath.Join(attempt, "input.drive"), OutputDrive: filepath.Join(attempt, "output.drive")}
		logPath := filepath.Join(attempt, "firecracker.log")
		for _, p := range []string{spec.InputDrive, spec.OutputDrive, logPath} {
			if err := os.WriteFile(p, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		before, start := writeBytes(t), time.Now()
		p, err := prepareJail("/bin/true", Jail{Binary: "/bin/true"}, spec, logPath)
		took = time.Since(start)
		// Flush what was dirtied so write_bytes is settled before it is read.
		syscall.Sync()
		wrote = writeBytes(t) - before
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := p.cleanup(); err != nil {
				t.Fatal(err)
			}
		}()
		linked = true
		for in, orig := range map[string]string{p.kernel: kernel, p.rootfs: rootfs} {
			ino, uid, mode := inode(t, p.HostPath(in))
			oino, _, omode := inode(t, orig)
			if ino != oino {
				linked = false
				continue
			}
			if uid != 0 || mode != omode {
				t.Fatalf("%s: linked but uid %d mode %o, want root and the entry's own mode %o", in, uid, mode, omode)
			}
		}
		t.Logf("MEASURE jail staging, %s (mode %o, gid %d): linked=%v, wrote %d bytes (%.1f MiB) in %s; image %d MiB",
			name, mode, gid, linked, wrote, float64(wrote)/(1<<20), took.Round(time.Millisecond), total>>20)
		return linked, wrote, took
	}

	// Before D36 (and with --jailer=off): a private entry is copied, about the image's size.
	if linked, wrote, _ := stage("private-entry", 0o600, 0); linked || wrote < total*9/10 {
		t.Fatalf("private entry: linked=%v wrote %d bytes; want a copy of about %d bytes (the control for this measurement)", linked, wrote, total)
	}
	// D36: an entry shared read-only with the jail's group is linked; nothing is copied.
	if linked, wrote, _ := stage("shared-entry", 0o440, DefaultJailID); !linked || wrote > 1<<20 {
		t.Fatalf("shared cache entry: linked=%v wrote %d bytes; want hard links and under 1 MiB written", linked, wrote)
	}
}

func TestReadableBy(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to chown")
	}
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	const uid, gid = 64000, 64001
	for _, c := range []struct {
		owner, group int
		mode         os.FileMode
		want         bool
	}{
		{0, 0, 0o600, false},
		{0, 0, 0o644, true},         // other
		{0, gid, 0o440, true},       // group
		{0, gid, 0o404, false},      // in the group class: other's bit does not apply
		{uid, 0, 0o400, true},       // owner
		{uid, gid, 0o040, false},    // in the owner class: the group bit does not apply
		{0, gid + 1, 0o440, false},  // another group
		{uid + 1, gid, 0o440, true}, // group, another owner
		{0, 0, 0o000, false},
		{0, 0, 0o222 | 0o004, true}, // other may read
		{uid, gid, 0o200 | 0o044, false},
	} {
		if err := os.Chown(p, c.owner, c.group); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, c.mode); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := readableBy(fi, uid, gid); got != c.want {
			t.Errorf("owner %d group %d mode %o: readableBy(%d, %d) = %v, want %v", c.owner, c.group, c.mode, uid, gid, got, c.want)
		}
	}
}
