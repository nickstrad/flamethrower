package guestio

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
)

// BlockSize is the size of the commit record and the unit the payload is padded to.
const BlockSize = 4096

// FlagOverflow marks a record committed because the output did not fit the device. Such
// a record carries no payload: PayloadLen and EntryCount are 0 and PayloadSHA256 is zero.
const FlagOverflow uint32 = 1

// FlagInvalid marks a record committed because /work/out broke the tar rules (a link,
// device, FIFO, socket or other special file, or a tree past the limits): the guest
// refuses to pack it and says so instead of committing nothing (PLAN.md D32). Like an
// overflow record it carries no payload. A reader that predates this flag rejects the
// record as an unknown flag (ErrBadRecord), which the agent also classifies
// output_invalid, so the format version does not change.
const FlagInvalid uint32 = 2

// knownFlags is every flag bit this package reads and writes.
const knownFlags = FlagOverflow | FlagInvalid

// FormatVersion is the only record format version this package reads and writes.
const FormatVersion uint32 = 1

// recordMagic opens every commit record.
var recordMagic = [8]byte{'F', 'L', 'A', 'M', 'E', 'D', 'R', 'V'}

// Record layout inside block 0 (big-endian), followed by zeros to BlockSize:
//
//	[0:8)     magic "FLAMEDRV"
//	[8:12)    format version
//	[12:28)   attempt ID, 16 raw bytes
//	[28:32)   flags
//	[32:36)   exit code (int32, two's complement)
//	[36:44)   payload length
//	[44:76)   payload SHA-256
//	[76:80)   entry count
//	[80:112)  SHA-256 of bytes [0:80)
const (
	offVersion  = 8
	offAttempt  = 12
	offFlags    = 28
	offExit     = 32
	offLen      = 36
	offDigest   = 44
	offCount    = 76
	offChecksum = 80
	recordEnd   = 112
)

// Typed errors. Callers test with errors.Is; every error this package returns for bad
// input wraps exactly one of them.
var (
	// ErrNotCommitted: block 0 is all zero, so the writer never committed.
	ErrNotCommitted = errors.New("guestio: drive not committed")
	// ErrBadRecord: block 0 is not a valid commit record (size, checksum, magic,
	// version, flags, field consistency or trailing bytes), or the device cannot hold one.
	ErrBadRecord = errors.New("guestio: bad commit record")
	// ErrWrongAttempt: the record names a different attempt than the reader expected.
	ErrWrongAttempt = errors.New("guestio: commit record for another attempt")
	// ErrPayloadDigest: the declared payload does not hash to the declared digest.
	ErrPayloadDigest = errors.New("guestio: payload digest mismatch")
	// ErrTooLarge: the payload does not fit the device (declared length past the end,
	// or the device is shorter than it claims).
	ErrTooLarge = errors.New("guestio: payload does not fit the device")
	// ErrTarInvalid: the tar stream breaks a tar rule, is truncated, or does not hold
	// exactly the declared number of entries.
	ErrTarInvalid = errors.New("guestio: invalid tar stream")
	// ErrLimit: the tar stream exceeds Limits (entry count, path length, total bytes).
	ErrLimit = errors.New("guestio: tar stream exceeds limits")
)

// Record is the commit record in block 0.
type Record struct {
	AttemptID     string // 32 lowercase hex digits; stored as 16 raw bytes
	Flags         uint32
	ExitCode      int32
	PayloadLen    uint64 // unpadded tar length in bytes
	PayloadSHA256 [32]byte
	EntryCount    uint32
}

// Overflow reports whether the record carries FlagOverflow.
func (r Record) Overflow() bool { return r.Flags&FlagOverflow != 0 }

// Invalid reports whether the record carries FlagInvalid.
func (r Record) Invalid() bool { return r.Flags&FlagInvalid != 0 }

// NoPayload reports whether the record is one of the payload-less kinds (overflow or
// invalid).
func (r Record) NoPayload() bool { return r.Flags&knownFlags != 0 }

