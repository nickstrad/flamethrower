package domain

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
)

// ErrInvalidID is returned (wrapped) by every ID parser.
var ErrInvalidID = errors.New("invalid id")

// idLen is the length of every Flamethrower identity in text form: a 128-bit value as
// 32 lowercase hex characters with no '-' (PLAN.md section 2.1: SeaweedFS lists '-'
// out of byte order next to '/').
const idLen = 32

func parseHex32(kind, s string) (string, error) {
	if len(s) != idLen {
		return "", fmt.Errorf("%w: %s must be %d lowercase hex characters, got %d characters", ErrInvalidID, kind, idLen, len(s))
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", fmt.Errorf("%w: %s has a non-hex or upper-case character at %d", ErrInvalidID, kind, i)
		}
	}
	return s, nil
}

func hex32(u uuid.UUID) string {
	const digits = "0123456789abcdef"
	b := make([]byte, idLen)
	for i, x := range u {
		b[2*i] = digits[x>>4]
		b[2*i+1] = digits[x&0x0f]
	}
	return string(b)
}

func newV7() string {
	u, err := uuid.NewV7()
	if err != nil {
		// uuid.NewV7 fails only if the system random source fails; nothing sensible
		// can continue without randomness.
		panic(fmt.Sprintf("domain: uuid.NewV7: %v", err))
	}
	return hex32(u)
}

func newRandom() string {
	u, err := uuid.NewRandom()
	if err != nil {
		panic(fmt.Sprintf("domain: uuid.NewRandom: %v", err))
	}
	return hex32(u)
}

// JobID names one submission. The client generates it (UUIDv7) before the first send;
// it is also the submission's idempotency key (D17).
type JobID struct{ s string }

// AttemptID names one dispatch of a job to one node. Minted by flamed at grant time,
// never reused (I3, D18).
type AttemptID struct{ s string }

// NodeID names a node. The agent generates it once and keeps it in its state directory.
type NodeID struct{ s string }

// SessionID is random per agent process start; never numbered (PLAN.md section 2.4).
type SessionID struct{ s string }

// ClaimID names one claim request; repeating it returns the same grants.
type ClaimID struct{ s string }

// EpochID names one Postgres database life (PLAN.md section 2.2).
type EpochID struct{ s string }

func (id JobID) String() string     { return id.s }
func (id AttemptID) String() string { return id.s }
func (id NodeID) String() string    { return id.s }
func (id SessionID) String() string { return id.s }
func (id ClaimID) String() string   { return id.s }
func (id EpochID) String() string   { return id.s }

func (id JobID) IsZero() bool     { return id.s == "" }
func (id AttemptID) IsZero() bool { return id.s == "" }
func (id NodeID) IsZero() bool    { return id.s == "" }
func (id SessionID) IsZero() bool { return id.s == "" }
func (id ClaimID) IsZero() bool   { return id.s == "" }
func (id EpochID) IsZero() bool   { return id.s == "" }

// NewJobID mints a UUIDv7 job ID (used by the CLI before the first send).
func NewJobID() JobID { return JobID{newV7()} }

// NewAttemptID mints a UUIDv7 attempt ID.
func NewAttemptID() AttemptID { return AttemptID{newV7()} }

// NewNodeID mints a node ID.
func NewNodeID() NodeID { return NodeID{newRandom()} }

// NewSessionID mints a random 128-bit session ID.
func NewSessionID() SessionID { return SessionID{newRandom()} }

// NewClaimID mints a claim ID.
func NewClaimID() ClaimID { return ClaimID{newRandom()} }

// NewEpochID mints an epoch ID.
func NewEpochID() EpochID { return EpochID{newV7()} }

func ParseJobID(s string) (JobID, error) {
	v, err := parseHex32("job_id", s)
	return JobID{v}, err
}

func ParseAttemptID(s string) (AttemptID, error) {
	v, err := parseHex32("attempt_id", s)
	return AttemptID{v}, err
}

func ParseNodeID(s string) (NodeID, error) {
	v, err := parseHex32("node_id", s)
	return NodeID{v}, err
}

func ParseSessionID(s string) (SessionID, error) {
	v, err := parseHex32("session_id", s)
	return SessionID{v}, err
}

func ParseClaimID(s string) (ClaimID, error) {
	v, err := parseHex32("claim_id", s)
	return ClaimID{v}, err
}

func ParseEpochID(s string) (EpochID, error) {
	v, err := parseHex32("epoch_id", s)
	return EpochID{v}, err
}

// MarshalText / UnmarshalText let IDs travel in JSON documents as plain strings.
func (id JobID) MarshalText() ([]byte, error)     { return []byte(id.s), nil }
func (id AttemptID) MarshalText() ([]byte, error) { return []byte(id.s), nil }
func (id NodeID) MarshalText() ([]byte, error)    { return []byte(id.s), nil }
func (id SessionID) MarshalText() ([]byte, error) { return []byte(id.s), nil }
func (id ClaimID) MarshalText() ([]byte, error)   { return []byte(id.s), nil }
func (id EpochID) MarshalText() ([]byte, error)   { return []byte(id.s), nil }

func (id *JobID) UnmarshalText(b []byte) (err error)     { *id, err = ParseJobID(string(b)); return }
func (id *AttemptID) UnmarshalText(b []byte) (err error) { *id, err = ParseAttemptID(string(b)); return }
func (id *NodeID) UnmarshalText(b []byte) (err error)    { *id, err = ParseNodeID(string(b)); return }
func (id *SessionID) UnmarshalText(b []byte) (err error) { *id, err = ParseSessionID(string(b)); return }
func (id *ClaimID) UnmarshalText(b []byte) (err error)   { *id, err = ParseClaimID(string(b)); return }
func (id *EpochID) UnmarshalText(b []byte) (err error)   { *id, err = ParseEpochID(string(b)); return }
