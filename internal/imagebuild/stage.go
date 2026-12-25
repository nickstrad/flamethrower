// Package imagebuild turns a root filesystem (a directory, a tar as `docker export`
// writes it, a `docker save` archive or an OCI image layout) into an ext4 guest image
// with flame-init injected (PLAN.md section 13.4, N4; docs/knowledge/guest-contract.md).
//
// Everything it reads is untrusted. Nothing from the input is ever executed, and no
// step needs root: the tree is unpacked into a staging directory through an os.Root
// (the kernel refuses any path that leaves it), packed with `mkfs.ext4 -d` (no loop
// mount), and the ownership and mode bits the archive asked for are written into the
// image afterwards with `debugfs`, so the staging files never need chown or mknod.
//
// The rules applied to every entry, whatever the input kind:
//
//   - Names are relative, clean and inside the root: an absolute name, a ".." component,
//     a NUL or a control character is refused (ErrRefused). A leading "./" is dropped.
//   - No entry is written through a symbolic link: an entry whose parent directory is a
//     link in the tree is refused (a layer tar never needs one; it is the classic escape).
//   - A symbolic link may point anywhere inside the tree. Its target is resolved the way
//     the guest resolves it (an absolute target from the image root, ".." stopping at
//     the root is NOT allowed): a relative target that climbs above the root is refused.
//   - A hard link must name a regular file already in the tree.
//   - Character and block devices, FIFOs and anything else that is not a file,
//     directory or link are refused, or dropped with a message when DropSpecial is set:
//     an unprivileged build cannot create them and the guest's /dev is devtmpfs.
//   - The same name twice in one archive is refused; a later layer replaces an earlier
//     one's entry (OCI layer semantics, whiteouts honoured).
//   - Limits on entries, name length, total bytes and layers are checked before a byte
//     is written past them (ErrLimit).
package imagebuild

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"syscall"
)

// Error kinds. Every error the package returns for bad input wraps one of them.
var (
	// ErrRefused marks an input entry the rules above refuse.
	ErrRefused = errors.New("refused")
	// ErrLimit marks an input past one of the Limits.
	ErrLimit = errors.New("over limit")
	// ErrFormat marks input that is not a format this package reads.
	ErrFormat = errors.New("unreadable input")
	// ErrContract marks an image that does not meet the guest contract.
	ErrContract = errors.New("guest contract")
)

// Limits bound what an input may unpack to.
type Limits struct {
	MaxEntries    int   // files, directories and links, across all layers
	MaxPathLen    int   // bytes in one name
	MaxTotalBytes int64 // sum of regular file sizes written, across all layers
	MaxLayers     int   // layers in a docker save archive or OCI image
}

// DefaultLimits returns 1,000,000 entries, 4096-byte names, 32 GiB and 256 layers.
func DefaultLimits() Limits {
	return Limits{MaxEntries: 1_000_000, MaxPathLen: 4096, MaxTotalBytes: 32 << 30, MaxLayers: 256}
}

// Meta is what an entry asks the image to record: owner and the mode bits 07777.
type Meta struct {
	UID, GID int
	Mode     uint32
}

// maxNotes bounds the messages kept about dropped entries.
const maxNotes = 50

// Stager unpacks entries into a staging directory under the rules in the package
// comment. It is not safe for concurrent use.
type Stager struct {
	root        *os.Root
	dir         string
	lim         Limits
	dropSpecial bool

	meta    map[string]Meta // rel path -> what the input asked for
	entries int
	total   int64
	layers  int

	layerSeen map[string]bool // names created by the current archive or layer
	inLayer   bool            // whiteouts apply

	notes   []string
	dropped int
}

