package guestio

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
)

// Device is what a drive is written through: *os.File (a sparse file on the host, or
// /dev/vdb in the guest) satisfies it.
type Device interface {
	io.WriterAt
	Sync() error
}

// DriveSizeFor returns the device size for a payload of up to payloadMax bytes: one
// record block plus payloadMax rounded up to a whole block.
func DriveSizeFor(payloadMax int64) int64 {
	if payloadMax < 0 {
		payloadMax = 0
	}
	return BlockSize + (payloadMax+BlockSize-1)/BlockSize*BlockSize
}

// errNoSpace is returned by driveWriter when the payload would pass the device's end.
var errNoSpace = errors.New("guestio: payload area full")

// driveWriter appends to the payload area starting at BlockSize, hashing as it goes.
type driveWriter struct {
	dev io.WriterAt
	n   int64
	cap int64
	h   hash.Hash
}

func (w *driveWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.cap-w.n {
		return 0, errNoSpace
	}
	n, err := w.dev.WriteAt(p, BlockSize+w.n)
	w.h.Write(p[:n])
	w.n += int64(n)
	return n, err
}

// ErrOutputRejected is returned by WriteDrive together with a committed record: the
// tree broke a tar rule or a limit, so the drive now holds an invalid record (FlagInvalid,
// no payload). It wraps the ErrTarInvalid or ErrLimit that named the cause. It is the only
// error this package returns alongside a committed record.
var ErrOutputRejected = errors.New("guestio: output rejected, committed as invalid")

// WriteDrive packs srcDir (as PackDir) into the payload area, syncs, then writes and
// syncs the commit record. If the tar stream does not fit in deviceSize-BlockSize it
// commits an overflow record (FlagOverflow, no payload) instead. If the tree breaks a tar
// rule or a limit (a link or special file in /work/out, PLAN.md D32) it commits an
// invalid record (FlagInvalid, no payload) and returns it with an error wrapping
// ErrOutputRejected and the cause. Block 0 is zeroed and synced before the payload is
// written, so a crash at any point before the final sync leaves the drive "not
// committed". It returns the record written.
func WriteDrive(dev Device, attemptID string, exitCode int32, srcDir string, deviceSize int64, lim Limits) (Record, error) {
	rec, err := writeDrive(dev, attemptID, exitCode, deviceSize, func(w io.Writer) (uint32, error) {
		return PackDir(w, srcDir, lim)
	})
	if errors.Is(err, ErrTarInvalid) || errors.Is(err, ErrLimit) {
		inv := Record{AttemptID: attemptID, Flags: FlagInvalid, ExitCode: exitCode}
		if cerr := commit(dev, inv); cerr != nil {
			return Record{}, cerr
		}
		return inv, fmt.Errorf("%w: %w", ErrOutputRejected, err)
	}
	return rec, err
}

// WriteDriveEntries is WriteDrive for an in-memory tree (PackEntries order and rules),
// except that a tar rule or limit failure commits nothing: the host builds input drives
// this way, and a bad input is the host's error, not the guest's.
func WriteDriveEntries(dev Device, attemptID string, exitCode int32, entries []Entry, deviceSize int64, lim Limits) (Record, error) {
	return writeDrive(dev, attemptID, exitCode, deviceSize, func(w io.Writer) (uint32, error) {
		return PackEntries(w, entries, lim)
	})
}

// WriteOverflow commits an overflow record (no payload) directly. flame-init can use it
// when it decides an output is unacceptable for a reason other than device space.
func WriteOverflow(dev Device, attemptID string, exitCode int32) (Record, error) {
	rec := Record{AttemptID: attemptID, Flags: FlagOverflow, ExitCode: exitCode}
	return rec, commit(dev, rec)
}

