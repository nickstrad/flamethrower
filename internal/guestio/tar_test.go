// Story: the tar transport accepts exactly the valid trees and rejects every malformed
// class before a byte is extracted.
//
// What these tests prove: valid trees (nested, implied parents, empty files, boundary
// sizes, empty tree, any order) pack, validate and extract to the same tree with modes
// masked to 0o777 (I9, I13); limits hold exactly at the limit and fail one past it; each
// malformed class (escaping and unclean paths, reserved names, duplicates, entries under
// a file, links and special types, count mismatches, truncation at an entry boundary,
// mid-entry and before the end marker, over-limit counts and sizes) is rejected with its
// typed error by ValidateTar, by ReadDrive on a drive whose digest is correct, and by
// ExtractTar, which leaves the target directory empty; extraction never leaves its root;
// PackDir is deterministic and refuses symlinks and special files.
// How they probe: rapid generators that build valid trees and, separately, one generator
// per malformed class (splicing a bad entry anywhere, including last, into a valid
// stream built with archive/tar or by hand), on real temp files and directories.
// What they do not prove: behaviour on a real block device or inside the guest (slice 1
// covers that); tar features archive/tar cannot write (e.g. PAX sparse records) are
// covered by the fuzz target only.
package guestio

import (
	"archive/tar"
	"bytes"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"

	"pgregory.net/rapid"
)

// Pins: I9, I13
func TestTreeRoundTrip(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		entries := genTree().Draw(t, "tree")
		var buf bytes.Buffer
		n, err := PackEntries(&buf, entries, DefaultLimits())
		if err != nil {
			t.Fatalf("pack: %v", err)
		}
		if int(n) != len(entries) {
			t.Fatalf("pack counted %d, want %d", n, len(entries))
		}
		if err := ValidateTar(bytes.NewReader(buf.Bytes()), n, DefaultLimits()); err != nil {
			t.Fatalf("validate: %v", err)
		}
		dir, done := scratch(t, parent, "x")
		defer done()
		if err := ExtractTar(buf.Bytes(), n, dir, DefaultLimits()); err != nil {
			t.Fatalf("extract: %v", err)
		}
		got, err := readTree(dir)
		if err != nil {
			t.Fatalf("read tree: %v", err)
		}
		if d := diffTrees(expectTree(entries), got); d != "" {
			t.Fatalf("tree differs:\n%s", d)
		}
	})
}

func TestEmptyTree(t *testing.T) {
	var buf bytes.Buffer
	n, err := PackEntries(&buf, nil, Limits{})
	if err != nil || n != 0 {
		t.Fatalf("pack empty: %d %v", n, err)
	}
	// An empty stream is just the end-of-archive marker: two zero blocks.
	if buf.Len() != 1024 || !allZero(buf.Bytes()) {
		t.Fatalf("empty stream is %d bytes", buf.Len())
	}
	if err := ValidateTar(bytes.NewReader(buf.Bytes()), 0, Limits{}); err != nil {
		t.Fatalf("validate empty under zero limits: %v", err)
	}
	if err := ValidateTar(bytes.NewReader(nil), 0, DefaultLimits()); !errors.Is(err, ErrTarInvalid) {
		t.Fatalf("zero-byte stream: got %v, want ErrTarInvalid (no end marker)", err)
	}
}

// Pins: I9
func TestLimitsExactAndOnePast(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		entries := genTree().Draw(t, "tree")
		var buf bytes.Buffer
		n, err := PackEntries(&buf, entries, DefaultLimits())
		if err != nil {
			t.Fatalf("pack: %v", err)
		}
		tight := limitsFor(entries)
		if err := ValidateTar(bytes.NewReader(buf.Bytes()), n, tight); err != nil {
			t.Fatalf("validate at the limit %+v: %v", tight, err)
		}
		if _, err := PackEntries(&bytes.Buffer{}, entries, tight); err != nil {
			t.Fatalf("pack at the limit %+v: %v", tight, err)
		}
		var past []Limits
		if tight.MaxEntries > 0 {
			l := tight
			l.MaxEntries--
			past = append(past, l)
		}
		if tight.MaxPathLen > 0 {
			l := tight
			l.MaxPathLen--
			past = append(past, l)
		}
		if tight.MaxTotalBytes > 0 {
			l := tight
			l.MaxTotalBytes--
			past = append(past, l)
		}
		for _, l := range past {
			if err := ValidateTar(bytes.NewReader(buf.Bytes()), n, l); !errors.Is(err, ErrLimit) {
				t.Fatalf("validate one past %+v: got %v, want ErrLimit", l, err)
			}
			var out bytes.Buffer
			if _, err := PackEntries(&out, entries, l); !errors.Is(err, ErrLimit) {
				t.Fatalf("pack one past %+v: got %v, want ErrLimit", l, err)
			}
			if out.Len() != 0 {
				t.Fatalf("pack wrote %d bytes before failing validation", out.Len())
			}
		}
	})
}

