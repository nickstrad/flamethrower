package imagebuild

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// Tools names the e2fsprogs binaries the build runs. Empty fields are looked up on
// PATH and in /sbin and /usr/sbin.
type Tools struct {
	Mkfs    string // mkfs.ext4 (or mke2fs), 1.43 or later for -d
	Debugfs string
}

func lookTool(name, given string) (string, error) {
	if given != "" {
		return given, nil
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, d := range []string{"/usr/sbin", "/sbin"} {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p, nil
		}
	}
	return "", fmt.Errorf("imagebuild: %s not found (install e2fsprogs)", name)
}

// Resolve fills in the tool paths.
func (t Tools) Resolve() (Tools, error) {
	var err error
	if t.Mkfs, err = lookTool("mkfs.ext4", t.Mkfs); err != nil {
		return t, err
	}
	if t.Debugfs, err = lookTool("debugfs", t.Debugfs); err != nil {
		return t, err
	}
	return t, nil
}

func run(ctx context.Context, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	err := cmd.Run()
	return out.String(), errb.String(), err
}

// trimTail keeps the last 2 KiB of a tool's output for an error message.
func trimTail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 2048 {
		s = "…" + s[len(s)-2048:]
	}
	return s
}

// Mkfs creates an ext4 image of size bytes at image from the staged tree dir, with
// inodes inodes, without mounting anything: `mkfs.ext4 -d`. The filesystem has no
// journal and no resize inode: the guest mounts it read-only.
func Mkfs(ctx context.Context, t Tools, dir, image string, size int64, inodes int) error {
	f, err := os.OpenFile(image, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if err := f.Truncate(size); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_, stderr, err := run(ctx, t.Mkfs, "-q", "-F", "-t", "ext4", "-L", "flameroot", "-b", strconv.Itoa(BlockSize),
		"-I", strconv.Itoa(InodeSize), "-N", strconv.Itoa(inodes), "-m", "0",
		"-O", "^has_journal,^resize_inode", "-E", "root_owner=0:0", "-d", dir, image)
	if err != nil {
		return fmt.Errorf("mkfs.ext4 (%d bytes, %d inodes): %v: %s", size, inodes, err, trimTail(stderr))
	}
	return nil
}

// debugfsQuote quotes a path for a debugfs command line (its parser doubles a quote
// inside a quoted string).
func debugfsQuote(p string) string {
	return `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
}

// debugfsBanner is the version line debugfs always prints on stderr.
var debugfsBanner = regexp.MustCompile(`^debugfs [0-9.]+ \(.*\)$`)

func debugfsErrors(stderr string) string {
	var bad []string
	for _, l := range strings.Split(stderr, "\n") {
		if l = strings.TrimSpace(l); l != "" && !debugfsBanner.MatchString(l) {
			bad = append(bad, l)
		}
	}
	return strings.Join(bad, "\n")
}

// FixOwnership writes the owner and mode bits meta asks for into the image, for every
// staged path whose own lstat (what mkfs copied) differs. It returns how many inodes it
// changed. The staging files are never chowned, so no step needs root.
func FixOwnership(ctx context.Context, t Tools, dir, image string, meta map[string]Meta) (int, error) {
	names := make([]string, 0, len(meta))
	for k := range meta {
		names = append(names, k)
	}
	sort.Strings(names)
	var script strings.Builder
	n := 0
	for _, name := range names {
		want := meta[name]
		fi, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			continue // removed by a later layer or never staged
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			continue
		}
		p := debugfsQuote("/" + name)
		changed := false
		if name == "" {
			// root_owner=0:0 sets the root's owner; its mode is the staging dir's.
			st.Uid, st.Gid = 0, 0
		}
		if int(st.Uid) != want.UID {
			fmt.Fprintf(&script, "sif %s uid %d\n", p, want.UID)
			changed = true
		}
		if int(st.Gid) != want.GID {
			fmt.Fprintf(&script, "sif %s gid %d\n", p, want.GID)
			changed = true
		}
		if mode := uint32(st.Mode); fi.Mode()&fs.ModeSymlink == 0 && mode&0o7777 != want.Mode {
			fmt.Fprintf(&script, "sif %s mode 0%o\n", p, mode&^0o7777|want.Mode)
			changed = true
		}
		if changed {
			n++
		}
	}
	if n == 0 {
		return 0, nil
	}
	sf, err := os.CreateTemp(filepath.Dir(image), "debugfs-*.cmd")
	if err != nil {
		return 0, err
	}
	defer os.Remove(sf.Name())
	if _, err := sf.WriteString(script.String()); err != nil {
		sf.Close()
		return 0, err
	}
	if err := sf.Close(); err != nil {
		return 0, err
	}
	_, stderr, err := run(ctx, t.Debugfs, "-w", "-f", sf.Name(), image)
	if err != nil {
		return 0, fmt.Errorf("debugfs: %v: %s", err, trimTail(stderr))
	}
	if bad := debugfsErrors(stderr); bad != "" {
		return 0, fmt.Errorf("debugfs: %s", trimTail(bad))
	}
	return n, nil
}

// Stat is what the image records for one path, read back with debugfs.
type Stat struct {
	Type string // "regular", "directory", "symlink", ...
	Mode uint32 // 07777 bits
	UID  int
	GID  int
	Size int64
}

var statRe = regexp.MustCompile(`Type: (\S+)\s+Mode:\s+([0-7]+)`)
var ownRe = regexp.MustCompile(`User:\s+(\d+)\s+Group:\s+(\d+)`)
var sizeRe = regexp.MustCompile(`Size: (\d+)`)

// StatImage reads one path's inode from an image without mounting it. A missing path is
// fs.ErrNotExist. The last component is not followed.
func StatImage(ctx context.Context, t Tools, image, p string) (Stat, error) {
	out, stderr, err := run(ctx, t.Debugfs, "-R", "stat "+debugfsQuote(p), image)
	if err != nil {
		return Stat{}, fmt.Errorf("debugfs stat %s: %v: %s", p, err, trimTail(stderr))
	}
	m := statRe.FindStringSubmatch(out)
	if m == nil {
		if strings.Contains(stderr, "File not found") {
			return Stat{}, fmt.Errorf("%s: %w", p, fs.ErrNotExist)
		}
		return Stat{}, fmt.Errorf("debugfs stat %s: %s", p, trimTail(debugfsErrors(stderr)))
	}
	mode, _ := strconv.ParseUint(m[2], 8, 32)
	s := Stat{Type: m[1], Mode: uint32(mode) & 0o7777}
	if o := ownRe.FindStringSubmatch(out); o != nil {
		s.UID, _ = strconv.Atoi(o[1])
		s.GID, _ = strconv.Atoi(o[2])
	}
	if z := sizeRe.FindStringSubmatch(out); z != nil {
		s.Size, _ = strconv.ParseInt(z[1], 10, 64)
	}
	return s, nil
}

// DumpImage copies one regular file out of an image to dst without mounting it.
func DumpImage(ctx context.Context, t Tools, image, p, dst string) error {
	_, stderr, err := run(ctx, t.Debugfs, "-R", "dump "+debugfsQuote(p)+" "+debugfsQuote(dst), image)
	if err != nil {
		return fmt.Errorf("debugfs dump %s: %v: %s", p, err, trimTail(stderr))
	}
	if bad := debugfsErrors(stderr); bad != "" {
		return fmt.Errorf("debugfs dump %s: %s", p, trimTail(bad))
	}
	return nil
}
