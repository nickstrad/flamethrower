// Package objstore is Flamethrower's object-store adapter (PLAN.md sections 2.3 and 3.1).
//
// It owns every answer the bucket can give (PLAN.md section 2.3, "What the object store
// may answer"): conditional creates and replaces, reads, paginated listing and signed URLs.
// Three implementations share one contract suite (package objstoretest):
//
//   - S3: the real adapter over aws-sdk-go-v2, used against SeaweedFS. The SDK's retryer is
//     off; the adapter's own bounded backoff is the only retry loop and runs inside the
//     caller's context.
//   - Memory: an in-memory fake with the same semantics, including signed URLs served by
//     its own http.Handler.
//   - Faulty: a wrapper that injects failures, lost responses and barriers that hold real
//     goroutines at a named I/O boundary.
//
// Keys passed to a Store are relative ("jobs/<id>/spec.json"); each store prepends its
// configured root prefix, and List returns keys relative to that root. ETags are opaque
// tokens: callers compare them for equality and pass them back, and never parse them.
//
// Errors wrap the domain error kinds so callers test with errors.Is: ErrExists and
// ErrPrecondition wrap domain.ErrConflict, ErrNotFound wraps domain.ErrNotFound, invalid
// arguments and oversized objects wrap domain.ErrValidation, and everything the store or
// the network did wrong wraps domain.ErrInfrastructure.
package objstore

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// Info describes a stored object. ETag is opaque: compare it, never parse it.
type Info struct {
	Key  string
	Size int64
	ETag string
	// Modified is when the object was last written, as the store reports it in a
	// listing (zero when the store did not say).
	Modified time.Time
}

// Signed is a presigned request. The client sends Method to URL with every header in
// Headers, verbatim; a missing or changed signed header makes the store refuse it.
type Signed struct {
	Method  string
	URL     string
	Headers map[string]string
}

// Store is the object store as Flamethrower uses it. Every method takes a relative key.
type Store interface {
	// Put writes body unconditionally. Used for content-addressed blobs, where the same
	// key always holds the same bytes.
	Put(ctx context.Context, key string, body []byte) error
	// PutStream writes exactly size bytes from r unconditionally, as one single-part PUT
	// (size at most MaxStreamSize). It retries only when r is an io.Seeker.
	PutStream(ctx context.Context, key string, r io.Reader, size int64) error
	// CreateIfAbsent writes body only if no object exists at key (If-None-Match: *).
	// It returns ErrExists if one does. ErrExists after a retried request does not mean
	// "I lost": the object may be this caller's own earlier write whose response was
	// lost. The caller must read the object before deciding (PLAN.md section 2.3).
	CreateIfAbsent(ctx context.Context, key string, body []byte) error
	// ReplaceIfMatch writes body only if the object's current ETag is etag (If-Match),
	// and returns the new ETag. A mismatch returns ErrPrecondition. On an absent key
	// SeaweedFS and the Memory fake answer ErrPrecondition; other S3 stores may answer
	// ErrNotFound. Both mean "not replaced".
	ReplaceIfMatch(ctx context.Context, key string, body []byte, etag string) (string, error)
	// Get reads the whole object. An absent key returns ErrNotFound; an object larger
	// than maxBytes returns ErrTooLarge.
	Get(ctx context.Context, key string, maxBytes int64) (body []byte, etag string, err error)
	// GetStream opens the object for reading. The caller must Close the reader.
	GetStream(ctx context.Context, key string) (io.ReadCloser, Info, error)
	// Head returns the object's size and ETag, or ErrNotFound.
	Head(ctx context.Context, key string) (Info, error)
	// List returns up to limit objects whose keys start with prefix and sort after
	// startAfter, in the store's listing order. next is the startAfter for the following
	// page, or "" when the listing is complete. Keys are relative to the root.
	List(ctx context.Context, prefix, startAfter string, limit int) (items []Info, next string, err error)
	// Delete removes the object. Deleting an absent key is not an error.
	Delete(ctx context.Context, key string) error
	// PresignPut signs a PUT of key valid for ttl. With createIfAbsent the request carries
	// a signed If-None-Match: * header, so the store answers 412 if the key exists.
	PresignPut(ctx context.Context, key string, ttl time.Duration, createIfAbsent bool) (Signed, error)
	// PresignGet signs a GET of key valid for ttl.
	PresignGet(ctx context.Context, key string, ttl time.Duration) (Signed, error)
	// PresignHead signs a HEAD of key valid for ttl (the agent's check after a 412 on its
	// own PUT, PLAN.md section 2.3).
	PresignHead(ctx context.Context, key string, ttl time.Duration) (Signed, error)
}

