// Story: shared generators and helpers for the guestio properties.
//
// What these tests prove: nothing on their own; this file holds the generators the other
// test files use. Valid trees and each malformed class have their own generator, built on
// purpose rather than filtered, so every class is exercised every run.
// How they probe: rapid.Custom generators that construct trees (nested directories,
// implied parents, empty files, block-boundary sizes, shuffled order) and raw tar bytes.
// What they do not prove: that the trees resemble real job outputs in size; sizes stay
// small so 2,000 checks run in seconds.
package guestio

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"pgregory.net/rapid"
)

const hexDigits = "0123456789abcdef"

func genAttemptID() *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		b := make([]byte, 32)
		for i := range b {
			b[i] = hexDigits[rapid.IntRange(0, 15).Draw(t, "h")]
		}
		return string(b)
	})
}

const compFirst = "abcdefghijklmnopqrstuvwxyz0123456789_-"
const compRest = compFirst + "."

// genComponent builds one path component. It never starts with '.', so it is never "."
// or "..".
func genComponent() *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		n := rapid.IntRange(0, 7).Draw(t, "len")
		b := []byte{compFirst[rapid.IntRange(0, len(compFirst)-1).Draw(t, "c0")]}
		for i := 0; i < n; i++ {
			b = append(b, compRest[rapid.IntRange(0, len(compRest)-1).Draw(t, "c")])
		}
		return string(b)
	})
}

// genSize favours the tar and drive block boundaries.
func genSize() *rapid.Generator[int] {
	return rapid.OneOf(
		rapid.SampledFrom([]int{0, 1, 511, 512, 513, 1023, 1024, 4095, 4096, 4097}),
		rapid.IntRange(0, 2000),
	)
}

// fill returns n deterministic pseudo-random bytes.
func fill(seed uint64, n int) []byte {
	r := rand.New(rand.NewPCG(seed, uint64(n)))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

// genTree builds a valid in-memory tree: nested directories, some parents left implied,
// empty files, boundary sizes, permission bits with stray setuid/sticky bits, and
// optionally a shuffled order (children before their listed parent are valid).
func genTree() *rapid.Generator[[]Entry] {
	return rapid.Custom(func(t *rapid.T) []Entry {
		var out []Entry
		budget := rapid.IntRange(0, 24).Draw(t, "budget")
		var walk func(prefix string, depth int)
		walk = func(prefix string, depth int) {
			if budget <= 0 {
				return
			}
			n := rapid.IntRange(0, 4).Draw(t, "children")
			names := rapid.SliceOfNDistinct(genComponent(), n, n, rapid.ID[string]).Draw(t, "names")
			for _, c := range names {
				if budget <= 0 {
					return
				}
				name := c
				if prefix != "" {
					name = prefix + "/" + c
				}
				high := uint32(rapid.SampledFrom([]uint32{0, 0, 0, 0o4000, 0o2000, 0o1000}).Draw(t, "high"))
				if depth < 3 && rapid.Bool().Draw(t, "isdir") {
					if rapid.IntRange(0, 4).Draw(t, "listed") > 0 {
						mode := 0o700 | uint32(rapid.IntRange(0, 0o777).Draw(t, "dmode")) | high
						out = append(out, Entry{Name: name, Dir: true, Mode: mode})
						budget--
					}
					walk(name, depth+1)
					continue
				}
				mode := 0o400 | uint32(rapid.IntRange(0, 0o777).Draw(t, "fmode")) | high
				data := fill(rapid.Uint64().Draw(t, "seed"), genSize().Draw(t, "size"))
				out = append(out, Entry{Name: name, Mode: mode, Data: data})
				budget--
			}
		}
		walk("", 0)
		if len(out) > 1 && rapid.Bool().Draw(t, "shuffle") {
			out = rapid.Permutation(out).Draw(t, "order")
		}
		return out
	})
}

// node is one item of a tree as seen on disk or expected there.
type node struct {
	Dir  bool
	Mode uint32
	Data string
}

// expectTree is what extracting entries must produce: every entry with its mode masked to
// 0o777, plus each unlisted parent as a directory with ImpliedDirMode.
func expectTree(entries []Entry) map[string]node {
	m := map[string]node{}
	for _, e := range entries {
		m[e.Name] = node{Dir: e.Dir, Mode: e.Mode & 0o777, Data: string(e.Data)}
	}
	for _, e := range entries {
		for i := 0; i < len(e.Name); i++ {
			if e.Name[i] == '/' {
				if _, ok := m[e.Name[:i]]; !ok {
					m[e.Name[:i]] = node{Dir: true, Mode: ImpliedDirMode}
				}
			}
		}
	}
	return m
}

// readTree reads the tree under dir (not dir itself).
func readTree(dir string) (map[string]node, error) {
	m := map[string]node{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		n := node{Dir: info.IsDir(), Mode: uint32(info.Mode() & fs.ModePerm)}
		switch {
		case info.IsDir():
		case info.Mode().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			n.Data = string(b)
		default:
			return fmt.Errorf("unexpected %v at %s", info.Mode().Type(), rel)
		}
		m[filepath.ToSlash(rel)] = n
		return nil
	})
	return m, err
}

