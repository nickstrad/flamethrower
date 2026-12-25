// Story: the commit record in block 0 is an exact, self-checking encoding.
//
// What these tests prove: every valid record encodes to one BlockSize block that decodes
// to the same record (I9); an all-zero block is ErrNotCommitted; any other block either
// decodes to a record that re-encodes to the very same bytes or is ErrBadRecord, so no
// two blocks mean the same record and nothing unchecked slips through; each named field
// rule (magic, version, unknown flags, both flags at once, an overflow or invalid record
// with a payload, trailing bytes, attempt ID shape) is enforced on both encode and decode.
// How they probe: rapid generators for valid records, for arbitrary blocks, and for
// near-valid blocks (a valid encoding with bytes mutated, with and without a recomputed
// checksum, so the checks behind the checksum are reached), plus named examples.
// What they do not prove: anything about the payload; drive_test.go covers that.
package guestio

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"testing"

	"pgregory.net/rapid"
)

func genRecord() *rapid.Generator[Record] {
	return rapid.Custom(func(t *rapid.T) Record {
		r := Record{
			AttemptID: genAttemptID().Draw(t, "attempt"),
			ExitCode:  rapid.Int32().Draw(t, "exit"),
		}
		switch rapid.IntRange(0, 2).Draw(t, "kind") {
		case 1:
			r.Flags = FlagOverflow
			return r
		case 2:
			r.Flags = FlagInvalid // D32: /work/out broke the tar rules
			return r
		}
		r.PayloadLen = rapid.OneOf(rapid.SampledFrom([]uint64{0, 1024, 1<<64 - 1}), rapid.Uint64()).Draw(t, "len")
		r.EntryCount = rapid.Uint32().Draw(t, "count")
		copy(r.PayloadSHA256[:], rapid.SliceOfN(rapid.Byte(), 32, 32).Draw(t, "digest"))
		return r
	})
}

// reseal recomputes the record checksum over a mutated block.
func reseal(b []byte) {
	sum := sha256.Sum256(b[:offChecksum])
	copy(b[offChecksum:recordEnd], sum[:])
}

// Pins: I9
func TestRecordRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r := genRecord().Draw(t, "record")
		b, err := EncodeRecord(r)
		if err != nil {
			t.Fatalf("encode %+v: %v", r, err)
		}
		if len(b) != BlockSize {
			t.Fatalf("encoded %d bytes, want %d", len(b), BlockSize)
		}
		got, err := DecodeRecord(b)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if got != r {
			t.Fatalf("round trip: got %+v, want %+v", got, r)
		}
	})
}

// checkDecodeLaw is the decoder law of I9: a typed error, or a value that re-encodes to
// exactly the input.
func checkDecodeLaw(t interface{ Fatalf(string, ...any) }, b []byte) {
	r, err := DecodeRecord(b)
	if err != nil {
		if !errors.Is(err, ErrBadRecord) && !errors.Is(err, ErrNotCommitted) {
			t.Fatalf("untyped error %v", err)
		}
		if errors.Is(err, ErrNotCommitted) && !(len(b) == BlockSize && allZero(b)) {
			t.Fatalf("ErrNotCommitted for a block that is not all zero")
		}
		return
	}
	again, err := EncodeRecord(r)
	if err != nil {
		t.Fatalf("decoded %+v does not re-encode: %v", r, err)
	}
	if !bytes.Equal(again, b) {
		t.Fatalf("decoded %+v re-encodes to different bytes", r)
	}
}

// Pins: I9
func TestDecodeArbitraryBlock(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.SampledFrom([]int{0, 1, BlockSize - 1, BlockSize, BlockSize, BlockSize, BlockSize + 1}).Draw(t, "n")
		b := fill(rapid.Uint64().Draw(t, "seed"), n)
		if n >= recordEnd && rapid.Bool().Draw(t, "magic") {
			copy(b, recordMagic[:])
			binary.BigEndian.PutUint32(b[offVersion:], FormatVersion)
			reseal(b)
		}
		checkDecodeLaw(t, b)
	})
}

// Pins: I9
func TestDecodeNearValidBlock(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		b, err := EncodeRecord(genRecord().Draw(t, "record"))
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		orig := append([]byte{}, b...)
		k := rapid.IntRange(1, 4).Draw(t, "mutations")
		for i := 0; i < k; i++ {
			// Favour the record fields, but reach the trailing zeros too.
			pos := rapid.OneOf(rapid.IntRange(0, recordEnd-1), rapid.IntRange(0, BlockSize-1)).Draw(t, "pos")
			b[pos] ^= byte(rapid.IntRange(1, 255).Draw(t, "xor"))
		}
		resealed := rapid.Bool().Draw(t, "reseal")
		if resealed {
			reseal(b)
		}
		checkDecodeLaw(t, b)
		// Without a fresh checksum, any change (field, checksum or trailing zeros) must
		// be rejected.
		if !resealed && !bytes.Equal(b, orig) {
			if _, err := DecodeRecord(b); !errors.Is(err, ErrBadRecord) {
				t.Fatalf("mutated, unresealed block: got %v, want ErrBadRecord", err)
			}
		}
	})
}

