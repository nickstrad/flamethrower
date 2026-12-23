package guestio

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Limits bound a tar stream. They are checked before a byte is extracted.
type Limits struct {
	MaxEntries    int   // tar entries (files and listed directories)
	MaxPathLen    int   // bytes in one entry name, without a directory's trailing slash
	MaxTotalBytes int64 // sum of regular file sizes
}

// DefaultLimits returns 10000 entries, 1024-byte paths and 4 GiB of file data.
func DefaultLimits() Limits {
	return Limits{MaxEntries: 10000, MaxPathLen: 1024, MaxTotalBytes: 4 << 30}
}

// ImpliedDirMode is the mode given to a parent directory that the tar stream does not
// list itself.
const ImpliedDirMode = 0o755

// Entry is one file or directory of an in-memory tree.
type Entry struct {
	Name string // clean relative slash-separated path, no trailing slash
	Dir  bool
	Mode uint32 // only the bits 0o777 are kept
	Data []byte // must be empty for a directory
}

// tarEnd is the length of the end-of-archive marker: two zero blocks.
const tarEnd = 2 * 512

// epoch is the modification time written into every header, for reproducible streams.
var epoch = time.Unix(0, 0)

// checkName validates a clean entry name (no trailing slash) against the tar rules.
func checkName(name string, lim Limits) error {
	if len(name) > lim.MaxPathLen {
		return fmt.Errorf("%w: path of %d bytes exceeds %d", ErrLimit, len(name), lim.MaxPathLen)
	}
	if name == "" {
		return fmt.Errorf("%w: empty name", ErrTarInvalid)
	}
	if strings.IndexByte(name, 0) >= 0 {
		return fmt.Errorf("%w: name %q contains NUL", ErrTarInvalid, name)
	}
	if name[0] == '/' {
		return fmt.Errorf("%w: absolute name %q", ErrTarInvalid, name)
	}
	for _, c := range strings.Split(name, "/") {
		if c == "" || c == "." || c == ".." {
			return fmt.Errorf("%w: name %q has an empty, \".\" or \"..\" component", ErrTarInvalid, name)
		}
	}
	return nil
}

// validator applies the tar rules and limits entry by entry. Every read and write path
// feeds every entry through one validator before it is used.
type validator struct {
	lim     Limits
	kinds   map[string]bool // listed name -> is a directory
	implied map[string]bool // proper prefixes of listed names
	count   int
	total   int64
}

func newValidator(lim Limits) *validator {
	return &validator{lim: lim, kinds: map[string]bool{}, implied: map[string]bool{}}
}

// add checks one entry with a clean name. size is the file length (0 for a directory).
func (v *validator) add(name string, dir bool, size int64) error {
	if v.count+1 > v.lim.MaxEntries {
		return fmt.Errorf("%w: more than %d entries", ErrLimit, v.lim.MaxEntries)
	}
	if err := checkName(name, v.lim); err != nil {
		return err
	}
	if dir && size != 0 {
		return fmt.Errorf("%w: directory %q has size %d", ErrTarInvalid, name, size)
	}
	if size < 0 {
		return fmt.Errorf("%w: %q has negative size", ErrTarInvalid, name)
	}
	if size > v.lim.MaxTotalBytes-v.total {
		return fmt.Errorf("%w: file bytes exceed %d", ErrLimit, v.lim.MaxTotalBytes)
	}
	if _, dup := v.kinds[name]; dup {
		return fmt.Errorf("%w: duplicate name %q", ErrTarInvalid, name)
	}
	if !dir && v.implied[name] {
		return fmt.Errorf("%w: file %q is the parent of another entry", ErrTarInvalid, name)
	}
	for i := 0; i < len(name); i++ {
		if name[i] != '/' {
			continue
		}
		p := name[:i]
		if isDir, ok := v.kinds[p]; ok && !isDir {
			return fmt.Errorf("%w: %q lies beneath file %q", ErrTarInvalid, name, p)
		}
	}
	for i := 0; i < len(name); i++ {
		if name[i] == '/' {
			v.implied[name[:i]] = true
		}
	}
	v.kinds[name] = dir
	v.count++
	v.total += size
	return nil
}

// headerEntry checks a header read from a stream and returns its clean name.
func headerEntry(v *validator, hdr *tar.Header) (name string, dir bool, err error) {
	switch hdr.Typeflag {
	case tar.TypeReg:
	case tar.TypeDir:
		dir = true
	default:
		return "", false, fmt.Errorf("%w: %q has type %q; only regular files and directories are allowed", ErrTarInvalid, hdr.Name, hdr.Typeflag)
	}
	for k := range hdr.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return "", false, fmt.Errorf("%w: %q is a sparse file", ErrTarInvalid, hdr.Name)
		}
	}
	name = hdr.Name
	if dir {
		name = strings.TrimSuffix(name, "/")
	}
	if err := v.add(name, dir, hdr.Size); err != nil {
		return "", false, err
	}
	return name, dir, nil
}

// countingReader counts bytes read and hides any Seek method of the wrapped reader, so
// archive/tar reads (and the count covers) every byte, padding included.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// zeroChecker is an io.Writer that fails on the first non-zero byte.
type zeroChecker struct{}

