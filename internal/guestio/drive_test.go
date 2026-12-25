// Story: a drive is either committed and fully verifiable, or it reads as not committed.
//
// What these tests prove: a tree written with WriteDriveEntries or WriteDrive reads back
// through ReadDrive to the same record and payload and extracts to the same tree (I9,
// I13); an output larger than the device commits an overflow record that reads back with
// no payload; a tree breaking a tar rule or limit commits an invalid record that reads
// back with no payload (D32); an all-zero device, a crash at any write or sync before the record lands
// (even over a drive that held an earlier commit), a short payload, a truncated device,
// a flipped payload or record byte, a wrong attempt, a declared length past the device
// and over-limit contents are each rejected with their typed error; ReadDrive never reads
// past the device size it is given.
// How they probe: rapid-generated trees written to real sparse temp files, then mutated
// on disk (zeroing, truncation, bit flips, re-sealed records), a Device wrapper that
// fails the k-th write or sync, and a ReaderAt guard that fails any read past the end.
// What they do not prove: that a real virtio block device and the guest kernel honour
// Sync ordering; that is slice 1's VM test.
package guestio

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"pgregory.net/rapid"
)

// newDrive creates a sparse file of size bytes.
func newDrive(t fataler, dir string, size int64) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(dir, "drive"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	return f
}

// noSync is a real file whose Sync is skipped: fsync on the shared host costs tens of
// milliseconds and is unobservable inside one process. The call order is still checked
// by faultDevice; TestWriteDriveRealFile covers *os.File itself.
type noSync struct{ *os.File }

func (noSync) Sync() error { return nil }

func packed(t fataler, entries []Entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	if _, err := PackEntries(&buf, entries, DefaultLimits()); err != nil {
		t.Fatalf("pack: %v", err)
	}
	return buf.Bytes()
}

// committed writes a valid drive for a generated tree and returns its path, record and
// payload.
type committedDrive struct {
	path    string
	attempt string
	rec     Record
	payload []byte
	entries []Entry
}

func writeCommitted(t *rapid.T, dir string) committedDrive {
	entries := genTree().Draw(t, "tree")
	attempt := genAttemptID().Draw(t, "attempt")
	exit := rapid.Int32().Draw(t, "exit")
	payload := packed(t, entries)
	size := DriveSizeFor(int64(len(payload))) + int64(rapid.IntRange(0, 2).Draw(t, "spare"))*BlockSize
	f := newDrive(t, dir, size)
	defer f.Close()
	rec, err := WriteDriveEntries(noSync{f}, attempt, exit, entries, size, DefaultLimits())
	if err != nil {
		t.Fatalf("write drive: %v", err)
	}
	return committedDrive{path: f.Name(), attempt: attempt, rec: rec, payload: payload, entries: entries}
}

// Pins: I9, I13
func TestDriveRoundTrip(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		d := writeCommitted(t, dir)
		want := Record{AttemptID: d.attempt, ExitCode: d.rec.ExitCode, PayloadLen: uint64(len(d.payload)),
			PayloadSHA256: sha256.Sum256(d.payload), EntryCount: uint32(len(d.entries))}
		if d.rec != want {
			t.Fatalf("record written %+v, want %+v", d.rec, want)
		}
		rec, payload, err := readDriveFile(t, d.path, d.attempt, DefaultLimits())
		if err != nil {
			t.Fatalf("read drive: %v", err)
		}
		if rec != d.rec || !bytes.Equal(payload, d.payload) {
			t.Fatalf("read back %+v (%d bytes), wrote %+v (%d bytes)", rec, len(payload), d.rec, len(d.payload))
		}
		if err := ValidateTar(bytes.NewReader(payload), rec.EntryCount, DefaultLimits()); err != nil {
			t.Fatalf("validate: %v", err)
		}
		out := filepath.Join(dir, "out")
		if err := os.Mkdir(out, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := ExtractTar(payload, rec.EntryCount, out, DefaultLimits()); err != nil {
			t.Fatalf("extract: %v", err)
		}
		got, err := readTree(out)
		if err != nil {
			t.Fatalf("read tree: %v", err)
		}
		if diff := diffTrees(expectTree(d.entries), got); diff != "" {
			t.Fatalf("tree differs:\n%s", diff)
		}
	})
}

