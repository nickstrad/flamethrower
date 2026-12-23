// Story: two keys that differ in one character, or a key with one path component taken
// away, added or repeated, never read as the same object.
//
// What these tests prove: for every bucket key kind (I9, bucket keys), a key and its twin
// that differs in exactly one character of one identity (a job, attempt or epoch ID, a
// digest, an image name or tag, or the log segment number moved by one) both round-trip
// to themselves, are distinct, and neither is a prefix of the other; removing any one
// path component, appending one, or repeating one is refused with ErrInvalidKey, with one
// exception that is a different object on purpose (an image named "epochs" whose tag is
// an epoch ID loses its "images/" component and becomes that epoch's key); log segment
// names are exactly six decimal digits from 000001 to 999999 (no sign, no seventh digit).
// How they probe: rapid draws a key of every kind from the generators in keys_test.go and
// builds its twin and its component edits on purpose; the segment names are a table worked
// out by hand. Promoted from Sol's adversarial lane (TestSolKeys on sol/adversarial,
// fixed IDs) into generated pairs.
// What they do not prove: that the object store lists or stores these keys distinctly
// (the objstore contract suite does that).
package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// flipHex changes the hex digit at position i of s to a different hex digit.
func flipHex(t *rapid.T, s string, i int) string {
	b := []byte(s)
	old := strings.IndexByte(hexDigits, b[i])
	b[i] = hexDigits[(old+rapid.IntRange(1, 15).Draw(t, "delta"))%16]
	return string(b)
}

// flipImagePart changes one character of an image name or tag to another valid one.
func flipImagePart(t *rapid.T, s string) string {
	b := []byte(s)
	i := rapid.IntRange(0, len(b)-1).Draw(t, "pos")
	allowed := "abcdefghijklmnopqrstuvwxyz0123456789"
	if i > 0 {
		allowed += "._-"
	}
	for {
		c := allowed[rapid.IntRange(0, len(allowed)-1).Draw(t, "c")]
		if c != b[i] {
			b[i] = c
			return string(b)
		}
	}
}

// twin returns a key of k's kind that differs from k in exactly one character of one of
// its identities (or, for a log segment, in its number by one).
func twin(t *rapid.T, k Key) Key {
	hexAt := func(s string) string { return flipHex(t, s, rapid.IntRange(0, len(s)-1).Draw(t, "pos")) }
	job := func() JobID { j, _ := ParseJobID(hexAt(k.Job.String())); return j }
	att := func() AttemptID { a, _ := ParseAttemptID(hexAt(k.Attempt.String())); return a }
	out := k
	switch k.Kind {
	case KeyBlob:
		out.Digest, _ = ParseDigest("sha256:" + hexAt(k.Digest.Hex()))
	case KeyImageTag:
		if rapid.Bool().Draw(t, "name") {
			out.Image.Name = flipImagePart(t, k.Image.Name)
		} else {
			out.Image.Tag = flipImagePart(t, k.Image.Tag)
		}
	case KeySpec, KeyResult:
		out.Job = job()
	case KeyOutcome, KeyOutput:
		if rapid.Bool().Draw(t, "job") {
			out.Job = job()
		} else {
			out.Attempt = att()
		}
	case KeyLogSegment:
		switch rapid.IntRange(0, 2).Draw(t, "which") {
		case 0:
			out.Job = job()
		case 1:
			out.Attempt = att()
		default:
			if k.LogSeq == MaxLogSeq || (k.LogSeq > 1 && rapid.Bool().Draw(t, "down")) {
				out.LogSeq--
			} else {
				out.LogSeq++
			}
		}
	case KeyEpoch:
		out.Epoch, _ = ParseEpochID(hexAt(k.Epoch.String()))
	}
	return out
}

// Pins: I9 (bucket keys): near-identical keys stay distinct objects.
func TestKeyTwinsAreDistinctProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		k := genKey().Draw(t, "k")
		w := twin(t, k)
		if w == k {
			t.Fatalf("twin of %q is the same key", k)
		}
		for _, x := range []Key{k, w} {
			got, err := ParseKey(x.String())
			if err != nil || got != x {
				t.Fatalf("round trip %q: %+v, %v", x, got, err)
			}
		}
		a, b := k.String(), w.String()
		if a == b || strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
			t.Fatalf("twins nest or collide: %q, %q", a, b)
		}
	})
}

