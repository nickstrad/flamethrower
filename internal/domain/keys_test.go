// Story: identities and bucket keys are unambiguous text.
//
// What these tests prove: every ID kind and every bucket key kind formats to text that
// parses back to the same value (I9 for IDs and keys); no key of one kind is a prefix of
// another kind's key; parsers given arbitrary strings return a value or a typed error and
// never panic; minted IDs are well-formed and distinct.
// How they probe: rapid generators that construct valid IDs, digests, image references
// and keys of every kind, plus arbitrary strings and near-miss mutations of valid keys.
// What they do not prove: that the object store lists keys in this order (slice 2's
// contract suite checks listing).
package domain

import (
	"errors"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

const hexDigits = "0123456789abcdef"

func genHex(n int) *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = hexDigits[rapid.IntRange(0, 15).Draw(t, "h")]
		}
		return string(b)
	})
}

func genJobID() *rapid.Generator[JobID] {
	return rapid.Custom(func(t *rapid.T) JobID { j, _ := ParseJobID(genHex(32).Draw(t, "job")); return j })
}

func genAttemptID() *rapid.Generator[AttemptID] {
	return rapid.Custom(func(t *rapid.T) AttemptID { a, _ := ParseAttemptID(genHex(32).Draw(t, "att")); return a })
}

func genDigest() *rapid.Generator[Digest] {
	return rapid.Custom(func(t *rapid.T) Digest { d, _ := ParseDigest("sha256:" + genHex(64).Draw(t, "dig")); return d })
}

func genImagePart() *rapid.Generator[string] {
	first := rapid.SampledFrom([]byte("abcdefghijklmnopqrstuvwxyz0123456789"))
	rest := rapid.SampledFrom([]byte("abcdefghijklmnopqrstuvwxyz0123456789._-"))
	return rapid.Custom(func(t *rapid.T) string {
		n := rapid.IntRange(0, 62).Draw(t, "n")
		b := []byte{first.Draw(t, "first")}
		for i := 0; i < n; i++ {
			b = append(b, rest.Draw(t, "c"))
		}
		return string(b)
	})
}

func genKey() *rapid.Generator[Key] {
	return rapid.Custom(func(t *rapid.T) Key {
		switch KeyKind(rapid.IntRange(int(KeyBlob), int(KeyEpoch)).Draw(t, "kind")) {
		case KeyBlob:
			return BlobKey(genDigest().Draw(t, "d"))
		case KeyImageTag:
			r, err := NewImageRef(genImagePart().Draw(t, "name"), genImagePart().Draw(t, "tag"))
			if err != nil {
				t.Fatalf("generator built an invalid ref: %v", err)
			}
			return ImageTagKey(r)
		case KeySpec:
			return SpecKey(genJobID().Draw(t, "j"))
		case KeyResult:
			return ResultKey(genJobID().Draw(t, "j"))
		case KeyOutcome:
			return OutcomeKey(genJobID().Draw(t, "j"), genAttemptID().Draw(t, "a"))
		case KeyOutput:
			return OutputKey(genJobID().Draw(t, "j"), genAttemptID().Draw(t, "a"))
		case KeyLogSegment:
			k, err := LogSegmentKey(genJobID().Draw(t, "j"), genAttemptID().Draw(t, "a"),
				rapid.IntRange(1, MaxLogSeq).Draw(t, "seq"))
			if err != nil {
				t.Fatal(err)
			}
			return k
		default:
			e, _ := ParseEpochID(genHex(32).Draw(t, "e"))
			return EpochKey(e)
		}
	})
}

// Pins: I9 (IDs).
func TestIDRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := genHex(32).Draw(t, "s")
		for _, parse := range []func(string) (string, error){
			func(s string) (string, error) { v, err := ParseJobID(s); return v.String(), err },
			func(s string) (string, error) { v, err := ParseAttemptID(s); return v.String(), err },
			func(s string) (string, error) { v, err := ParseNodeID(s); return v.String(), err },
			func(s string) (string, error) { v, err := ParseSessionID(s); return v.String(), err },
			func(s string) (string, error) { v, err := ParseClaimID(s); return v.String(), err },
			func(s string) (string, error) { v, err := ParseEpochID(s); return v.String(), err },
		} {
			got, err := parse(s)
			if err != nil || got != s {
				t.Fatalf("parse(%q) = %q, %v", s, got, err)
			}
		}
	})
}

