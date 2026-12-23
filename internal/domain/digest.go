package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// ErrInvalidDigest is returned (wrapped) by ParseDigest.
var ErrInvalidDigest = errors.New("invalid digest")

const digestPrefix = "sha256:"

// Digest is a SHA-256 content address, "sha256:" followed by 64 lowercase hex characters.
type Digest struct{ hex string }

// ParseDigest validates the text form of a digest.
func ParseDigest(s string) (Digest, error) {
	if !strings.HasPrefix(s, digestPrefix) {
		return Digest{}, fmt.Errorf("%w: must start with %q", ErrInvalidDigest, digestPrefix)
	}
	h := s[len(digestPrefix):]
	if len(h) != 64 {
		return Digest{}, fmt.Errorf("%w: want 64 hex characters, got %d", ErrInvalidDigest, len(h))
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return Digest{}, fmt.Errorf("%w: non-hex or upper-case character at %d", ErrInvalidDigest, i)
		}
	}
	return Digest{h}, nil
}

// DigestOf hashes b.
func DigestOf(b []byte) Digest {
	s := sha256.Sum256(b)
	return Digest{hex.EncodeToString(s[:])}
}

// DigestFromSum wraps a raw SHA-256 sum.
func DigestFromSum(sum [32]byte) Digest { return Digest{hex.EncodeToString(sum[:])} }

func (d Digest) String() string { return digestPrefix + d.hex }

// Hex is the 64-character hex part.
func (d Digest) Hex() string { return d.hex }

func (d Digest) IsZero() bool { return d.hex == "" }

func (d Digest) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

func (d *Digest) UnmarshalText(b []byte) (err error) { *d, err = ParseDigest(string(b)); return }