// malformed is one generated bad stream with the count a record would declare.
type malformed struct {
	stream []byte
	want   uint32
	lim    Limits
	err    error
}

// checkRejected requires the stream to be rejected with m.err by ValidateTar, by
// ReadDrive on a drive whose record digest is correct, and by ExtractTar, which must
// leave its directory empty.
func checkRejected(t *rapid.T, parent string, m malformed) {
	t.Helper()
	if err := ValidateTar(bytes.NewReader(m.stream), m.want, m.lim); !errors.Is(err, m.err) {
		t.Fatalf("ValidateTar: got %v, want %v", err, m.err)
	}
	dir, done := scratch(t, parent, "m")
	defer done()
	attempt := genAttemptID().Draw(t, "attempt")
	drive := filepath.Join(dir, "drive")
	writeRawDrive(t, drive, attempt, 0, m.stream, m.want)
	if _, p, err := readDriveFile(t, drive, attempt, m.lim); !errors.Is(err, m.err) || p != nil {
		t.Fatalf("ReadDrive: got %v (payload %v), want %v", err, p != nil, m.err)
	}
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := ExtractTar(m.stream, m.want, out, m.lim); !errors.Is(err, m.err) {
		t.Fatalf("ExtractTar: got %v, want %v", err, m.err)
	}
	if left, _ := os.ReadDir(out); len(left) != 0 {
		t.Fatalf("ExtractTar wrote %d entries before rejecting", len(left))
	}
}

// genSplice builds a valid tree and splices bad (a whole raw entry) at a drawn position,
// last included. The declared count includes the bad entry.
func genSplice(t *rapid.T, bad func(entries []Entry) []byte) malformed {
	entries := genTree().Draw(t, "tree")
	raw := bad(entries)
	stream, bounds := buildTar(t, itemsOf(entries))
	pos := rapid.IntRange(0, len(entries)).Draw(t, "pos")
	return malformed{stream: splice(stream, bounds, pos, raw), want: uint32(len(entries) + 1),
		lim: DefaultLimits(), err: ErrTarInvalid}
}

// rawEntry renders one header (and data) with archive/tar, without the end marker.
func rawEntry(t *rapid.T, hdr *tar.Header, data []byte) []byte {
	s, bounds := buildTar(t, []item{{hdr, data}})
	return s[:bounds[1]]
}

func badNames(c string) []string {
	return []string{"../" + c, c + "/../" + c, c + "/../../" + c, "/" + c, "/", c + "//" + c,
		"./" + c, c + "/./" + c, ".", "..", c + "/..", c + "/."}
}

// Pins: I9
func TestRejectEscapingPaths(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		c := genComponent().Draw(t, "c")
		name := rapid.SampledFrom(badNames(c)).Draw(t, "name")
		asDir := rapid.Bool().Draw(t, "dir")
		checkRejected(t, parent, genSplice(t, func([]Entry) []byte {
			// By hand: archive/tar refuses to write some of these names.
			if asDir {
				return rawHeader(name+"/", tar.TypeDir, 0)
			}
			data := make([]byte, 512)
			data[0] = 'x'
			return append(rawHeader(name, tar.TypeReg, 1), data...)
		}))
	})
}