// NewStager stages into dir, which must exist and be empty.
func NewStager(dir string, lim Limits, dropSpecial bool) (*Stager, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	if len(ents) != 0 {
		return nil, fmt.Errorf("imagebuild: staging directory %s is not empty", dir)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Stager{root: r, dir: dir, lim: lim, dropSpecial: dropSpecial, meta: map[string]Meta{}}, nil
}

// Close releases the staging root. The directory is left for the caller.
func (s *Stager) Close() error { return s.root.Close() }

// Dir is the staging directory.
func (s *Stager) Dir() string { return s.dir }

// Meta returns what the input asked for each staged path (a copy).
func (s *Stager) Meta() map[string]Meta {
	out := make(map[string]Meta, len(s.meta))
	for k, v := range s.meta {
		out[k] = v
	}
	return out
}

// Notes are the messages about dropped entries (at most 50, then a count).
func (s *Stager) Notes() []string {
	out := append([]string(nil), s.notes...)
	if s.dropped > len(s.notes) {
		out = append(out, fmt.Sprintf("... and %d more dropped", s.dropped-len(s.notes)))
	}
	return out
}

// Entries and Bytes are the totals staged so far, across layers.
func (s *Stager) Entries() int { return s.entries }
func (s *Stager) Bytes() int64 { return s.total }
func (s *Stager) Layers() int  { return s.layers }
func refused(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, a...))
}

// CleanName validates an entry name and returns it clean, without a leading "./" or a
// trailing slash. "" means the root itself.
func CleanName(name string, maxLen int) (string, error) {
	n := strings.TrimSuffix(name, "/")
	for strings.HasPrefix(n, "./") {
		n = strings.TrimPrefix(n, "./")
	}
	if n == "." || n == "" {
		return "", nil
	}
	if len(n) > maxLen {
		return "", fmt.Errorf("%w: name of %d bytes exceeds %d", ErrLimit, len(n), maxLen)
	}
	if n[0] == '/' {
		return "", refused("absolute name %q", name)
	}
	for i := 0; i < len(n); i++ {
		if n[i] < 0x20 || n[i] == 0x7f {
			return "", refused("name %q contains a control character", name)
		}
	}
	for _, c := range strings.Split(n, "/") {
		if c == "" || c == "." {
			return "", refused("name %q is not clean", name)
		}
		if c == ".." {
			return "", refused("name %q escapes the root", name)
		}
		if len(c) > 255 {
			return "", fmt.Errorf("%w: name %q has a component longer than 255 bytes (the ext4 limit)", ErrLimit, name)
		}
	}
	return n, nil
}

// LinkConfined reports whether a symbolic link at name with target stays inside the
// tree when resolved lexically from the link's directory. An absolute target is read
// from the image root, as the guest reads it, and is always inside.
func LinkConfined(name, target string) bool {
	if target == "" || strings.IndexByte(target, 0) >= 0 {
		return false
	}
	if strings.HasPrefix(target, "/") {
		return true
	}
	depth := strings.Count(name, "/") // components of the link's directory
	for _, c := range strings.Split(target, "/") {
		switch c {
		case "", ".":
		case "..":
			depth--
			if depth < 0 {
				return false
			}
		default:
			depth++
		}
	}
	return true
}

// checkParents refuses a name whose parent directories include a link or a non-directory.
func (s *Stager) checkParents(name string) error {
	dir := path.Dir(name)
	if dir == "." {
		return nil
	}
	parts := strings.Split(dir, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		fi, err := s.root.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // created below as implied directories
		}
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return refused("%q is written through the link %q", name, p)
		}
		if !fi.IsDir() {
			return refused("%q is under %q, which is not a directory", name, p)
		}
	}
	return nil
}

// mkParents creates missing parent directories of name (mode 0755, root-owned in the
// image unless the archive lists them).
func (s *Stager) mkParents(name string) error {
	dir := path.Dir(name)
	if dir == "." {
		return nil
	}
	parts := strings.Split(dir, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		if _, err := s.root.Lstat(p); err == nil {
			continue
		}
		if err := s.count(p, 0); err != nil {
			return err
		}
		if err := s.root.Mkdir(p, 0o755); err != nil {
			return err
		}
		s.meta[p] = Meta{Mode: 0o755}
	}
	return nil
}

func (s *Stager) count(name string, size int64) error {
	s.entries++
	if s.entries > s.lim.MaxEntries {
		return fmt.Errorf("%w: more than %d entries", ErrLimit, s.lim.MaxEntries)
	}
	if size < 0 {
		return refused("%q has a negative size", name)
	}
	s.total += size
	if s.total > s.lim.MaxTotalBytes {
		return fmt.Errorf("%w: more than %d bytes of files", ErrLimit, s.lim.MaxTotalBytes)
	}
	return nil
}