// Pins: I9 (IDs): anything that is not 32 lowercase hex is refused with a typed error.
func TestIDRejectsNonHex(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.String().Draw(t, "s")
		_, err := ParseJobID(s)
		valid := len(s) == 32 && strings.Trim(s, hexDigits) == ""
		if valid != (err == nil) {
			t.Fatalf("ParseJobID(%q) err=%v, valid=%v", s, err, valid)
		}
		if err != nil && !errors.Is(err, ErrInvalidID) {
			t.Fatalf("untyped error %v", err)
		}
	})
}

func TestMintedIDsAreWellFormedAndDistinct(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		for _, s := range []string{NewJobID().String(), NewAttemptID().String(), NewSessionID().String(), NewNodeID().String()} {
			if _, err := ParseJobID(s); err != nil {
				t.Fatalf("minted %q: %v", s, err)
			}
			if seen[s] {
				t.Fatalf("minted %q twice", s)
			}
			seen[s] = true
		}
	}
}

// Pins: I9 (bucket keys): format and parse are inverse.
func TestKeyRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		k := genKey().Draw(t, "k")
		got, err := ParseKey(k.String())
		if err != nil {
			t.Fatalf("ParseKey(%q): %v", k.String(), err)
		}
		if got != k {
			t.Fatalf("round trip: %+v -> %q -> %+v", k, k.String(), got)
		}
	})
}

// Pins: I9 (bucket keys): no key of one kind is a prefix of another kind's key.
func TestKeyKindsAreNotPrefixes(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := genKey().Draw(t, "a")
		b := genKey().Draw(t, "b")
		if a.Kind != b.Kind && strings.HasPrefix(b.String(), a.String()) {
			t.Fatalf("%s key %q is a prefix of %s key %q", a.Kind, a, b.Kind, b)
		}
		if a.Kind == b.Kind && a != b && strings.HasPrefix(b.String(), a.String()) {
			t.Fatalf("distinct %s keys nest: %q, %q", a.Kind, a, b)
		}
	})
}

// Pins: I9 (bucket keys): arbitrary and near-miss strings return a value or a typed
// error, never a panic, and anything accepted formats back to the same string.
func TestParseKeyArbitrary(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var s string
		if rapid.Bool().Draw(t, "mutate") {
			s = genKey().Draw(t, "k").String()
			b := []byte(s)
			i := rapid.IntRange(0, len(b)-1).Draw(t, "i")
			switch rapid.IntRange(0, 2).Draw(t, "op") {
			case 0:
				b[i] = rapid.Byte().Draw(t, "c")
			case 1:
				b = append(b[:i], b[i+1:]...)
			case 2:
				b = append(b[:i], append([]byte{rapid.Byte().Draw(t, "c")}, b[i:]...)...)
			}
			s = string(b)
		} else {
			s = rapid.String().Draw(t, "s")
		}
		k, err := ParseKey(s)
		if err != nil {
			if !errors.Is(err, ErrInvalidKey) {
				t.Fatalf("untyped error %v", err)
			}
			return
		}
		if k.String() != s {
			t.Fatalf("accepted %q but formats as %q", s, k.String())
		}
	})
}

func TestLogSegmentBounds(t *testing.T) {
	j, a := NewJobID(), NewAttemptID()
	for _, n := range []int{0, -1, MaxLogSeq + 1} {
		if _, err := LogSegmentKey(j, a, n); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("seq %d accepted", n)
		}
	}
	k, err := LogSegmentKey(j, a, 1)
	if err != nil || !strings.HasSuffix(k.String(), "/log/000001.log") {
		t.Fatalf("seq 1: %q %v", k, err)
	}
}

func FuzzParseKey(f *testing.F) {
	f.Add("jobs/0193e5a2c7b47d0e8f3a1b2c3d4e5f60/spec.json")
	f.Add("blobs/sha256/ab/" + strings.Repeat("ab", 32))
	f.Fuzz(func(t *testing.T, s string) {
		k, err := ParseKey(s)
		if err == nil && k.String() != s {
			t.Fatalf("accepted %q but formats as %q", s, k.String())
		}
	})
}
