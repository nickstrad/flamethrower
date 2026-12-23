package domain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrInvalidKey is returned (wrapped) by ParseKey and by key constructors.
var ErrInvalidKey = errors.New("invalid bucket key")

// KeyKind is the kind of object a bucket key names (PLAN.md section 3.1).
type KeyKind int

const (
	KeyBlob KeyKind = iota + 1
	KeyImageTag
	KeySpec
	KeyResult
	KeyOutcome
	KeyOutput
	KeyLogSegment
	KeyEpoch
)

func (k KeyKind) String() string {
	switch k {
	case KeyBlob:
		return "blob"
	case KeyImageTag:
		return "image_tag"
	case KeySpec:
		return "spec"
	case KeyResult:
		return "result"
	case KeyOutcome:
		return "outcome"
	case KeyOutput:
		return "output"
	case KeyLogSegment:
		return "log_segment"
	case KeyEpoch:
		return "epoch"
	}
	return "unknown"
}

// MaxLogSeq is the largest log segment number: six decimal digits, from 000001.
const MaxLogSeq = 999999

// Key is a parsed bucket key, relative to the configured root prefix. Only the fields
// that belong to Kind are set.
type Key struct {
	Kind    KeyKind
	Digest  Digest    // KeyBlob
	Image   ImageRef  // KeyImageTag
	Job     JobID     // spec, result, outcome, output, log
	Attempt AttemptID // outcome, output, log
	LogSeq  int       // KeyLogSegment
	Epoch   EpochID   // KeyEpoch
}

// ImageRef is an image name and tag. Both are 1–63 characters from [a-z0-9._-],
// starting with a letter or digit.
type ImageRef struct {
	Name string
	Tag  string
}

// ErrInvalidImageRef is returned (wrapped) by ParseImageRef.
var ErrInvalidImageRef = errors.New("invalid image reference")

func validImagePart(s string) bool {
	if len(s) == 0 || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if i > 0 {
			ok = ok || c == '.' || c == '_' || c == '-'
		}
		if !ok {
			return false
		}
	}
	return true
}

// NewImageRef validates a name and tag.
func NewImageRef(name, tag string) (ImageRef, error) {
	if !validImagePart(name) {
		return ImageRef{}, fmt.Errorf("%w: name %q", ErrInvalidImageRef, name)
	}
	if !validImagePart(tag) {
		return ImageRef{}, fmt.Errorf("%w: tag %q", ErrInvalidImageRef, tag)
	}
	return ImageRef{Name: name, Tag: tag}, nil
}

func (r ImageRef) String() string { return r.Name + ":" + r.Tag }

func BlobKey(d Digest) Key        { return Key{Kind: KeyBlob, Digest: d} }
func ImageTagKey(r ImageRef) Key  { return Key{Kind: KeyImageTag, Image: r} }
func SpecKey(j JobID) Key         { return Key{Kind: KeySpec, Job: j} }
func ResultKey(j JobID) Key       { return Key{Kind: KeyResult, Job: j} }
func EpochKey(e EpochID) Key      { return Key{Kind: KeyEpoch, Epoch: e} }
func OutcomeKey(j JobID, a AttemptID) Key {
	return Key{Kind: KeyOutcome, Job: j, Attempt: a}
}
func OutputKey(j JobID, a AttemptID) Key {
	return Key{Kind: KeyOutput, Job: j, Attempt: a}
}

// LogSegmentKey names segment seq (1..MaxLogSeq) of an attempt's console log.
func LogSegmentKey(j JobID, a AttemptID, seq int) (Key, error) {
	if seq < 1 || seq > MaxLogSeq {
		return Key{}, fmt.Errorf("%w: log segment %d outside 1..%d", ErrInvalidKey, seq, MaxLogSeq)
	}
	return Key{Kind: KeyLogSegment, Job: j, Attempt: a, LogSeq: seq}, nil
}

// AttemptPrefix is the prefix every object of one attempt lives under (signed URLs for
// an agent are only ever issued under it).
func AttemptPrefix(j JobID, a AttemptID) string {
	return "jobs/" + j.String() + "/attempts/" + a.String() + "/"
}