// remove deletes a staged path and everything under it, with its recorded metadata.
func (s *Stager) remove(name string) error {
	fi, err := s.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.IsDir() {
		pre := name + "/"
		for k := range s.meta {
			if strings.HasPrefix(k, pre) {
				delete(s.meta, k)
			}
		}
	}
	delete(s.meta, name)
	return s.root.RemoveAll(name)
}

// beginLayer starts one archive (layer is true when whiteouts apply).
func (s *Stager) beginLayer(layer bool) error {
	s.layers++
	if s.lim.MaxLayers > 0 && s.layers > s.lim.MaxLayers {
		return fmt.Errorf("%w: more than %d layers", ErrLimit, s.lim.MaxLayers)
	}
	s.layerSeen = map[string]bool{}
	s.inLayer = layer
	return nil
}

const (
	whPrefix = ".wh."
	whOpaque = ".wh..wh..opq"
)

// AddTar stages one tar stream. layer says whether OCI whiteouts apply (a docker save
// or OCI layer) or the stream is a flat root filesystem (docker export, a rootfs tar),
// where a ".wh." name is an ordinary file.
func (s *Stager) AddTar(r io.Reader, layer bool) error {
	if err := s.beginLayer(layer); err != nil {
		return err
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: tar: %v", ErrFormat, err)
		}
		if err := s.addEntry(h, tr); err != nil {
			return err
		}
	}
}

func (s *Stager) addEntry(h *tar.Header, body io.Reader) error {
	switch h.Typeflag {
	case tar.TypeXGlobalHeader:
		return nil
	}
	name, err := CleanName(h.Name, s.lim.MaxPathLen)
	if err != nil {
		return err
	}
	base := path.Base(name)
	if s.inLayer && strings.HasPrefix(base, whPrefix) {
		return s.whiteout(name, base)
	}
	if name == "" {
		if h.Typeflag != tar.TypeDir {
			return refused("the root entry is not a directory")
		}
		s.meta[""] = Meta{UID: h.Uid, GID: h.Gid, Mode: uint32(h.Mode) & 0o7777}
		return nil
	}
	if s.layerSeen[name] {
		return refused("%q appears twice in one archive", name)
	}
	if err := s.checkParents(name); err != nil {
		return err
	}
	m := Meta{UID: h.Uid, GID: h.Gid, Mode: uint32(h.Mode) & 0o7777}
	switch h.Typeflag {
	case tar.TypeDir:
		return s.putDir(name, m)
	case tar.TypeReg, tar.TypeRegA:
		return s.putFile(name, m, h.Size, body)
	case tar.TypeSymlink:
		return s.putSymlink(name, m, h.Linkname)
	case tar.TypeLink:
		target, err := CleanName(h.Linkname, s.lim.MaxPathLen)
		if err != nil {
			return refused("hard link %q: %v", name, err)
		}
		return s.putHardlink(name, target)
	default:
		return s.special(name, typeName(h.Typeflag))
	}
}

func typeName(t byte) string {
	switch t {
	case tar.TypeChar:
		return "character device"
	case tar.TypeBlock:
		return "block device"
	case tar.TypeFifo:
		return "FIFO"
	}
	return fmt.Sprintf("entry of type %q", t)
}

func (s *Stager) special(name, kind string) error {
	if !s.dropSpecial {
		return refused("%q is a %s; images hold files, directories and links only (the guest's /dev is devtmpfs); --drop-special drops such entries", name, kind)
	}
	s.dropped++
	if len(s.notes) < maxNotes {
		s.notes = append(s.notes, fmt.Sprintf("dropped %q: %s", name, kind))
	}
	return nil
}

func (s *Stager) whiteout(name, base string) error {
	dir := path.Dir(name)
	if dir == "." {
		dir = ""
	}
	if base == whOpaque {
		if dir != "" {
			if err := s.checkParents(dir + "/x"); err != nil {
				return err
			}
			fi, err := s.root.Lstat(dir)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if !fi.IsDir() {
				return nil
			}
		}
		return s.removeLower(dir)
	}
	target := strings.TrimPrefix(base, whPrefix)
	if target == "" || target == "." || target == ".." {
		return refused("whiteout %q names nothing", name)
	}
	victim := target
	if dir != "" {
		victim = dir + "/" + target
	}
	if err := s.checkParents(victim); err != nil {
		return err
	}
	return s.remove(victim)
}