// Pins: I9 (bucket keys): ParseKey accepts no key with a component missing, added or
// repeated as the same kind of object.
func TestKeyComponentEditsAreRefusedProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		k := genKey().Draw(t, "k")
		parts := strings.Split(k.String(), "/")
		extra := rapid.SampledFrom([]string{"", "x", "spec.json", "attempts", "log", "000001.log",
			strings.Repeat("a", 32), "sha256"}).Draw(t, "extra")
		type edit struct {
			what    string
			removed int // the component removed, or -1
			text    string
		}
		var edits []edit
		for i := range parts {
			edits = append(edits,
				edit{"remove", i, strings.Join(slices.Delete(slices.Clone(parts), i, i+1), "/")},
				edit{"repeat", -1, strings.Join(slices.Insert(slices.Clone(parts), i, parts[i]), "/")})
		}
		edits = append(edits, edit{"append", -1, k.String() + "/" + extra})
		for _, e := range edits {
			got, err := ParseKey(e.text)
			if err != nil {
				if !errors.Is(err, ErrInvalidKey) {
					t.Fatalf("%s %q: untyped error %v", e.what, e.text, err)
				}
				continue
			}
			// The one legal reading: images/epochs/<epoch id>.json without "images/" is
			// the key of that epoch, a different object of a different kind.
			if k.Kind == KeyImageTag && e.removed == 0 && got.Kind == KeyEpoch && got.String() == e.text {
				continue
			}
			t.Fatalf("%s of %q: accepted %q as %s key %+v", e.what, k, e.text, got.Kind, got)
		}
	})
}

// The one reinterpretation TestKeyComponentEditsAreRefusedProperty allows, shown to exist, so
// the exception is not dead code that hides a real acceptance.
func TestImageKeyWithoutPrefixCanNameAnEpoch(t *testing.T) {
	tag := strings.Repeat("0", 31) + "1"
	r, err := NewImageRef("epochs", tag)
	if err != nil {
		t.Fatal(err)
	}
	k := ImageTagKey(r)
	if k.String() != "images/epochs/"+tag+".json" {
		t.Fatalf("image key %q", k)
	}
	got, err := ParseKey(strings.TrimPrefix(k.String(), "images/"))
	if err != nil || got.Kind != KeyEpoch || got.Epoch.String() != tag {
		t.Fatalf("epochs/%s.json: %+v, %v", tag, got, err)
	}
}

// Pins: I9 (bucket keys): log segment names. Worked out by hand from PLAN.md section 3.1
// ("log/<6 digits>.log", 000001..999999).
func TestLogSegmentNames(t *testing.T) {
	j, a := NewJobID(), NewAttemptID()
	for _, c := range []struct {
		name string
		seq  int // 0: refused
	}{
		{"000001.log", 1},
		{"000002.log", 2},
		{"999999.log", MaxLogSeq},
		{"000000.log", 0},  // seq 0 is below the range
		{"1000000.log", 0}, // seven digits
		{"00001.log", 0},   // five digits
		{"-00001.log", 0},  // a sign is not a digit
		{"+00001.log", 0},  // strconv.Atoi would accept it
		{" 00001.log", 0},  // nor is a space
		{"000001.LOG", 0},  // the suffix is lower case
		{"000001.log.", 0}, // nothing after the suffix
		{"0000a1.log", 0},  // decimal, not hex
	} {
		text := AttemptPrefix(j, a) + "log/" + c.name
		k, err := ParseKey(text)
		if c.seq == 0 {
			if !errors.Is(err, ErrInvalidKey) {
				t.Errorf("%s: accepted as %+v (err %v)", c.name, k, err)
			}
			continue
		}
		want, _ := LogSegmentKey(j, a, c.seq)
		if err != nil || k != want || k.String() != text {
			t.Errorf("%s: got %+v %v, want seq %d", c.name, k, err, c.seq)
		}
	}
}