// Pins: I9, I13
func TestWriteDriveFromDir(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		src := filepath.Join(dir, "src")
		if err := os.Mkdir(src, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		materialize(t, src, genTree().Draw(t, "tree"))
		want, err := readTree(src)
		if err != nil {
			t.Fatalf("read src: %v", err)
		}
		var buf bytes.Buffer
		if _, err := PackDir(&buf, src, DefaultLimits()); err != nil {
			t.Fatalf("pack: %v", err)
		}
		size := DriveSizeFor(int64(buf.Len()))
		attempt := genAttemptID().Draw(t, "attempt")
		f := newDrive(t, dir, size)
		rec, err := WriteDrive(noSync{f}, attempt, 7, src, size, DefaultLimits())
		_ = f.Close()
		if err != nil || rec.Overflow() || rec.ExitCode != 7 || int(rec.EntryCount) != len(want) {
			t.Fatalf("write drive: %+v %v", rec, err)
		}
		_, payload, err := readDriveFile(t, f.Name(), attempt, DefaultLimits())
		if err != nil {
			t.Fatalf("read drive: %v", err)
		}
		out := filepath.Join(dir, "out")
		if err := os.Mkdir(out, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := ExtractTar(payload, rec.EntryCount, out, DefaultLimits()); err != nil {
			t.Fatalf("extract: %v", err)
		}
		got, err := readTree(out)
		if err != nil {
			t.Fatalf("read out: %v", err)
		}
		if diff := diffTrees(want, got); diff != "" {
			t.Fatalf("tree differs:\n%s", diff)
		}
	})
}

// Pins: I9
func TestOverflow(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		entries := genTree().Draw(t, "tree")
		payload := packed(t, entries)
		l := int64(len(payload))
		// The payload fits exactly when it is no longer than deviceSize-BlockSize.
		delta := rapid.OneOf(rapid.SampledFrom([]int64{-1, 0, 1}), rapid.Int64Range(-l, 2*BlockSize)).Draw(t, "delta")
		size := BlockSize + l + delta
		attempt := genAttemptID().Draw(t, "attempt")
		exit := rapid.Int32().Draw(t, "exit")
		f := newDrive(t, dir, size)
		rec, err := WriteDriveEntries(noSync{f}, attempt, exit, entries, size, DefaultLimits())
		_ = f.Close()
		if err != nil {
			t.Fatalf("write drive: %v", err)
		}
		if rec.Overflow() != (delta < 0) {
			t.Fatalf("size %d for %d-byte payload: overflow=%v", size, l, rec.Overflow())
		}
		got, p, err := readDriveFile(t, f.Name(), attempt, DefaultLimits())
		if err != nil {
			t.Fatalf("read drive: %v", err)
		}
		if got != rec || got.ExitCode != exit {
			t.Fatalf("read %+v, wrote %+v", got, rec)
		}
		if rec.Overflow() {
			if p != nil || rec.PayloadLen != 0 || rec.EntryCount != 0 {
				t.Fatalf("overflow record with payload: %+v, %d bytes", rec, len(p))
			}
		} else if !bytes.Equal(p, payload) {
			t.Fatalf("payload differs")
		}
	})
}

// Pins: I9
func TestAllZeroDeviceIsNotCommitted(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		size := int64(rapid.IntRange(1, 64).Draw(t, "blocks"))*BlockSize + int64(rapid.IntRange(0, BlockSize-1).Draw(t, "extra"))
		f := newDrive(t, dir, size)
		_ = f.Close()
		if _, p, err := readDriveFile(t, f.Name(), genAttemptID().Draw(t, "a"), DefaultLimits()); !errors.Is(err, ErrNotCommitted) || p != nil {
			t.Fatalf("got %v, want ErrNotCommitted", err)
		}
	})
	// A device too small for a record cannot have been committed either way.
	for _, n := range []int{0, 1, BlockSize - 1} {
		if _, _, err := ReadDrive(bytes.NewReader(make([]byte, n)), int64(n), "0123456789abcdef0123456789abcdef", DefaultLimits()); !errors.Is(err, ErrBadRecord) {
			t.Errorf("%d-byte device: got %v, want ErrBadRecord", n, err)
		}
	}
}