func diffTrees(want, got map[string]node) string {
	var names []string
	for k := range want {
		names = append(names, k)
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	var b strings.Builder
	for _, k := range names {
		w, wok := want[k]
		g, gok := got[k]
		switch {
		case !gok:
			fmt.Fprintf(&b, "missing %s\n", k)
		case !wok:
			fmt.Fprintf(&b, "unexpected %s\n", k)
		case w.Dir != g.Dir || w.Mode != g.Mode || w.Data != g.Data:
			fmt.Fprintf(&b, "%s: want dir=%v mode=%o len=%d, got dir=%v mode=%o len=%d\n",
				k, w.Dir, w.Mode, len(w.Data), g.Dir, g.Mode, len(g.Data))
		}
	}
	return b.String()
}

// scratch makes a fresh directory under the test's temp dir and returns a cleanup that
// restores owner permissions (extracted modes may lock directories) and removes it.
func scratch(tb fataler, parent, prefix string) (string, func()) {
	d, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		tb.Helper()
		tb.Fatalf("mkdtemp: %v", err)
	}
	return d, func() {
		_ = filepath.WalkDir(d, func(p string, de fs.DirEntry, err error) error {
			if err == nil && de.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
		_ = os.RemoveAll(d)
	}
}

// limitsFor returns the tightest limits entries satisfy: exactly at the limit.
func limitsFor(entries []Entry) Limits {
	lim := Limits{MaxEntries: len(entries)}
	for _, e := range entries {
		lim.MaxPathLen = max(lim.MaxPathLen, len(e.Name))
		lim.MaxTotalBytes += int64(len(e.Data))
	}
	return lim
}

// item is one tar entry for hand-built streams.
type item struct {
	hdr  *tar.Header
	data []byte
}

func itemsOf(entries []Entry) []item {
	out := make([]item, len(entries))
	for i, e := range entries {
		out[i] = item{hdr: header(e.Name, e.Dir, e.Mode, int64(len(e.Data))), data: e.Data}
	}
	return out
}

// buildTar writes items with archive/tar and returns the stream and the offsets where
// each entry starts; bounds[len(items)] is where the end-of-archive marker starts.
func buildTar(tb fataler, items []item) (stream []byte, bounds []int) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, it := range items {
		bounds = append(bounds, b.Len())
		if err := tw.WriteHeader(it.hdr); err != nil {
			tb.Fatalf("write header %q: %v", it.hdr.Name, err)
		}
		if _, err := tw.Write(it.data); err != nil {
			tb.Fatalf("write %q: %v", it.hdr.Name, err)
		}
		if err := tw.Flush(); err != nil {
			tb.Fatalf("flush: %v", err)
		}
	}
	bounds = append(bounds, b.Len())
	if err := tw.Close(); err != nil {
		tb.Fatalf("close: %v", err)
	}
	return b.Bytes(), bounds
}

// rawHeader builds a 512-byte USTAR header by hand, for names archive/tar will not write.
func rawHeader(name string, typeflag byte, size int64) []byte {
	return rawHeaderMode(name, typeflag, size, 0o644)
}

// rawHeaderMode is rawHeader with any mode bits, setuid included.
func rawHeaderMode(name string, typeflag byte, size int64, mode int64) []byte {
	h := make([]byte, 512)
	copy(h[0:100], name)
	copy(h[100:108], fmt.Sprintf("%07o\x00", mode))
	copy(h[108:116], "0000000\x00")
	copy(h[116:124], "0000000\x00")
	copy(h[124:136], fmt.Sprintf("%011o\x00", size))
	copy(h[136:148], "00000000000\x00")
	h[156] = typeflag
	copy(h[257:263], "ustar\x00")
	copy(h[263:265], "00")
	for i := 148; i < 156; i++ {
		h[i] = ' '
	}
	sum := 0
	for _, c := range h {
		sum += int(c)
	}
	copy(h[148:156], fmt.Sprintf("%06o\x00 ", sum))
	return h
}

// splice inserts raw (a complete entry: header plus padded data) before the
// end-of-archive marker of a stream from buildTar, at entry position pos.
func splice(stream []byte, bounds []int, pos int, raw []byte) []byte {
	at := bounds[pos]
	out := append([]byte{}, stream[:at]...)
	out = append(out, raw...)
	return append(out, stream[at:]...)
}

// writeRawDrive writes payload and a record with its true digest, so only the tar
// checks can reject it.
func writeRawDrive(tb fataler, path, attempt string, exit int32, payload []byte, entries uint32) int64 {
	rec := Record{AttemptID: attempt, ExitCode: exit, PayloadLen: uint64(len(payload)), EntryCount: entries,
		PayloadSHA256: sha256.Sum256(payload)}
	block, err := EncodeRecord(rec)
	if err != nil {
		tb.Fatalf("encode: %v", err)
	}
	size := DriveSizeFor(int64(len(payload)))
	img := make([]byte, size)
	copy(img, block)
	copy(img[BlockSize:], payload)
	if err := os.WriteFile(path, img, 0o600); err != nil {
		tb.Fatalf("write drive: %v", err)
	}
	return size
}

// readDriveFile opens path and runs ReadDrive with the file's size as the device size.
func readDriveFile(tb fataler, path, attempt string, lim Limits) (Record, []byte, error) {
	f, err := os.Open(path)
	if err != nil {
		tb.Fatalf("open: %v", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		tb.Fatalf("stat: %v", err)
	}
	return ReadDrive(guardReaderAt{f, st.Size(), tb}, st.Size(), attempt, lim)
}

// fataler is the part of testing.TB that *rapid.T also has.
type fataler interface {
	Helper()
	Fatalf(format string, args ...any)
}

// guardReaderAt fails the test if a read reaches past size: "never reads past its
// limit" (I9).
type guardReaderAt struct {
	r    io.ReaderAt
	size int64
	tb   fataler
}

func (g guardReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off+int64(len(p)) > g.size {
		g.tb.Fatalf("read [%d, %d) past the device end %d", off, off+int64(len(p)), g.size)
	}
	return g.r.ReadAt(p, off)
}