func (zeroChecker) Write(p []byte) (int, error) {
	if !allZero(p) {
		return 0, errors.New("non-zero bytes after the end-of-archive marker")
	}
	return len(p), nil
}

// tarVisit is called for each entry that passed every check, with the entry's data
// readable from data. A nil visit only validates.
type tarVisit func(name string, dir bool, mode uint32, data io.Reader) error

// walkTar reads the whole stream, checks every rule and calls visit per entry. It reads
// each file's data in full (into visit, or to io.Discard) so truncation is detected.
func walkTar(r io.Reader, wantEntries uint32, lim Limits, visit tarVisit) error {
	if int64(wantEntries) > int64(lim.MaxEntries) {
		return fmt.Errorf("%w: %d declared entries exceed %d", ErrLimit, wantEntries, lim.MaxEntries)
	}
	cr := &countingReader{r: r}
	tr := tar.NewReader(cr)
	v := newValidator(lim)
	for {
		before := cr.n
		hdr, err := tr.Next()
		if err == io.EOF {
			// Next consumes the previous entry's padding (< 512 bytes) and then, at a
			// proper end, the two zero blocks. Fewer than 1024 bytes means the stream
			// stopped at an entry boundary without its end-of-archive marker.
			if cr.n-before < tarEnd {
				return fmt.Errorf("%w: stream ends without the end-of-archive marker", ErrTarInvalid)
			}
			break
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrTarInvalid, err)
		}
		if uint64(v.count) >= uint64(wantEntries) {
			return fmt.Errorf("%w: more entries than the %d declared", ErrTarInvalid, wantEntries)
		}
		name, dir, err := headerEntry(v, hdr)
		if err != nil {
			return err
		}
		mode := uint32(hdr.Mode) & 0o777
		data := &countingReader{r: tr}
		if visit != nil {
			if err := visit(name, dir, mode, data); err != nil {
				return err
			}
		}
		if _, err := io.Copy(io.Discard, data); err != nil {
			return fmt.Errorf("%w: reading %q: %v", ErrTarInvalid, name, err)
		}
		if data.n != hdr.Size {
			return fmt.Errorf("%w: %q holds %d bytes, header says %d", ErrTarInvalid, name, data.n, hdr.Size)
		}
	}
	if uint64(v.count) != uint64(wantEntries) {
		return fmt.Errorf("%w: %d entries, record declares %d", ErrTarInvalid, v.count, wantEntries)
	}
	if _, err := io.Copy(zeroChecker{}, cr); err != nil {
		return fmt.Errorf("%w: %v", ErrTarInvalid, err)
	}
	return nil
}

// ValidateTar reads the whole stream from r and checks every tar rule, the limits, the
// end-of-archive marker and that the stream holds exactly wantEntries entries. It writes
// nothing. Bytes after the end-of-archive marker must be zero. Errors wrap ErrTarInvalid
// or ErrLimit (a failing r is reported as ErrTarInvalid too).
func ValidateTar(r io.Reader, wantEntries uint32, lim Limits) error {
	return walkTar(r, wantEntries, lim, nil)
}

// ExtractTar validates the whole payload first (as ValidateTar) and only then extracts
// it beneath dir, which must exist. Nothing is written if validation fails. Files are
// created exclusively (an existing file is an error), parents not listed in the stream
// get ImpliedDirMode, and every operation stays inside dir (os.Root), so a symlink
// already in dir cannot redirect a write outside it. Validation is complete before the
// first write; an I/O error during extraction (disk full, an existing file) can still
// leave a partial tree, which the caller discards.
func ExtractTar(payload []byte, wantEntries uint32, dir string, lim Limits) error {
	if err := ValidateTar(bytes.NewReader(payload), wantEntries, lim); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("guestio: extract: %w", err)
	}
	defer root.Close() //nolint:errcheck // read-only handle on the directory

	type dirMode struct {
		name string
		mode uint32
	}
	var dirs []dirMode
	listed := map[string]bool{}
	implied := map[string]bool{}
	visit := func(name string, isDir bool, mode uint32, data io.Reader) error {
		for i := 0; i < len(name); i++ {
			if name[i] == '/' {
				implied[name[:i]] = true
			}
		}
		if isDir {
			listed[name] = true
			dirs = append(dirs, dirMode{name, mode})
			if err := root.MkdirAll(name, 0o700); err != nil {
				return fmt.Errorf("guestio: extract %q: %w", name, err)
			}
			return nil
		}
		if parent := path.Dir(name); parent != "." {
			if err := root.MkdirAll(parent, 0o700); err != nil {
				return fmt.Errorf("guestio: extract %q: %w", name, err)
			}
		}
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return fmt.Errorf("guestio: extract %q: %w", name, err)
		}
		if _, err := io.Copy(f, data); err != nil {
			_ = f.Close()
			return fmt.Errorf("guestio: extract %q: %w", name, err)
		}
		if err := f.Chmod(fs.FileMode(mode)); err != nil {
			_ = f.Close()
			return fmt.Errorf("guestio: extract %q: %w", name, err)
		}
		if err := f.Close(); err != nil {
			return fmt.Errorf("guestio: extract %q: %w", name, err)
		}
		return nil
	}
	if err := walkTar(bytes.NewReader(payload), wantEntries, lim, visit); err != nil {
		return err
	}
	for name := range implied {
		if !listed[name] {
			dirs = append(dirs, dirMode{name, ImpliedDirMode})
		}
	}
	// Deepest first, so a read-only parent is locked only after its children are done.
	sort.Slice(dirs, func(i, j int) bool {
		di, dj := strings.Count(dirs[i].name, "/"), strings.Count(dirs[j].name, "/")
		if di != dj {
			return di > dj
		}
		return dirs[i].name < dirs[j].name
	})
	for _, d := range dirs {
		if err := root.Chmod(d.name, fs.FileMode(d.mode)); err != nil {
			return fmt.Errorf("guestio: extract %q: %w", d.name, err)
		}
	}
	return nil
}