func writeDrive(dev Device, attemptID string, exitCode int32, deviceSize int64, pack func(io.Writer) (uint32, error)) (Record, error) {
	if _, err := parseAttemptID(attemptID); err != nil {
		return Record{}, fmt.Errorf("guestio: write drive: %w: %v", ErrBadRecord, err)
	}
	if deviceSize < BlockSize {
		return Record{}, fmt.Errorf("guestio: write drive: %w: device of %d bytes cannot hold a record", ErrTooLarge, deviceSize)
	}
	// Un-commit first: whatever block 0 held must not vouch for the new payload.
	if _, err := dev.WriteAt(make([]byte, BlockSize), 0); err != nil {
		return Record{}, fmt.Errorf("guestio: write drive: clear record: %w", err)
	}
	if err := dev.Sync(); err != nil {
		return Record{}, fmt.Errorf("guestio: write drive: sync: %w", err)
	}
	w := &driveWriter{dev: dev, cap: deviceSize - BlockSize, h: sha256.New()}
	count, err := pack(w)
	if errors.Is(err, errNoSpace) {
		rec := Record{AttemptID: attemptID, Flags: FlagOverflow, ExitCode: exitCode}
		return rec, commit(dev, rec)
	}
	if err != nil {
		return Record{}, err
	}
	// Zero-pad the payload to a whole block (or to the device's end).
	end := BlockSize + w.n
	padEnd := DriveSizeFor(w.n)
	if padEnd > deviceSize {
		padEnd = deviceSize
	}
	if padEnd > end {
		if _, err := dev.WriteAt(make([]byte, padEnd-end), end); err != nil {
			return Record{}, fmt.Errorf("guestio: write drive: pad: %w", err)
		}
	}
	if err := dev.Sync(); err != nil {
		return Record{}, fmt.Errorf("guestio: write drive: sync payload: %w", err)
	}
	rec := Record{AttemptID: attemptID, ExitCode: exitCode, PayloadLen: uint64(w.n), EntryCount: count}
	copy(rec.PayloadSHA256[:], w.h.Sum(nil))
	return rec, commit(dev, rec)
}

// commit writes and syncs block 0.
func commit(dev Device, rec Record) error {
	block, err := EncodeRecord(rec)
	if err != nil {
		return fmt.Errorf("guestio: commit: %w", err)
	}
	if _, err := dev.WriteAt(block, 0); err != nil {
		return fmt.Errorf("guestio: commit: %w", err)
	}
	if err := dev.Sync(); err != nil {
		return fmt.Errorf("guestio: commit: sync: %w", err)
	}
	return nil
}

// ReadDrive verifies a drive of deviceSize bytes and returns its record and its tar
// payload (unpadded). Order: block 0 must decode (ErrNotCommitted, ErrBadRecord) and
// name wantAttempt (ErrWrongAttempt); an overflow or invalid record is returned with a
// nil payload and a nil error (the caller reads its flag); the declared length must fit the device (ErrTooLarge); the payload
// must hash to the declared digest (ErrPayloadDigest); the tar stream must pass
// ValidateTar with the declared entry count (ErrTarInvalid, ErrLimit). The padding after
// the payload is not inspected. Read errors other than a short read are returned
// wrapped but untyped.
func ReadDrive(r io.ReaderAt, deviceSize int64, wantAttempt string, lim Limits) (Record, []byte, error) {
	if deviceSize < BlockSize {
		return Record{}, nil, fmt.Errorf("guestio: read drive: %w: device of %d bytes has no record block", ErrBadRecord, deviceSize)
	}
	block := make([]byte, BlockSize)
	if n, err := r.ReadAt(block, 0); n < BlockSize {
		if err == nil || errors.Is(err, io.EOF) {
			return Record{}, nil, fmt.Errorf("guestio: read drive: %w: short record block (%d bytes)", ErrBadRecord, n)
		}
		return Record{}, nil, fmt.Errorf("guestio: read drive: %w", err)
	}
	rec, err := DecodeRecord(block)
	if err != nil {
		return Record{}, nil, fmt.Errorf("guestio: read drive: %w", err)
	}
	if rec.AttemptID != wantAttempt {
		return Record{}, nil, fmt.Errorf("guestio: read drive: %w: record names %s, want %q", ErrWrongAttempt, rec.AttemptID, wantAttempt)
	}
	if rec.NoPayload() {
		return rec, nil, nil
	}
	if rec.PayloadLen > uint64(deviceSize-BlockSize) || rec.PayloadLen > math.MaxInt {
		return Record{}, nil, fmt.Errorf("guestio: read drive: %w: declared %d bytes, device holds %d", ErrTooLarge, rec.PayloadLen, deviceSize-BlockSize)
	}
	payload := make([]byte, int(rec.PayloadLen))
	if n, err := r.ReadAt(payload, BlockSize); n < len(payload) {
		if err == nil || errors.Is(err, io.EOF) {
			return Record{}, nil, fmt.Errorf("guestio: read drive: %w: device ends %d bytes into a %d-byte payload", ErrTooLarge, n, len(payload))
		}
		return Record{}, nil, fmt.Errorf("guestio: read drive: %w", err)
	}
	if sha256.Sum256(payload) != rec.PayloadSHA256 {
		return Record{}, nil, fmt.Errorf("guestio: read drive: %w", ErrPayloadDigest)
	}
	if err := ValidateTar(bytes.NewReader(payload), rec.EntryCount, lim); err != nil {
		return Record{}, nil, fmt.Errorf("guestio: read drive: %w", err)
	}
	return rec, payload, nil
}
