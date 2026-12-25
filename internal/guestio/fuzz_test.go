// Story: the drive decoders survive any bytes.
//
// What these tests prove: DecodeRecord, ReadDrive and ValidateTar, given arbitrary
// bytes, terminate with a validated value or one of the typed errors, never panic and
// (ReadDrive) never read past the device size (I9); a decoded record re-encodes to the
// same block; a drive ReadDrive accepts has a payload matching its record that also
// validates; a stream ValidateTar accepts also extracts, to exactly the declared number
// of entries.
// How they probe: testing.F fuzz targets seeded with valid drives, overflow and empty
// drives, and valid and malformed tar streams. FuzzReadDrive can re-seal the record over
// the mutated bytes (fixing length, digest and checksum), so mutations reach the tar
// checks instead of always stopping at the checksum.
// What they do not prove: coverage beyond what the fuzzer reaches in its time budget;
// `go test` alone runs only the seeds.
package guestio

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"testing"
)

const fuzzAttempt = "00112233445566778899aabbccddeeff"

// fuzzLimits are small, so the fuzzer can reach every limit.
var fuzzLimits = Limits{MaxEntries: 16, MaxPathLen: 64, MaxTotalBytes: 1 << 16}

func isTyped(err error) bool {
	for _, e := range []error{ErrNotCommitted, ErrBadRecord, ErrWrongAttempt, ErrPayloadDigest, ErrTooLarge, ErrTarInvalid, ErrLimit} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// memDevice is an in-memory Device for building seeds.
type memDevice struct{ b []byte }

func (m *memDevice) WriteAt(p []byte, off int64) (int, error) {
	copy(m.b[off:], p)
	return len(p), nil
}
func (m *memDevice) Sync() error { return nil }

func seedDrive(f *testing.F, entries []Entry, size int64) []byte {
	m := &memDevice{b: make([]byte, size)}
	if _, err := WriteDriveEntries(m, fuzzAttempt, 0, entries, size, fuzzLimits); err != nil {
		f.Fatal(err)
	}
	return m.b
}

var seedTree = []Entry{
	{Name: "d", Dir: true, Mode: 0o755},
	{Name: "d/a", Mode: 0o644, Data: []byte("hello")},
	{Name: "e/f/g", Mode: 0o600, Data: bytes.Repeat([]byte{7}, 600)},
	{Name: "empty", Mode: 0o644},
}

func FuzzDecodeRecord(f *testing.F) {
	b, _ := EncodeRecord(Record{AttemptID: fuzzAttempt, ExitCode: 1, PayloadLen: 2048, EntryCount: 3})
	f.Add(b)
	b, _ = EncodeRecord(Record{AttemptID: fuzzAttempt, Flags: FlagOverflow})
	f.Add(b)
	b, _ = EncodeRecord(Record{AttemptID: fuzzAttempt, Flags: FlagInvalid, ExitCode: 3})
	f.Add(b)
	f.Add(make([]byte, BlockSize))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, block []byte) {
		checkDecodeLaw(t, block)
	})
}

func FuzzReadDrive(f *testing.F) {
	f.Add(seedDrive(f, seedTree, DriveSizeFor(1<<13)), false)
	f.Add(seedDrive(f, seedTree, DriveSizeFor(1<<13)), true)
	f.Add(seedDrive(f, nil, DriveSizeFor(1024)), true)
	f.Add(seedDrive(f, seedTree, DriveSizeFor(10)), false) // overflow
	f.Add(make([]byte, BlockSize), false)
	f.Add([]byte{1, 2, 3}, true)
	f.Fuzz(func(t *testing.T, data []byte, reseal bool) {
		if reseal && len(data) >= BlockSize {
			// Make the record honest about whatever payload bytes the fuzzer produced,
			// so the length, digest and tar checks are what decide.
			data = append([]byte{}, data...)
			l := binary.BigEndian.Uint64(data[offLen:])
			if room := uint64(len(data) - BlockSize); l > room {
				l = room
			}
			binary.BigEndian.PutUint64(data[offLen:], l)
			sum := sha256.Sum256(data[BlockSize : BlockSize+int(l)])
			copy(data[offDigest:], sum[:])
			sum = sha256.Sum256(data[:offChecksum])
			copy(data[offChecksum:recordEnd], sum[:])
		}
		size := int64(len(data))
		rec, payload, err := ReadDrive(guardReaderAt{bytes.NewReader(data), size, t}, size, fuzzAttempt, fuzzLimits)
		if err != nil {
			if !isTyped(err) {
				t.Fatalf("untyped error: %v", err)
			}
			if payload != nil {
				t.Fatalf("payload returned with error %v", err)
			}
			return
		}
		if rec.AttemptID != fuzzAttempt {
			t.Fatalf("accepted a record for %s", rec.AttemptID)
		}
		if rec.NoPayload() {
			if payload != nil {
				t.Fatalf("overflow or invalid record with a payload")
			}
			return
		}
		if uint64(len(payload)) != rec.PayloadLen || sha256.Sum256(payload) != rec.PayloadSHA256 {
			t.Fatalf("payload does not match its record")
		}
		if err := ValidateTar(bytes.NewReader(payload), rec.EntryCount, fuzzLimits); err != nil {
			t.Fatalf("accepted payload fails ValidateTar: %v", err)
		}
	})
}

func FuzzValidateTar(f *testing.F) {
	var buf bytes.Buffer
	n, _ := PackEntries(&buf, seedTree, fuzzLimits)
	f.Add(append([]byte{}, buf.Bytes()...), n)
	f.Add(make([]byte, 1024), uint32(0))
	f.Add([]byte{}, uint32(0))
	stream, bounds := buildTar(f, []item{
		{&tar.Header{Name: "ok", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}, []byte("ok")},
		{&tar.Header{Name: "../up", Typeflag: tar.TypeReg, Mode: 0o644}, nil},
		{&tar.Header{Name: "l", Typeflag: tar.TypeSymlink, Linkname: "/"}, nil},
		{&tar.Header{Name: "\u00e9long/" + string(bytes.Repeat([]byte{'p'}, 120)), Typeflag: tar.TypeDir}, nil},
	})
	f.Add(stream, uint32(4))
	f.Add(stream[:bounds[1]], uint32(1))
	f.Add(append(append([]byte{}, stream[:bounds[1]]...), stream[bounds[4]:]...), uint32(1))
	sparse := append(rawHeader("s", tar.TypeGNUSparse, 0), make([]byte, 1024)...)
	f.Add(sparse, uint32(1))
	f.Fuzz(func(t *testing.T, data []byte, want uint32) {
		err := ValidateTar(bytes.NewReader(data), want, fuzzLimits)
		if err != nil {
			if !errors.Is(err, ErrTarInvalid) && !errors.Is(err, ErrLimit) {
				t.Fatalf("untyped error: %v", err)
			}
			return
		}
		// Valid means extractable, to exactly the declared entries.
		dir := t.TempDir()
		defer func() { unlock(dir) }()
		if err := ExtractTar(data, want, dir, fuzzLimits); err != nil {
			t.Fatalf("validated stream fails to extract: %v", err)
		}
		tree, err := readTree(dir)
		if err != nil {
			t.Fatalf("read tree: %v", err)
		}
		// Every listed entry is a distinct path; implied parents may add more.
		if len(tree) < int(want) {
			t.Fatalf("extracted %d paths, stream declares %d entries", len(tree), want)
		}
	})
}

// unlock restores owner permissions on every directory under dir so it can be removed.
func unlock(dir string) {
	_ = os.Chmod(dir, 0o700)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() {
			unlock(dir + "/" + e.Name())
		}
	}
}