// faultDevice performs WriteAt and Sync on a file until call number failAt (1-based),
// which fails without effect, as does every call after it: a crash at that point.
type faultDevice struct {
	f      *os.File
	failAt int
	calls  int
	recAt  int // the call that wrote block 0 with a record, if any
}

var errInjected = errors.New("injected crash")

func (d *faultDevice) WriteAt(p []byte, off int64) (int, error) {
	d.calls++
	if d.calls >= d.failAt {
		return 0, errInjected
	}
	if off == 0 && !allZero(p) {
		d.recAt = d.calls
	}
	return d.f.WriteAt(p, off)
}

func (d *faultDevice) Sync() error {
	d.calls++
	if d.calls >= d.failAt {
		return errInjected
	}
	return nil // see noSync
}

// Pins: I9, I13
func TestCrashBeforeCommitIsNotCommitted(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		attempt := genAttemptID().Draw(t, "attempt")
		older := genTree().Draw(t, "older")
		newer := genTree().Draw(t, "newer")
		size := DriveSizeFor(int64(max(len(packed(t, older)), len(packed(t, newer)))))
		f := newDrive(t, dir, size)
		defer f.Close()
		// Count the calls a full write makes, on a throwaway copy.
		probe := &faultDevice{f: newDrive(t, t2dir(t, dir), size), failAt: 1 << 30}
		if _, err := WriteDriveEntries(probe, attempt, 0, newer, size, DefaultLimits()); err != nil {
			t.Fatalf("probe write: %v", err)
		}
		_ = probe.f.Close()

		reused := rapid.Bool().Draw(t, "reused")
		if reused {
			if _, err := WriteDriveEntries(noSync{f}, attempt, 0, older, size, DefaultLimits()); err != nil {
				t.Fatalf("older write: %v", err)
			}
		}
		failAt := rapid.IntRange(1, probe.calls).Draw(t, "failAt")
		dev := &faultDevice{f: f, failAt: failAt}
		if _, err := WriteDriveEntries(dev, attempt, 0, newer, size, DefaultLimits()); !errors.Is(err, errInjected) {
			t.Fatalf("crash at call %d of %d: got %v", failAt, probe.calls, err)
		}
		_, p, err := readDriveFile(t, f.Name(), attempt, DefaultLimits())
		switch {
		case dev.recAt != 0:
			// Only the final Sync failed: the record is in the file, and it is the new one.
			if err != nil || !bytes.Equal(p, packed(t, newer)) {
				t.Fatalf("record written, final sync failed: got %v", err)
			}
		case reused && failAt == 1:
			// The crash came before the old record was cleared: the old commit stands,
			// and its payload is untouched.
			if err != nil || !bytes.Equal(p, packed(t, older)) {
				t.Fatalf("crash before clearing: got %v, want the older commit", err)
			}
		default:
			if !errors.Is(err, ErrNotCommitted) {
				t.Fatalf("crash at call %d of %d (reused=%v): got %v, want ErrNotCommitted", failAt, probe.calls, reused, err)
			}
		}
	})
}

// t2dir makes a sibling scratch directory for a probe drive.
func t2dir(t fataler, dir string) string {
	d := filepath.Join(dir, "probe")
	if err := os.MkdirAll(d, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	return d
}

// mutateDrive applies f to the drive's bytes on disk.
func mutateDrive(t fataler, path string, f func([]byte) []byte) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := os.WriteFile(path, f(b), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// Pins: I9
func TestRecordAbsentIsNotCommitted(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		d := writeCommitted(t, dir)
		// The payload is all there; only the record never landed.
		mutateDrive(t, d.path, func(b []byte) []byte { clear(b[:BlockSize]); return b })
		if _, _, err := readDriveFile(t, d.path, d.attempt, DefaultLimits()); !errors.Is(err, ErrNotCommitted) {
			t.Fatalf("got %v, want ErrNotCommitted", err)
		}
	})
}

