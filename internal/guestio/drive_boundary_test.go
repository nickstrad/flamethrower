// Story: a drive verifies exactly when its logical end, record block plus declared
// payload, is on the device; nothing before that end may pass and nothing after it
// matters.
//
// What these tests prove (I9, I13, PLAN.md section 4.1): for a drive written from a real
// directory tree or an in-memory tree to a real file, cut at every boundary that matters
// (inside the record block, at the record's end, at each tar entry's start and the
// end-of-archive marker, one byte either side of each, at the logical end, one past it,
// and the padded device end) and read with the cut as the device size, ReadDrive refuses
// every cut before the logical end with the typed error of its region (ErrBadRecord inside
// block 0, ErrTooLarge inside the payload) and accepts every cut at or past it with the
// same record and payload; bytes after the logical end, whatever they hold, change
// nothing; the payload read back is a tar stream the standard library reads to the
// committed entry count and the files' bytes, independently of this package's reader.
// The empty tree and a two-file tree are pinned with offsets worked out by hand.
// How they probe: rapid trees (empty ones included) written with WriteDrive (from a
// materialized directory) or WriteDriveEntries to sparse temp files; reads through
// guardReaderAt, so no read passes the given device size. Promoted from Sol's adversarial
// lane (TestSolDrive on sol/adversarial).
// What they do not prove: that a guest kernel's virtio writes reach the host file in this
// order (slice 1's VM test), or anything under power loss.
package guestio

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"pgregory.net/rapid"
)

// boundaryDrive is a committed drive image and what was committed.
type boundaryDrive struct {
	img     []byte // the whole device file
	attempt string
	rec     Record
	files   map[string][]byte // regular files by tar name
}

// writeBoundaryDrive writes a drive for entries, from a materialized directory (fromDir)
// or from the in-memory entries, to a real sparse file of DriveSizeFor(payload) plus
// spare blocks, and returns the file's bytes.
func writeBoundaryDrive(t *rapid.T, dir string, entries []Entry, fromDir bool, spare int) boundaryDrive {
	attempt := genAttemptID().Draw(t, "attempt")
	var buf bytes.Buffer
	var src string
	if fromDir {
		src = filepath.Join(dir, "src")
		if err := os.Mkdir(src, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		materialize(t, src, entries)
		if _, err := PackDir(&buf, src, DefaultLimits()); err != nil {
			t.Fatalf("pack dir: %v", err)
		}
	} else if _, err := PackEntries(&buf, entries, DefaultLimits()); err != nil {
		t.Fatalf("pack: %v", err)
	}
	size := DriveSizeFor(int64(buf.Len())) + int64(spare)*BlockSize
	f := newDrive(t, dir, size)
	var rec Record
	var err error
	if fromDir {
		rec, err = WriteDrive(noSync{f}, attempt, 3, src, size, DefaultLimits())
	} else {
		rec, err = WriteDriveEntries(noSync{f}, attempt, 3, entries, size, DefaultLimits())
	}
	_ = f.Close()
	if err != nil || rec.Overflow() {
		t.Fatalf("write drive: %+v, %v", rec, err)
	}
	img, err := os.ReadFile(f.Name())
	if err != nil || int64(len(img)) != size {
		t.Fatalf("read back %d of %d bytes: %v", len(img), size, err)
	}
	files := map[string][]byte{}
	for name, n := range expectTree(entries) {
		if !n.Dir {
			files[name] = []byte(n.Data)
		}
	}
	return boundaryDrive{img: img, attempt: attempt, rec: rec, files: files}
}

// stdlibEntries reads a tar payload with archive/tar alone and returns each entry's start
// offset, the offset after the last entry (where the end-of-archive marker starts), the
// regular files' contents and the entry count. Every header here is one 512-byte block
// (names stay well under 100 bytes), and data is padded to 512.
func stdlibEntries(t interface{ Fatalf(string, ...any) }, payload []byte) (starts []int, after int, files map[string][]byte, n uint32) {
	tr := tar.NewReader(bytes.NewReader(payload))
	files = map[string][]byte{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return starts, after, files, n
		}
		if err != nil {
			t.Fatalf("archive/tar: entry %d: %v", n, err)
		}
		starts = append(starts, after)
		after += 512 + int((hdr.Size+511)/512*512)
		n++
		if hdr.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatalf("archive/tar: read %q: %v", hdr.Name, err)
			}
			files[hdr.Name] = b
		}
	}
}

// checkCut reads the first cut bytes of img as a device of cut bytes and checks the
// verdict for that cut against the logical end.
func checkCut(t fataler, img []byte, cut int, attempt string, want Record, end int) {
	t.Helper()
	dev := img[:cut]
	rec, payload, err := ReadDrive(guardReaderAt{bytes.NewReader(dev), int64(cut), t}, int64(cut), attempt, DefaultLimits())
	switch {
	case cut < BlockSize:
		if !errors.Is(err, ErrBadRecord) || payload != nil {
			t.Fatalf("cut %d (inside the record block, logical end %d): got %v, want ErrBadRecord", cut, end, err)
		}
	case cut < end:
		if !errors.Is(err, ErrTooLarge) || payload != nil {
			t.Fatalf("cut %d (inside the payload, logical end %d): got %v, want ErrTooLarge", cut, end, err)
		}
	default:
		if err != nil || rec != want || !bytes.Equal(payload, img[BlockSize:end]) {
			t.Fatalf("cut %d (at or past the logical end %d): %+v, %d bytes, %v; want %+v", cut, end, rec, len(payload), err, want)
		}
	}
}