// Pins: I9
func TestRejectReservedNames(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		c := genComponent().Draw(t, "c")
		kind := rapid.SampledFrom([]string{"nul", "file-trailing-slash", "empty", "dir-double-slash"}).Draw(t, "kind")
		checkRejected(t, parent, genSplice(t, func([]Entry) []byte {
			switch kind {
			case "nul":
				// archive/tar will not write NUL, so write a PAX path with a marker and
				// patch the marker to NUL in the extended header's data.
				name := "\u00e9" + c + "X"
				raw := rawEntry(t, &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644}, nil)
				rec := []byte("path=" + name + "\n")
				i := bytes.Index(raw, rec)
				if i < 0 {
					t.Fatalf("no PAX path record in %q", raw)
				}
				raw[i+len(rec)-2] = 0
				return raw
			case "file-trailing-slash":
				return rawHeader(c+"/", tar.TypeReg, 0)
			case "empty":
				return rawHeader("", tar.TypeReg, 0)
			default:
				return rawHeader(c+"//", tar.TypeDir, 0)
			}
		}))
	})
}

// Pins: I9
func TestRejectDuplicates(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		entries := genTree().Filter(func(e []Entry) bool { return len(e) > 0 }).Draw(t, "tree")
		e := rapid.SampledFrom(entries).Draw(t, "dup")
		dir := e.Dir
		if rapid.Bool().Draw(t, "flip") {
			dir = !dir
		}
		stream, bounds := buildTar(t, itemsOf(entries))
		raw := rawEntry(t, header(e.Name, dir, 0o755, 0), nil)
		pos := rapid.IntRange(0, len(entries)).Draw(t, "pos")
		checkRejected(t, parent, malformed{stream: splice(stream, bounds, pos, raw), want: uint32(len(entries) + 1),
			lim: DefaultLimits(), err: ErrTarInvalid})
	})
}

// Pins: I9
func TestRejectEntryBeneathFile(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		c := genComponent().Draw(t, "c")
		var file string
		checkRejected(t, parent, genSplice(t, func(entries []Entry) []byte {
			var files, prefixes []string
			for _, e := range entries {
				if !e.Dir {
					files = append(files, e.Name)
				}
				for i := 0; i < len(e.Name); i++ {
					if e.Name[i] == '/' {
						prefixes = append(prefixes, e.Name[:i])
					}
				}
			}
			switch {
			case len(files) > 0 && (len(prefixes) == 0 || rapid.Bool().Draw(t, "under")):
				// Something beneath an existing file.
				file = rapid.SampledFrom(files).Draw(t, "file")
				return rawEntry(t, header(file+"/"+c, rapid.Bool().Draw(t, "subdir"), 0o644, 0), nil)
			case len(prefixes) > 0:
				// A file where the tree has a directory.
				file = rapid.SampledFrom(prefixes).Draw(t, "prefix")
			default:
				// Tree without files or directories: a file and an entry beneath it.
				file = c
				return append(rawEntry(t, header(c, false, 0o644, 0), nil), rawEntry(t, header(c+"/"+c, false, 0o644, 0), nil)...)
			}
			return rawEntry(t, header(file, false, 0o644, 0), nil)
		}))
	})
}

// Pins: I9
func TestRejectLinksAndSpecialEntries(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		name := "zz" + genComponent().Draw(t, "c")
		tf := rapid.SampledFrom([]byte{tar.TypeSymlink, tar.TypeLink, tar.TypeChar, tar.TypeBlock, tar.TypeFifo,
			tar.TypeCont, tar.TypeXGlobalHeader, tar.TypeGNUSparse, 'Z'}).Draw(t, "type")
		checkRejected(t, parent, genSplice(t, func([]Entry) []byte {
			if tf == tar.TypeXGlobalHeader {
				return rawEntry(t, &tar.Header{Typeflag: tf, PAXRecords: map[string]string{"comment": name}}, nil)
			}
			return rawEntry(t, &tar.Header{Name: name, Typeflag: tf, Linkname: "target", Mode: 0o644, Devmajor: 1, Devminor: 3}, nil)
		}))
	})
}

// Pins: I9
func TestRejectCountMismatch(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		entries := genTree().Draw(t, "tree")
		stream, _ := buildTar(t, itemsOf(entries))
		n := len(entries)
		want := n + rapid.IntRange(1, 3).Draw(t, "more")
		if n > 0 && rapid.Bool().Draw(t, "fewer") {
			want = n - rapid.IntRange(1, n).Draw(t, "less")
		}
		checkRejected(t, parent, malformed{stream: stream, want: uint32(want), lim: DefaultLimits(), err: ErrTarInvalid})
	})
}