// Pins: I9
func TestShortPayloadFailsDigest(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		d := writeCommitted(t, dir)
		last := -1
		for i, c := range d.payload {
			if c != 0 {
				last = i
			}
		}
		if last < 0 {
			// The empty tree's payload is the all-zero end marker, which a sparse drive
			// already holds: losing it loses nothing.
			return
		}
		// Record present, payload only partly on disk: zero from some point on, a point
		// before the last non-zero byte so the bytes really change.
		from := rapid.IntRange(0, last).Draw(t, "from")
		mutateDrive(t, d.path, func(b []byte) []byte {
			clear(b[BlockSize+from : BlockSize+len(d.payload)])
			return b
		})
		if _, _, err := readDriveFile(t, d.path, d.attempt, DefaultLimits()); !errors.Is(err, ErrPayloadDigest) {
			t.Fatalf("got %v, want ErrPayloadDigest", err)
		}
	})
}

// Pins: I9
func TestTruncatedDevice(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		d := writeCommitted(t, dir)
		_, bounds := buildTar(t, itemsOf(d.entries))
		var cut int64
		switch rapid.SampledFrom([]string{"record", "boundary", "anywhere"}).Draw(t, "where") {
		case "record":
			cut = int64(rapid.IntRange(0, BlockSize-1).Draw(t, "at"))
		case "boundary":
			cut = BlockSize + int64(bounds[rapid.IntRange(0, len(bounds)-1).Draw(t, "i")])
		default:
			cut = int64(rapid.IntRange(BlockSize, BlockSize+len(d.payload)-1).Draw(t, "at"))
		}
		if err := os.Truncate(d.path, cut); err != nil {
			t.Fatalf("truncate: %v", err)
		}
		wantErr := ErrTooLarge
		if cut < BlockSize {
			wantErr = ErrBadRecord
		}
		// The reader is told the truncated size...
		if _, p, err := readDriveFile(t, d.path, d.attempt, DefaultLimits()); !errors.Is(err, wantErr) || p != nil {
			t.Fatalf("cut at %d: got %v, want %v", cut, err, wantErr)
		}
		// ...or still believes the original size and meets a short read.
		f, err := os.Open(d.path)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		defer f.Close()
		big := DriveSizeFor(int64(len(d.payload)))
		if _, _, err := ReadDrive(f, big, d.attempt, DefaultLimits()); !errors.Is(err, wantErr) {
			t.Fatalf("cut at %d, size claimed %d: got %v, want %v", cut, big, err, wantErr)
		}
	})
}

// Pins: I9
func TestFlippedPayloadByte(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		d := writeCommitted(t, dir)
		at := rapid.IntRange(0, len(d.payload)-1).Draw(t, "at")
		bit := byte(1) << rapid.IntRange(0, 7).Draw(t, "bit")
		mutateDrive(t, d.path, func(b []byte) []byte { b[BlockSize+at] ^= bit; return b })
		if _, _, err := readDriveFile(t, d.path, d.attempt, DefaultLimits()); !errors.Is(err, ErrPayloadDigest) {
			t.Fatalf("got %v, want ErrPayloadDigest", err)
		}
	})
}

// Pins: I9
func TestFlippedRecordByte(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		d := writeCommitted(t, dir)
		at := rapid.OneOf(rapid.IntRange(0, recordEnd-1), rapid.IntRange(0, BlockSize-1)).Draw(t, "at")
		bit := byte(1) << rapid.IntRange(0, 7).Draw(t, "bit")
		mutateDrive(t, d.path, func(b []byte) []byte { b[at] ^= bit; return b })
		if _, _, err := readDriveFile(t, d.path, d.attempt, DefaultLimits()); !errors.Is(err, ErrBadRecord) {
			t.Fatalf("flip at %d: got %v, want ErrBadRecord", at, err)
		}
	})
}

// Pins: I9, I13
func TestWrongAttempt(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		d := writeCommitted(t, dir)
		other := genAttemptID().Filter(func(s string) bool { return s != d.attempt }).Draw(t, "other")
		if rapid.Bool().Draw(t, "malformed") {
			other = rapid.SampledFrom([]string{"", "X", d.attempt[:31], d.attempt + "0"}).Draw(t, "bad")
		}
		if _, p, err := readDriveFile(t, d.path, other, DefaultLimits()); !errors.Is(err, ErrWrongAttempt) || p != nil {
			t.Fatalf("got %v, want ErrWrongAttempt", err)
		}
	})
}