// Sentinel errors. Each wraps one domain error kind.
var (
	// ErrExists: a create-if-absent found an object (HTTP 412, or 409 from some stores).
	ErrExists = fmt.Errorf("object exists: %w", domain.ErrConflict)
	// ErrPrecondition: a replace-if-match found a different ETag (HTTP 412 or 409).
	ErrPrecondition = fmt.Errorf("precondition failed: %w", domain.ErrConflict)
	// ErrNotFound: no object at the key (HTTP 404, NoSuchKey).
	ErrNotFound = fmt.Errorf("object not found: %w", domain.ErrNotFound)
	// ErrTooLarge: the object is larger than the caller's bound.
	ErrTooLarge = fmt.Errorf("object larger than the caller's bound: %w", domain.ErrValidation)
	// ErrInvalid: an argument (key, size, ttl, limit) is invalid.
	ErrInvalid = fmt.Errorf("invalid argument: %w", domain.ErrValidation)
)

// Limits.
const (
	// MaxStreamSize is the largest single-part PUT v1 makes (PLAN.md section 2.3).
	MaxStreamSize int64 = 4 << 30
	// MaxKeyLen bounds a full key (root prefix included), as S3 does.
	MaxKeyLen = 1024
	// MaxListLimit is the largest page List returns.
	MaxListLimit = 1000
	// MinPresignTTL and MaxPresignTTL bound a signed URL's lifetime (SigV4 allows 1 s to
	// 7 days).
	MinPresignTTL = time.Second
	MaxPresignTTL = 7 * 24 * time.Hour
)

// CleanPrefix normalises a root prefix: no leading slash, and a trailing slash unless it
// is empty.
func CleanPrefix(p string) string {
	p = strings.TrimLeft(p, "/")
	if p != "" && !strings.HasSuffix(p, "/") {
		p += "/"
	}
	return p
}

// checkKey validates a relative key. Keys are non-empty UTF-8, do not start with "/",
// and contain no empty, "." or ".." segment.
func checkKey(root, key string) error {
	if key == "" {
		return fmt.Errorf("empty key: %w", ErrInvalid)
	}
	if !utf8.ValidString(key) {
		return fmt.Errorf("key is not UTF-8: %w", ErrInvalid)
	}
	if len(root)+len(key) > MaxKeyLen {
		return fmt.Errorf("key longer than %d bytes: %w", MaxKeyLen, ErrInvalid)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("key %q has an empty, \".\" or \"..\" segment: %w", key, ErrInvalid)
		}
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("key %q has a control character: %w", key, ErrInvalid)
		}
	}
	return nil
}

// checkPrefix validates a List prefix or startAfter: it may be empty.
func checkPrefix(root, p string) error {
	if p == "" {
		return nil
	}
	if !utf8.ValidString(p) || strings.HasPrefix(p, "/") || len(root)+len(p) > MaxKeyLen {
		return fmt.Errorf("prefix %q: %w", p, ErrInvalid)
	}
	return nil
}

func checkTTL(ttl time.Duration) error {
	if ttl < MinPresignTTL || ttl > MaxPresignTTL {
		return fmt.Errorf("ttl %s outside [%s, %s]: %w", ttl, MinPresignTTL, MaxPresignTTL, ErrInvalid)
	}
	return nil
}

func checkLimit(limit int) error {
	if limit < 1 || limit > MaxListLimit {
		return fmt.Errorf("list limit %d outside [1, %d]: %w", limit, MaxListLimit, ErrInvalid)
	}
	return nil
}

func checkSize(size int64) error {
	if size < 0 || size > MaxStreamSize {
		return fmt.Errorf("size %d outside [0, %d]: %w", size, MaxStreamSize, ErrInvalid)
	}
	return nil
}

func checkMaxBytes(maxBytes int64) error {
	if maxBytes < 0 {
		return fmt.Errorf("maxBytes %d is negative: %w", maxBytes, ErrInvalid)
	}
	return nil
}

// infra wraps err as an infrastructure error with operation context, keeping err in the
// chain so errors.Is(err, context.DeadlineExceeded) still works.
func infra(op, key string, err error) error {
	return fmt.Errorf("objstore: %s %q: %w: %w", op, key, domain.ErrInfrastructure, err)
}