// removeLower empties dir of everything earlier layers put there, keeping what this
// layer has already written (an opaque whiteout may follow the layer's own entries).
func (s *Stager) removeLower(dir string) error {
	open := dir
	if open == "" {
		open = "."
	}
	f, err := s.root.Open(open)
	if err != nil {
		return err
	}
	names, err := f.Readdirnames(-1)
	cerr := f.Close()
	if err != nil {
		return err
	}
	if cerr != nil {
		return cerr
	}
	sort.Strings(names)
	for _, n := range names {
		p := n
		if dir != "" {
			p = dir + "/" + n
		}
		if !s.layerSeen[p] {
			if err := s.remove(p); err != nil {
				return err
			}
			continue
		}
		fi, err := s.root.Lstat(p)
		if err != nil {
			return err
		}
		if fi.IsDir() {
			if err := s.removeLower(p); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Stager) putDir(name string, m Meta) error {
	if err := s.mkParents(name); err != nil {
		return err
	}
	fi, err := s.root.Lstat(name)
	switch {
	case err == nil && fi.IsDir():
		// A directory over a directory merges; the later metadata wins.
	case err == nil:
		if err := s.remove(name); err != nil {
			return err
		}
		fallthrough
	case errors.Is(err, fs.ErrNotExist):
		if err := s.root.Mkdir(name, 0o755); err != nil {
			return err
		}
	default:
		return err
	}
	if err := s.count(name, 0); err != nil {
		return err
	}
	s.meta[name] = m
	s.layerSeen[name] = true
	return nil
}

// replace clears whatever an earlier layer left at name, so name can be created.
func (s *Stager) replace(name string) error {
	if err := s.mkParents(name); err != nil {
		return err
	}
	return s.remove(name)
}

func (s *Stager) putFile(name string, m Meta, size int64, body io.Reader) error {
	if err := s.count(name, size); err != nil {
		return err
	}
	if err := s.replace(name); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if m.Mode&0o111 != 0 {
		perm = 0o755
	}
	f, err := s.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(body, size))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%w: %q: %v", ErrFormat, name, err)
	}
	if n != size {
		return fmt.Errorf("%w: %q: %d of %d bytes", ErrFormat, name, n, size)
	}
	s.meta[name] = m
	s.layerSeen[name] = true
	return nil
}

func (s *Stager) putSymlink(name string, m Meta, target string) error {
	if len(target) > s.lim.MaxPathLen {
		return fmt.Errorf("%w: link target of %d bytes", ErrLimit, len(target))
	}
	if !LinkConfined(name, target) {
		return refused("link %q -> %q points out of the tree", name, target)
	}
	if err := s.count(name, 0); err != nil {
		return err
	}
	if err := s.replace(name); err != nil {
		return err
	}
	if err := s.root.Symlink(target, name); err != nil {
		return err
	}
	m.Mode = 0o777
	s.meta[name] = m
	s.layerSeen[name] = true
	return nil
}

func (s *Stager) putHardlink(name, target string) error {
	if target == "" {
		return refused("hard link %q has no target", name)
	}
	if err := s.checkParents(target); err != nil {
		return refused("hard link %q -> %q: %v", name, target, err)
	}
	fi, err := s.root.Lstat(target)
	if err != nil || !fi.Mode().IsRegular() {
		return refused("hard link %q -> %q: the target is not a file already in the tree", name, target)
	}
	if target == name {
		return refused("hard link %q names itself", name)
	}
	if err := s.count(name, 0); err != nil {
		return err
	}
	if err := s.replace(name); err != nil {
		return err
	}
	if err := s.root.Link(target, name); err != nil {
		return err
	}
	s.meta[name] = s.meta[target]
	s.layerSeen[name] = true
	return nil
}