// Pins: I9
func TestDeclaredLengthPastDevice(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		d := writeCommitted(t, dir)
		fi, err := os.Stat(d.path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		capacity := uint64(fi.Size() - BlockSize)
		declared := rapid.OneOf(rapid.SampledFrom([]uint64{capacity + 1, 1<<63 - 1, 1 << 63, 1<<64 - 1}),
			rapid.Uint64Range(capacity+1, capacity+1<<40)).Draw(t, "declared")
		mutateDrive(t, d.path, func(b []byte) []byte {
			binary.BigEndian.PutUint64(b[offLen:], declared)
			reseal(b)
			return b
		})
		if _, _, err := readDriveFile(t, d.path, d.attempt, DefaultLimits()); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("declared %d of %d: got %v, want ErrTooLarge", declared, capacity, err)
		}
	})
}

// Pins: I9
func TestDriveLimits(t *testing.T) {
	parent := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		dir, done := scratch(t, parent, "d")
		defer done()
		d := writeCommitted(t, dir)
		tight := limitsFor(d.entries)
		if _, _, err := readDriveFile(t, d.path, d.attempt, tight); err != nil {
			t.Fatalf("at the limit %+v: %v", tight, err)
		}
		if tight.MaxEntries == 0 {
			return
		}
		tight.MaxEntries--
		if _, _, err := readDriveFile(t, d.path, d.attempt, tight); !errors.Is(err, ErrLimit) {
			t.Fatalf("one past %+v: got %v, want ErrLimit", tight, err)
		}
	})
}

func TestWriteDriveRefusesInvalidTreeWithoutCommitting(t *testing.T) {
	dir := t.TempDir()
	attempt := "0123456789abcdef0123456789abcdef"
	for name, entries := range map[string][]Entry{
		"escape":    {{Name: "../x"}},
		"duplicate": {{Name: "a"}, {Name: "a"}},
	} {
		f := newDrive(t, dir, DriveSizeFor(1<<20))
		if _, err := WriteDriveEntries(f, attempt, 0, entries, DriveSizeFor(1<<20), DefaultLimits()); !errors.Is(err, ErrTarInvalid) {
			t.Errorf("%s: got %v, want ErrTarInvalid", name, err)
		}
		_ = f.Close()
		if _, _, err := readDriveFile(t, f.Name(), attempt, DefaultLimits()); !errors.Is(err, ErrNotCommitted) {
			t.Errorf("%s: drive reads %v, want ErrNotCommitted", name, err)
		}
	}
	f := newDrive(t, dir, DriveSizeFor(1<<20))
	for _, bad := range []string{"", "ABCDEF0123456789abcdef0123456789"} {
		if _, err := WriteDriveEntries(f, bad, 0, nil, DriveSizeFor(1<<20), DefaultLimits()); !errors.Is(err, ErrBadRecord) {
			t.Errorf("attempt %q: got %v, want ErrBadRecord", bad, err)
		}
	}
}