// parseAttemptID turns 32 lowercase hex digits into 16 raw bytes.
func parseAttemptID(s string) ([16]byte, error) {
	var out [16]byte
	if len(s) != 32 {
		return out, fmt.Errorf("attempt ID %q: want 32 lowercase hex digits", s)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return out, fmt.Errorf("attempt ID %q: want 32 lowercase hex digits", s)
		}
	}
	if _, err := hex.Decode(out[:], []byte(s)); err != nil {
		return out, fmt.Errorf("attempt ID %q: %v", s, err)
	}
	return out, nil
}

// check enforces the field rules shared by EncodeRecord and DecodeRecord.
func (r Record) check() error {
	if r.Flags&^knownFlags != 0 {
		return fmt.Errorf("unknown flag bits %#x", r.Flags&^knownFlags)
	}
	if r.Overflow() && r.Invalid() {
		return errors.New("a record is overflow or invalid, not both")
	}
	if r.NoPayload() && (r.PayloadLen != 0 || r.EntryCount != 0 || r.PayloadSHA256 != [32]byte{}) {
		return errors.New("an overflow or invalid record must have no payload, no entries and a zero digest")
	}
	return nil
}

// EncodeRecord returns the BlockSize-byte block 0 for r. It fails with ErrBadRecord if
// the attempt ID is malformed, a flag bit is unknown, both flags are set, or an overflow
// or invalid record declares a payload.
func EncodeRecord(r Record) ([]byte, error) {
	id, err := parseAttemptID(r.AttemptID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRecord, err)
	}
	if err := r.check(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadRecord, err)
	}
	b := make([]byte, BlockSize)
	copy(b[0:], recordMagic[:])
	binary.BigEndian.PutUint32(b[offVersion:], FormatVersion)
	copy(b[offAttempt:], id[:])
	binary.BigEndian.PutUint32(b[offFlags:], r.Flags)
	binary.BigEndian.PutUint32(b[offExit:], uint32(r.ExitCode))
	binary.BigEndian.PutUint64(b[offLen:], r.PayloadLen)
	copy(b[offDigest:], r.PayloadSHA256[:])
	binary.BigEndian.PutUint32(b[offCount:], r.EntryCount)
	sum := sha256.Sum256(b[:offChecksum])
	copy(b[offChecksum:], sum[:])
	return b, nil
}

// DecodeRecord parses block 0. An all-zero block is ErrNotCommitted; anything else that
// is not exactly what EncodeRecord would produce is ErrBadRecord. A successful decode
// re-encodes to the same bytes.
func DecodeRecord(block []byte) (Record, error) {
	if len(block) != BlockSize {
		return Record{}, fmt.Errorf("%w: block is %d bytes, want %d", ErrBadRecord, len(block), BlockSize)
	}
	if allZero(block) {
		return Record{}, ErrNotCommitted
	}
	sum := sha256.Sum256(block[:offChecksum])
	if !bytes.Equal(sum[:], block[offChecksum:recordEnd]) {
		return Record{}, fmt.Errorf("%w: checksum mismatch", ErrBadRecord)
	}
	if !bytes.Equal(block[:offVersion], recordMagic[:]) {
		return Record{}, fmt.Errorf("%w: bad magic", ErrBadRecord)
	}
	if v := binary.BigEndian.Uint32(block[offVersion:]); v != FormatVersion {
		return Record{}, fmt.Errorf("%w: format version %d, want %d", ErrBadRecord, v, FormatVersion)
	}
	if !allZero(block[recordEnd:]) {
		return Record{}, fmt.Errorf("%w: non-zero bytes after the record", ErrBadRecord)
	}
	r := Record{
		AttemptID:  hex.EncodeToString(block[offAttempt:offFlags]),
		Flags:      binary.BigEndian.Uint32(block[offFlags:]),
		ExitCode:   int32(binary.BigEndian.Uint32(block[offExit:])),
		PayloadLen: binary.BigEndian.Uint64(block[offLen:]),
		EntryCount: binary.BigEndian.Uint32(block[offCount:]),
	}
	copy(r.PayloadSHA256[:], block[offDigest:offCount])
	if err := r.check(); err != nil {
		return Record{}, fmt.Errorf("%w: %v", ErrBadRecord, err)
	}
	return r, nil
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}