// Pins: I9, I13
func TestDriveLogicalEndProperty(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		entries := genTree().Draw(t, "tree")
		d := writeBoundaryDrive(t, dir, entries, rapid.Bool().Draw(t, "from-dir"), rapid.IntRange(0, 2).Draw(t, "spare"))
		end := BlockSize + int(d.rec.PayloadLen)
		payload := d.img[BlockSize:end]

		// An independent reader agrees with what was committed.
		starts, after, files, n := stdlibEntries(t, payload)
		if n != d.rec.EntryCount {
			t.Fatalf("archive/tar reads %d entries, the record commits %d", n, d.rec.EntryCount)
		}
		if after+tarEnd != len(payload) {
			t.Fatalf("entries end at %d, payload is %d bytes: want exactly the %d-byte end marker after them", after, len(payload), tarEnd)
		}
		if len(files) != len(d.files) {
			t.Fatalf("archive/tar reads %d files, the tree has %d", len(files), len(d.files))
		}
		for name, b := range d.files {
			if got, ok := files[name]; !ok || !bytes.Equal(got, b) {
				t.Fatalf("file %q: archive/tar reads %d bytes (present %v), tree has %d", name, len(got), ok, len(b))
			}
		}

		cuts := []int{0, 1, BlockSize - 1, BlockSize, BlockSize + 1, end - 1, end, end + 1, len(d.img)}
		for _, s := range append(starts, after) {
			cuts = append(cuts, BlockSize+s-1, BlockSize+s, BlockSize+s+1)
		}
		slices.Sort(cuts)
		for _, cut := range slices.Compact(cuts) {
			if cut >= 0 && cut <= len(d.img) {
				checkCut(t, d.img, cut, d.attempt, d.rec, end)
			}
		}

		// Whatever follows the logical end is not read as part of the drive.
		if end < len(d.img) {
			junk := slices.Clone(d.img)
			copy(junk[end:], fill(rapid.Uint64().Draw(t, "junk"), len(junk)-end))
			checkCut(t, junk, len(junk), d.attempt, d.rec, end)
		}
	})
}

// The empty tree, offsets by hand: the payload is only the end-of-archive marker (two
// 512-byte zero blocks, 1024 bytes), so the logical end is 4096 + 1024 = 5120 and the
// device is DriveSizeFor(1024) = 8192 bytes.
func TestDriveLogicalEndEmptyTree(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	attempt := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa0"
	f := newDrive(t, dir, 8192)
	rec, err := WriteDrive(f, attempt, 0, src, 8192, DefaultLimits()) // real fsync
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if rec.PayloadLen != 1024 || rec.EntryCount != 0 {
		t.Fatalf("record %+v, want a 1024-byte payload with 0 entries", rec)
	}
	img, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, cut := range []int{4095, 4096, 4097, 5119, 5120, 5121, 8192} {
		checkCut(t, img, cut, attempt, rec, 5120)
	}
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ExtractTar(img[4096:5120], 0, out, DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(out); len(left) != 0 {
		t.Fatalf("the empty tree extracted %d entries", len(left))
	}
}

// Two files, offsets by hand. PackDir walks in lexical order: "a" (512 bytes) then "b"
// (11 bytes). Entry a: header 512 + data 512 = 1024 bytes at payload offset 0. Entry b:
// header 512 + data 11 padded to 512 = 1024 bytes at offset 1024. The end marker starts at
// 2048 and is 1024 bytes, so the payload is 3072 bytes and the logical end 4096 + 3072 =
// 7168; the device is 32768 bytes, as in Sol's case.
func TestDriveLogicalEndTwoFiles(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	a, b := bytes.Repeat([]byte{'s'}, 512), []byte("fixture-b\x00\xff")
	for name, data := range map[string][]byte{"a": a, "b": b} {
		if err := os.WriteFile(filepath.Join(src, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	attempt := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa0"
	f := newDrive(t, dir, 32768)
	rec, err := WriteDrive(f, attempt, 0, src, 32768, DefaultLimits()) // real fsync
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if rec.PayloadLen != 3072 || rec.EntryCount != 2 {
		t.Fatalf("record %+v, want a 3072-byte payload with 2 entries", rec)
	}
	img, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	starts, after, files, n := stdlibEntries(t, img[4096:7168])
	if !slices.Equal(starts, []int{0, 1024}) || after != 2048 || n != 2 ||
		!bytes.Equal(files["a"], a) || !bytes.Equal(files["b"], b) {
		t.Fatalf("archive/tar: starts %v, marker at %d, %d entries, files %q", starts, after, n, files)
	}
	for _, cut := range []int{4095, 4096, 4097, 5119, 5120, 5121, 6143, 6144, 6145, 7167, 7168, 7169, 32768} {
		checkCut(t, img, cut, attempt, rec, 7168)
	}
	if _, _, err := ReadDrive(bytes.NewReader(img), 32768, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa1", DefaultLimits()); !errors.Is(err, ErrWrongAttempt) {
		t.Fatalf("the twin attempt ID: got %v, want ErrWrongAttempt", err)
	}
	bad := slices.Clone(img)
	bad[4096] ^= 1
	if _, _, err := ReadDrive(bytes.NewReader(bad), 32768, attempt, DefaultLimits()); !errors.Is(err, ErrPayloadDigest) {
		t.Fatalf("first payload byte flipped: got %v, want ErrPayloadDigest", err)
	}
}