// Pins: I9, D32. A tree that breaks a tar rule or a limit (a symlink, a FIFO, too many
// entries) is committed as an invalid record with no payload, over a drive that may hold
// an earlier commit and a partly written payload; it reads back as that record, and the
// error names the cause.
func TestWriteDriveCommitsInvalidForABadTree(t *testing.T) {
	parent := t.TempDir()
	attempt := "0123456789abcdef0123456789abcdef"
	rapid.Check(t, func(t *rapid.T) {
		src, done := scratch(t, parent, "src")
		defer done()
		entries := genTree().Draw(t, "tree")
		for _, e := range entries {
			p := filepath.Join(src, filepath.FromSlash(e.Name))
			if e.Dir {
				if err := os.MkdirAll(p, 0o755); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, e.Data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		lim := DefaultLimits()
		bad := rapid.SampledFrom([]string{"symlink", "fifo", "dangling", "limit"}).Draw(t, "bad")
		var want error = ErrTarInvalid
		switch bad {
		case "symlink":
			if err := os.Symlink("/etc/passwd", filepath.Join(src, "ZZ-link")); err != nil {
				t.Fatal(err)
			}
		case "dangling":
			if err := os.Symlink("nowhere", filepath.Join(src, "AA-link")); err != nil {
				t.Fatal(err)
			}
		case "fifo":
			if err := syscall.Mkfifo(filepath.Join(src, "M-fifo"), 0o644); err != nil {
				t.Fatal(err)
			}
		case "limit":
			if err := os.WriteFile(filepath.Join(src, "EXTRA"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			lim.MaxEntries = len(entries) // one fewer than the tree now holds
			want = ErrLimit
		}
		dir, ddone := scratch(t, parent, "drv")
		defer ddone()
		size := DriveSizeFor(1 << 20)
		f := newDrive(t, dir, size)
		// An earlier commit on the same drive must not survive.
		if _, err := WriteDriveEntries(f, attempt, 9, []Entry{{Name: "old", Data: []byte("old")}}, size, DefaultLimits()); err != nil {
			t.Fatal(err)
		}
		exit := rapid.Int32().Draw(t, "exit")
		rec, err := WriteDrive(f, attempt, exit, src, size, lim)
		_ = f.Close()
		if !errors.Is(err, ErrOutputRejected) || !errors.Is(err, want) {
			t.Fatalf("%s: got %v, want ErrOutputRejected wrapping %v", bad, err, want)
		}
		wantRec := Record{AttemptID: attempt, Flags: FlagInvalid, ExitCode: exit}
		if rec != wantRec {
			t.Fatalf("%s: wrote %+v, want %+v", bad, rec, wantRec)
		}
		got, payload, err := readDriveFile(t, f.Name(), attempt, DefaultLimits())
		if err != nil || payload != nil || got != wantRec || !got.Invalid() {
			t.Fatalf("%s: read back %+v payload=%v err=%v; want %+v and no payload", bad, got, payload != nil, err, wantRec)
		}
	})
}

func TestWriteOverflowAndEmptyOutput(t *testing.T) {
	dir := t.TempDir()
	attempt := "0123456789abcdef0123456789abcdef"
	f := newDrive(t, dir, DriveSizeFor(0))
	rec, err := WriteOverflow(f, attempt, 3)
	_ = f.Close()
	if err != nil || !rec.Overflow() {
		t.Fatalf("write overflow: %+v %v", rec, err)
	}
	if got, p, err := readDriveFile(t, f.Name(), attempt, DefaultLimits()); err != nil || p != nil || got != rec {
		t.Fatalf("read overflow: %+v %v %v", got, p != nil, err)
	}
	// A valid empty output: a committed record over an empty tar stream (the end marker).
	size := DriveSizeFor(1024)
	g := newDrive(t, t.TempDir(), size)
	rec, err = WriteDriveEntries(g, attempt, 0, nil, size, Limits{})
	_ = g.Close()
	if err != nil || rec.Overflow() || rec.PayloadLen != 1024 || rec.EntryCount != 0 {
		t.Fatalf("empty output: %+v %v", rec, err)
	}
	if _, p, err := readDriveFile(t, g.Name(), attempt, Limits{}); err != nil || len(p) != 1024 {
		t.Fatalf("read empty output: %d bytes, %v", len(p), err)
	}
}

// The *os.File path, real fsync included.
func TestWriteDriveRealFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	materialize(t, src, []Entry{{Name: "out/result.txt", Mode: 0o644, Data: []byte("42\n")}, {Name: "empty", Mode: 0o600}})
	attempt := "0123456789abcdef0123456789abcdef"
	size := DriveSizeFor(1 << 16)
	f := newDrive(t, dir, size)
	rec, err := WriteDrive(f, attempt, 0, src, size, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// Entries: out, out/result.txt, empty.
	if rec.EntryCount != 3 || rec.Overflow() {
		t.Fatalf("record %+v", rec)
	}
	got, p, err := readDriveFile(t, f.Name(), attempt, DefaultLimits())
	if err != nil || got != rec || uint64(len(p)) != rec.PayloadLen {
		t.Fatalf("read: %+v %v", got, err)
	}
}

func TestDriveSizeFor(t *testing.T) {
	// One record block plus the payload rounded up to whole blocks.
	cases := map[int64]int64{-5: 4096, 0: 4096, 1: 8192, 4095: 8192, 4096: 8192, 4097: 12288, 1 << 20: 4096 + 1<<20}
	for in, want := range cases {
		if got := DriveSizeFor(in); got != want {
			t.Errorf("DriveSizeFor(%d) = %d, want %d", in, got, want)
		}
	}
}

func Example_driveSizes() {
	fmt.Println(DriveSizeFor(0), DriveSizeFor(1024))
	// Output: 4096 8192
}