// Pins: I9
func TestRejectTruncatedStream(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		entries := genTree().Draw(t, "tree")
		stream, bounds := buildTar(t, itemsOf(entries))
		n := len(entries)
		var cut int
		switch rapid.SampledFrom([]string{"boundary", "mid-entry", "mid-marker"}).Draw(t, "where") {
		case "boundary":
			cut = bounds[rapid.IntRange(0, n).Draw(t, "i")]
		case "mid-entry":
			if n == 0 {
				cut = 0
				break
			}
			i := rapid.IntRange(0, n-1).Draw(t, "i")
			cut = rapid.IntRange(bounds[i]+1, bounds[i+1]-1).Draw(t, "at")
		default:
			cut = bounds[n] + rapid.IntRange(0, 1023).Draw(t, "at")
		}
		// Declare either the full count or the count of entries wholly before the cut,
		// so the missing end marker, not only the count, must catch it.
		want := n
		if rapid.Bool().Draw(t, "declare-complete") {
			want = sort.SearchInts(bounds[1:], cut+1)
			if want > n {
				want = n
			}
		}
		checkRejected(t, parent, malformed{stream: stream[:cut], want: uint32(want), lim: DefaultLimits(), err: ErrTarInvalid})
	})
}

// Pins: I9
func TestRejectOverLimit(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		entries := genTree().Filter(func(e []Entry) bool { return len(e) > 0 }).Draw(t, "tree")
		stream, _ := buildTar(t, itemsOf(entries))
		lim := limitsFor(entries)
		which := []string{"entries", "path"}
		if lim.MaxTotalBytes > 0 {
			which = append(which, "bytes")
		}
		switch rapid.SampledFrom(which).Draw(t, "which") {
		case "entries":
			lim.MaxEntries--
		case "path":
			lim.MaxPathLen--
		default:
			lim.MaxTotalBytes--
		}
		checkRejected(t, parent, malformed{stream: stream, want: uint32(len(entries)), lim: lim, err: ErrLimit})
	})
}

func TestRejectSizeBombBeforeReading(t *testing.T) {
	// A header claiming 1 TiB with no data behind it must fail on the limit, before any
	// read of the data could report truncation.
	raw := rawHeader("big", tar.TypeReg, 1<<40)
	stream := append(raw, make([]byte, 1024)...)
	if err := ValidateTar(bytes.NewReader(stream), 1, DefaultLimits()); !errors.Is(err, ErrLimit) {
		t.Fatalf("got %v, want ErrLimit", err)
	}
	if err := ValidateTar(bytes.NewReader(stream), uint32(DefaultLimits().MaxEntries+1), DefaultLimits()); !errors.Is(err, ErrLimit) {
		t.Fatalf("declared count past the limit: got %v, want ErrLimit", err)
	}
}

func TestRejectTrailingJunk(t *testing.T) {
	stream, _ := buildTar(t, itemsOf([]Entry{{Name: "a", Mode: 0o644, Data: []byte("x")}}))
	if err := ValidateTar(bytes.NewReader(append(append([]byte{}, stream...), make([]byte, 512)...)), 1, DefaultLimits()); err != nil {
		t.Fatalf("zero padding after the marker: %v", err)
	}
	if err := ValidateTar(bytes.NewReader(append(append([]byte{}, stream...), 'j')), 1, DefaultLimits()); !errors.Is(err, ErrTarInvalid) {
		t.Fatalf("junk after the marker: got %v, want ErrTarInvalid", err)
	}
}

// Pins: I9
func TestBadEntryLastLeavesDirEmpty(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		entries := genTree().Draw(t, "tree")
		stream, bounds := buildTar(t, itemsOf(entries))
		kind := rapid.SampledFrom([]string{"escape", "symlink", "fifo", "abs"}).Draw(t, "kind")
		var raw []byte
		switch kind {
		case "escape":
			raw = rawEntry(t, &tar.Header{Name: "../evil", Typeflag: tar.TypeReg, Mode: 0o644, Size: 4}, []byte("evil"))
		case "symlink":
			raw = rawEntry(t, &tar.Header{Name: "zzlink", Typeflag: tar.TypeSymlink, Linkname: "/etc"}, nil)
		case "fifo":
			raw = rawEntry(t, &tar.Header{Name: "zzfifo", Typeflag: tar.TypeFifo}, nil)
		default:
			raw = rawEntry(t, &tar.Header{Name: "/tmp/evil", Typeflag: tar.TypeReg, Mode: 0o644}, nil)
		}
		checkRejected(t, parent, malformed{stream: splice(stream, bounds, len(entries), raw),
			want: uint32(len(entries) + 1), lim: DefaultLimits(), err: ErrTarInvalid})
	})
}