// AddDir stages a directory tree from the host under the same rules. Links are copied
// as links, never followed; hard links within the tree stay hard links.
func (s *Stager) AddDir(src string) error {
	if err := s.beginLayer(false); err != nil {
		return err
	}
	srcRoot, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer srcRoot.Close()
	type inode struct{ dev, ino uint64 }
	seen := map[inode]string{}
	return fs.WalkDir(srcRoot.FS(), ".", func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		fi, err := srcRoot.Lstat(p)
		if err != nil {
			return err
		}
		st, _ := fi.Sys().(*syscall.Stat_t)
		m := Meta{Mode: uint32(fi.Mode().Perm())}
		if fi.Mode()&fs.ModeSetuid != 0 {
			m.Mode |= 0o4000
		}
		if fi.Mode()&fs.ModeSetgid != 0 {
			m.Mode |= 0o2000
		}
		if fi.Mode()&fs.ModeSticky != 0 {
			m.Mode |= 0o1000
		}
		if st != nil {
			m.UID, m.GID = int(st.Uid), int(st.Gid)
		}
		name, err := CleanName(p, s.lim.MaxPathLen)
		if err != nil {
			return err
		}
		if name == "" {
			s.meta[""] = m
			return nil
		}
		if err := s.checkParents(name); err != nil {
			return err
		}
		switch {
		case fi.IsDir():
			return s.putDir(name, m)
		case fi.Mode()&fs.ModeSymlink != 0:
			t, err := srcRoot.Readlink(p)
			if err != nil {
				return err
			}
			return s.putSymlink(name, m, t)
		case fi.Mode().IsRegular():
			if st != nil && st.Nlink > 1 {
				k := inode{uint64(st.Dev), st.Ino}
				if first, ok := seen[k]; ok {
					return s.putHardlink(name, first)
				}
				seen[k] = name
			}
			f, err := srcRoot.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			return s.putFile(name, m, fi.Size(), f)
		default:
			return s.special(name, fi.Mode().Type().String())
		}
	})
}

// Resolve follows links in the staged tree the way the guest would (absolute targets
// from the root, ".." stopping at the root) and returns the staged path name refers to.
// The last component is followed too. It fails after 40 links.
func (s *Stager) Resolve(name string) (string, error) {
	return resolveIn(s.root, name, 0)
}

func resolveIn(r *os.Root, name string, hops int) (string, error) {
	parts := strings.Split(strings.Trim(name, "/"), "/")
	cur := ""
	for i, c := range parts {
		switch c {
		case "", ".":
			continue
		case "..":
			cur = path.Dir(cur)
			if cur == "." {
				cur = ""
			}
			continue
		}
		next := c
		if cur != "" {
			next = cur + "/" + c
		}
		fi, err := r.Lstat(next)
		if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			cur = next
			continue
		}
		if hops >= 40 {
			return "", fmt.Errorf("%w: too many links resolving %q", ErrContract, name)
		}
		t, err := r.Readlink(next)
		if err != nil {
			return "", err
		}
		if !strings.HasPrefix(t, "/") && cur != "" {
			t = cur + "/" + t
		}
		rest := strings.Join(parts[i+1:], "/")
		return resolveIn(r, path.Join(t, rest), hops+1)
	}
	return cur, nil
}

// Inject writes data as a regular file at name (after following links in its parent
// path, as the guest would), root-owned with mode, replacing whatever is there.
func (s *Stager) Inject(name string, data io.Reader, size int64, mode uint32) error {
	dir, err := s.Resolve(path.Dir(name))
	if err != nil {
		return err
	}
	target := path.Join(dir, path.Base(name))
	if err := s.beginLayer(false); err != nil {
		return err
	}
	s.layers-- // injection is not an input layer
	return s.putFile(target, Meta{Mode: mode}, size, data)
}

// EnsureDir makes sure the top-level name is a directory in the tree (not a link to
// one), creating it (mode, root-owned) when absent. It fails if name exists as
// something else.
func (s *Stager) EnsureDir(name string, mode uint32) error {
	p := name
	fi, err := s.root.Lstat(p)
	if err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("%w: /%s exists and is not a directory (flame-init mounts over it)", ErrContract, name)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := s.mkParents(p); err != nil {
		return err
	}
	if err := s.root.Mkdir(p, 0o755); err != nil {
		return err
	}
	s.entries++
	s.meta[p] = Meta{Mode: mode}
	return nil
}