// JobPrefix is the prefix of every object of one job.
func JobPrefix(j JobID) string { return "jobs/" + j.String() + "/" }

// String formats the key. Format and ParseKey are inverse (I9).
func (k Key) String() string {
	switch k.Kind {
	case KeyBlob:
		h := k.Digest.Hex()
		return "blobs/sha256/" + h[:2] + "/" + h
	case KeyImageTag:
		return "images/" + k.Image.Name + "/" + k.Image.Tag + ".json"
	case KeySpec:
		return JobPrefix(k.Job) + "spec.json"
	case KeyResult:
		return JobPrefix(k.Job) + "result.json"
	case KeyOutcome:
		return AttemptPrefix(k.Job, k.Attempt) + "outcome.json"
	case KeyOutput:
		return AttemptPrefix(k.Job, k.Attempt) + "output.tar"
	case KeyLogSegment:
		return AttemptPrefix(k.Job, k.Attempt) + fmt.Sprintf("log/%06d.log", k.LogSeq)
	case KeyEpoch:
		return "epochs/" + k.Epoch.String() + ".json"
	}
	return ""
}

// ParseKey parses a key relative to the root prefix. It accepts exactly the strings
// Key.String produces.
func ParseKey(s string) (Key, error) {
	bad := func(why string) (Key, error) {
		return Key{}, fmt.Errorf("%w: %q: %s", ErrInvalidKey, s, why)
	}
	if len(s) > 512 {
		return bad("too long")
	}
	parts := strings.Split(s, "/")
	switch parts[0] {
	case "blobs":
		if len(parts) != 4 || parts[1] != "sha256" {
			return bad("want blobs/sha256/<aa>/<hex>")
		}
		d, err := ParseDigest("sha256:" + parts[3])
		if err != nil {
			return bad(err.Error())
		}
		if parts[2] != d.Hex()[:2] {
			return bad("fan-out directory does not match digest")
		}
		return BlobKey(d), nil
	case "images":
		if len(parts) != 3 || !strings.HasSuffix(parts[2], ".json") {
			return bad("want images/<name>/<tag>.json")
		}
		r, err := NewImageRef(parts[1], strings.TrimSuffix(parts[2], ".json"))
		if err != nil {
			return bad(err.Error())
		}
		return ImageTagKey(r), nil
	case "epochs":
		if len(parts) != 2 || !strings.HasSuffix(parts[1], ".json") {
			return bad("want epochs/<id>.json")
		}
		e, err := ParseEpochID(strings.TrimSuffix(parts[1], ".json"))
		if err != nil {
			return bad(err.Error())
		}
		return EpochKey(e), nil
	case "jobs":
		if len(parts) < 3 {
			return bad("too short")
		}
		j, err := ParseJobID(parts[1])
		if err != nil {
			return bad(err.Error())
		}
		if len(parts) == 3 {
			switch parts[2] {
			case "spec.json":
				return SpecKey(j), nil
			case "result.json":
				return ResultKey(j), nil
			}
			return bad("unknown job object")
		}
		if parts[2] != "attempts" || len(parts) < 5 {
			return bad("want jobs/<id>/attempts/<attempt>/…")
		}
		a, err := ParseAttemptID(parts[3])
		if err != nil {
			return bad(err.Error())
		}
		if len(parts) == 5 {
			switch parts[4] {
			case "outcome.json":
				return OutcomeKey(j, a), nil
			case "output.tar":
				return OutputKey(j, a), nil
			}
			return bad("unknown attempt object")
		}
		if len(parts) == 6 && parts[4] == "log" {
			name := parts[5]
			if len(name) != len("000001.log") || !strings.HasSuffix(name, ".log") {
				return bad("want log/<6 digits>.log")
			}
			digits := name[:6]
			for i := 0; i < 6; i++ {
				if digits[i] < '0' || digits[i] > '9' {
					return bad("log segment number is not decimal")
				}
			}
			n, _ := strconv.Atoi(digits)
			return LogSegmentKey(j, a, n)
		}
		return bad("unknown attempt object")
	}
	return bad("unknown top-level prefix")
}