func TestDecodeRecordExamples(t *testing.T) {
	valid := func() []byte {
		b, err := EncodeRecord(Record{AttemptID: "0123456789abcdef0123456789abcdef", ExitCode: -1, PayloadLen: 1024, EntryCount: 0,
			PayloadSHA256: sha256.Sum256(make([]byte, 1024))})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cases := []struct {
		name   string
		mutate func([]byte) []byte
		want   error
	}{
		{"all zero", func([]byte) []byte { return make([]byte, BlockSize) }, ErrNotCommitted},
		{"short", func(b []byte) []byte { return b[:BlockSize-1] }, ErrBadRecord},
		{"long", func(b []byte) []byte { return append(b, 0) }, ErrBadRecord},
		{"empty", func([]byte) []byte { return nil }, ErrBadRecord},
		{"checksum", func(b []byte) []byte { b[offChecksum] ^= 1; return b }, ErrBadRecord},
		{"field without reseal", func(b []byte) []byte { b[offExit] ^= 1; return b }, ErrBadRecord},
		{"magic", func(b []byte) []byte { b[0] = 'X'; reseal(b); return b }, ErrBadRecord},
		{"version 2", func(b []byte) []byte { binary.BigEndian.PutUint32(b[offVersion:], 2); reseal(b); return b }, ErrBadRecord},
		{"unknown flag", func(b []byte) []byte { binary.BigEndian.PutUint32(b[offFlags:], 4); reseal(b); return b }, ErrBadRecord},
		{"overflow with payload", func(b []byte) []byte { binary.BigEndian.PutUint32(b[offFlags:], FlagOverflow); reseal(b); return b }, ErrBadRecord},
		{"invalid with payload", func(b []byte) []byte { binary.BigEndian.PutUint32(b[offFlags:], FlagInvalid); reseal(b); return b }, ErrBadRecord},
		{"overflow and invalid", func([]byte) []byte {
			b, _ := EncodeRecord(Record{AttemptID: "0123456789abcdef0123456789abcdef", Flags: FlagOverflow})
			binary.BigEndian.PutUint32(b[offFlags:], FlagOverflow|FlagInvalid)
			reseal(b)
			return b
		}, ErrBadRecord},
		{"trailing byte", func(b []byte) []byte { b[BlockSize-1] = 1; return b }, ErrBadRecord},
		{"byte after checksum", func(b []byte) []byte { b[recordEnd] = 1; return b }, ErrBadRecord},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := DecodeRecord(c.mutate(valid()))
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
		})
	}
	if r, err := DecodeRecord(valid()); err != nil || r.ExitCode != -1 {
		t.Fatalf("valid block: %+v %v", r, err)
	}
}

func TestEncodeRecordRejects(t *testing.T) {
	good := "0123456789abcdef0123456789abcdef"
	cases := map[string]Record{
		"short attempt":         {AttemptID: good[:31]},
		"long attempt":          {AttemptID: good + "0"},
		"uppercase attempt":     {AttemptID: "0123456789ABCDEF0123456789abcdef"},
		"non-hex attempt":       {AttemptID: "0123456789abcdeg0123456789abcdef"},
		"empty attempt":         {},
		"unknown flag":          {AttemptID: good, Flags: 4},
		"both flags":            {AttemptID: good, Flags: FlagOverflow | FlagInvalid},
		"invalid with length":   {AttemptID: good, Flags: FlagInvalid, PayloadLen: 1},
		"invalid with entries":  {AttemptID: good, Flags: FlagInvalid, EntryCount: 1},
		"invalid with digest":   {AttemptID: good, Flags: FlagInvalid, PayloadSHA256: [32]byte{1}},
		"overflow with length":  {AttemptID: good, Flags: FlagOverflow, PayloadLen: 1},
		"overflow with entries": {AttemptID: good, Flags: FlagOverflow, EntryCount: 1},
		"overflow with digest":  {AttemptID: good, Flags: FlagOverflow, PayloadSHA256: [32]byte{1}},
	}
	for name, r := range cases {
		if _, err := EncodeRecord(r); !errors.Is(err, ErrBadRecord) {
			t.Errorf("%s: got %v, want ErrBadRecord", name, err)
		}
	}
}