func header(name string, dir bool, mode uint32, size int64) *tar.Header {
	h := &tar.Header{Name: name, Mode: int64(mode & 0o777), Size: size, ModTime: epoch}
	if dir {
		h.Typeflag = tar.TypeDir
		h.Name = name + "/"
	} else {
		h.Typeflag = tar.TypeReg
	}
	return h
}

// PackEntries validates entries against the tar rules and lim, then writes them, in the
// given order, as one complete tar stream (end-of-archive marker included). Nothing is
// written if validation fails. It returns the entry count.
func PackEntries(w io.Writer, entries []Entry, lim Limits) (uint32, error) {
	v := newValidator(lim)
	for _, e := range entries {
		if e.Dir && len(e.Data) != 0 {
			return 0, fmt.Errorf("%w: directory %q has data", ErrTarInvalid, e.Name)
		}
		if err := v.add(e.Name, e.Dir, int64(len(e.Data))); err != nil {
			return 0, err
		}
	}
	tw := tar.NewWriter(w)
	for _, e := range entries {
		if err := tw.WriteHeader(header(e.Name, e.Dir, e.Mode, int64(len(e.Data)))); err != nil {
			return 0, fmt.Errorf("guestio: pack %q: %w", e.Name, err)
		}
		if _, err := tw.Write(e.Data); err != nil {
			return 0, fmt.Errorf("guestio: pack %q: %w", e.Name, err)
		}
	}
	if err := tw.Close(); err != nil {
		return 0, fmt.Errorf("guestio: pack: %w", err)
	}
	return uint32(len(entries)), nil
}

// PackDir writes the tree under dir (not dir itself) as one complete tar stream, walking
// in lexical order so the stream is reproducible. Every directory is listed. A symlink,
// device, FIFO, socket or other special file is ErrTarInvalid; limits are ErrLimit.
// File data is streamed, not held in memory. On error the stream written so far is
// incomplete and must not be committed.
func PackDir(w io.Writer, dir string, lim Limits) (uint32, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return 0, fmt.Errorf("guestio: pack: %w", err)
	}
	if !fi.IsDir() {
		return 0, fmt.Errorf("%w: %s is not a directory", ErrTarInvalid, dir)
	}
	v := newValidator(lim)
	tw := tar.NewWriter(w)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return fmt.Errorf("guestio: pack: %w", werr)
		}
		if p == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return fmt.Errorf("guestio: pack: %w", err)
		}
		name := filepath.ToSlash(rel)
		switch {
		case d.IsDir():
			info, err := d.Info()
			if err != nil {
				return fmt.Errorf("guestio: pack %q: %w", name, err)
			}
			if err := v.add(name, true, 0); err != nil {
				return err
			}
			if err := tw.WriteHeader(header(name, true, uint32(info.Mode().Perm()), 0)); err != nil {
				return fmt.Errorf("guestio: pack %q: %w", name, err)
			}
			return nil
		case d.Type().IsRegular():
			return packFile(tw, v, p, name)
		default:
			return fmt.Errorf("%w: %q is a %v, not a regular file or directory", ErrTarInvalid, name, d.Type())
		}
	})
	if err != nil {
		return 0, err
	}
	if err := tw.Close(); err != nil {
		return 0, fmt.Errorf("guestio: pack: %w", err)
	}
	return uint32(v.count), nil
}

func packFile(tw *tar.Writer, v *validator, p, name string) error {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fmt.Errorf("guestio: pack %q: %w", name, err)
	}
	defer f.Close() //nolint:errcheck // read-only
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("guestio: pack %q: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %q is not a regular file", ErrTarInvalid, name)
	}
	if err := v.add(name, false, info.Size()); err != nil {
		return err
	}
	if err := tw.WriteHeader(header(name, false, uint32(info.Mode().Perm()), info.Size())); err != nil {
		return fmt.Errorf("guestio: pack %q: %w", name, err)
	}
	if _, err := io.CopyN(tw, f, info.Size()); err != nil {
		return fmt.Errorf("guestio: pack %q: %w", name, err)
	}
	return nil
}