func TestModesKeepOnlyPermissionBits(t *testing.T) {
	entries := []Entry{
		{Name: "d", Dir: true, Mode: 0o1777},
		{Name: "d/suid", Mode: 0o4755, Data: []byte("x")},
		{Name: "d/sgid", Mode: 0o2640},
	}
	var buf bytes.Buffer
	n, err := PackEntries(&buf, entries, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	// Hand-built header with setuid set: the reader must mask it too.
	raw := rawHeaderMode("raw", tar.TypeReg, 0, 0o4777)
	payload := append(append([]byte{}, buf.Bytes()[:buf.Len()-1024]...), raw...)
	payload = append(payload, make([]byte, 1024)...)
	dir := t.TempDir()
	defer func() { _ = os.Chmod(filepath.Join(dir, "d"), 0o700) }()
	if err := ExtractTar(payload, n+1, dir, DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	want := map[string]fs.FileMode{"d": 0o777, "d/suid": 0o755, "d/sgid": 0o640, "raw": 0o777}
	for name, mode := range want {
		fi, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 || fi.Mode().Perm() != mode {
			t.Errorf("%s: mode %v, want %o", name, fi.Mode(), mode)
		}
	}
}

func TestExtractStaysInsideRoot(t *testing.T) {
	outside := t.TempDir()
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, entries := range [][]Entry{
		{{Name: "link/x", Mode: 0o644, Data: []byte("escaped")}},
		{{Name: "link", Dir: true, Mode: 0o755}, {Name: "link/y", Mode: 0o644}},
	} {
		var buf bytes.Buffer
		n, err := PackEntries(&buf, entries, DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		if err := ExtractTar(buf.Bytes(), n, dir, DefaultLimits()); err == nil {
			t.Errorf("extract through a symlink out of the root succeeded")
		}
		if left, _ := os.ReadDir(outside); len(left) != 0 {
			t.Fatalf("extraction wrote %d entries outside its root", len(left))
		}
	}
}

func TestExtractRefusesExistingFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	n, _ := PackEntries(&buf, []Entry{{Name: "a", Mode: 0o644, Data: []byte("over")}}, DefaultLimits())
	if err := ExtractTar(buf.Bytes(), n, dir, DefaultLimits()); err == nil {
		t.Fatal("overwrote an existing file")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a")); string(b) != "keep" {
		t.Fatalf("existing file now holds %q", b)
	}
}

func TestPackEntriesRejectsBadEntries(t *testing.T) {
	cases := map[string][]Entry{
		"dir with data":   {{Name: "d", Dir: true, Data: []byte("x")}},
		"escape":          {{Name: "../x"}},
		"absolute":        {{Name: "/x"}},
		"trailing slash":  {{Name: "d/", Dir: true}},
		"dot":             {{Name: "a/./b"}},
		"nul":             {{Name: "a\x00b"}},
		"duplicate":       {{Name: "a"}, {Name: "a", Dir: true}},
		"beneath a file":  {{Name: "a"}, {Name: "a/b"}},
		"file over a dir": {{Name: "a/b"}, {Name: "a"}},
	}
	for name, entries := range cases {
		var buf bytes.Buffer
		if _, err := PackEntries(&buf, entries, DefaultLimits()); !errors.Is(err, ErrTarInvalid) {
			t.Errorf("%s: got %v, want ErrTarInvalid", name, err)
		}
		if buf.Len() != 0 {
			t.Errorf("%s: wrote %d bytes before rejecting", name, buf.Len())
		}
	}
}

// materialize writes entries under dir as a real tree (implied parents get
// ImpliedDirMode) and returns what readTree should see.
func materialize(t fataler, dir string, entries []Entry) {
	t.Helper()
	want := expectTree(entries)
	var names []string
	for name, n := range want {
		names = append(names, name)
		if n.Dir {
			if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
		}
	}
	for name, n := range want {
		if n.Dir {
			continue
		}
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(p, []byte(n.Data), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		if err := os.Chmod(p, fs.FileMode(n.Mode)); err != nil {
			t.Fatalf("chmod: %v", err)
		}
	}
	sort.Slice(names, func(i, j int) bool { return strings.Count(names[i], "/") > strings.Count(names[j], "/") })
	for _, name := range names {
		if want[name].Dir {
			if err := os.Chmod(filepath.Join(dir, name), fs.FileMode(want[name].Mode)); err != nil {
				t.Fatalf("chmod: %v", err)
			}
		}
	}
}

// Pins: I9, I13
func TestPackDirRoundTrip(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		entries := genTree().Draw(t, "tree")
		src, done := scratch(t, parent, "src")
		defer done()
		materialize(t, src, entries)
		want, err := readTree(src)
		if err != nil {
			t.Fatalf("read src: %v", err)
		}
		var a, b bytes.Buffer
		n, err := PackDir(&a, src, DefaultLimits())
		if err != nil {
			t.Fatalf("pack dir: %v", err)
		}
		if int(n) != len(want) {
			t.Fatalf("pack dir counted %d, tree has %d", n, len(want))
		}
		if _, err := PackDir(&b, src, DefaultLimits()); err != nil || !bytes.Equal(a.Bytes(), b.Bytes()) {
			t.Fatalf("PackDir is not deterministic (err %v)", err)
		}
		dst, done2 := scratch(t, parent, "dst")
		defer done2()
		if err := ExtractTar(a.Bytes(), n, dst, DefaultLimits()); err != nil {
			t.Fatalf("extract: %v", err)
		}
		got, err := readTree(dst)
		if err != nil {
			t.Fatalf("read dst: %v", err)
		}
		if d := diffTrees(want, got); d != "" {
			t.Fatalf("tree differs:\n%s", d)
		}
	})
}

func TestPackDirRejectsSpecialFiles(t *testing.T) {
	makers := map[string]func(p string) error{
		"symlink": func(p string) error { return os.Symlink("target", p) },
		"dangling symlink to dir": func(p string) error {
			return os.Symlink("/", p)
		},
		"fifo": func(p string) error { return syscall.Mkfifo(p, 0o644) },
		"socket": func(p string) error {
			l, err := net.Listen("unix", p)
			if err != nil {
				return err
			}
			// Keep the socket file: unset unlink-on-close before closing.
			l.(*net.UnixListener).SetUnlinkOnClose(false)
			return l.Close()
		},
		"char device": func(p string) error { return syscall.Mknod(p, syscall.S_IFCHR|0o644, 1<<8|3) },
	}
	for name, mk := range makers {
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			if err := os.WriteFile(filepath.Join(src, "a-ok"), []byte("fine"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(src, "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := mk(filepath.Join(src, "sub", "special")); err != nil {
				t.Skipf("cannot make a %s here: %v", name, err)
			}
			if _, err := PackDir(&bytes.Buffer{}, src, DefaultLimits()); !errors.Is(err, ErrTarInvalid) {
				t.Fatalf("got %v, want ErrTarInvalid", err)
			}
		})
	}
	// The root itself must be a real directory, not a symlink to one.
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "root-link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := PackDir(&bytes.Buffer{}, link, DefaultLimits()); !errors.Is(err, ErrTarInvalid) {
		t.Fatalf("symlinked root: got %v, want ErrTarInvalid", err)
	}
}

func TestPackDirLimits(t *testing.T) {
	src := t.TempDir()
	materialize(t, src, []Entry{{Name: "d/f", Mode: 0o644, Data: []byte("12345")}, {Name: "g", Mode: 0o644}})
	// Tree: d (dir), d/f (5 bytes), g: 3 entries, longest path 3, 5 bytes.
	at := Limits{MaxEntries: 3, MaxPathLen: 3, MaxTotalBytes: 5}
	if _, err := PackDir(&bytes.Buffer{}, src, at); err != nil {
		t.Fatalf("at the limit: %v", err)
	}
	for _, l := range []Limits{{2, 3, 5}, {3, 2, 5}, {3, 3, 4}} {
		if _, err := PackDir(&bytes.Buffer{}, src, l); !errors.Is(err, ErrLimit) {
			t.Errorf("%+v: got %v, want ErrLimit", l, err)
		}
	}
}
