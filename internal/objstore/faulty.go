package objstore

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// Op names a Store method for fault rules.
type Op string

// The Store operations a rule can match.
const (
	OpPut            Op = "Put"
	OpPutStream      Op = "PutStream"
	OpCreateIfAbsent Op = "CreateIfAbsent"
	OpReplaceIfMatch Op = "ReplaceIfMatch"
	OpGet            Op = "Get"
	OpGetStream      Op = "GetStream"
	OpHead           Op = "Head"
	OpList           Op = "List" // matched against the prefix
	OpDelete         Op = "Delete"
	OpPresignPut     Op = "PresignPut"
	OpPresignGet     Op = "PresignGet"
	OpPresignHead    Op = "PresignHead"
)

// Point names a boundary around the inner call.
type Point string

// Before is reached before the inner call is made; After once it has returned (the write,
// if any, is durable) and before the caller sees the answer.
const (
	Before Point = "before"
	After  Point = "after"
)

// KeyMatch selects keys for a rule.
type KeyMatch func(key string) bool

// AnyKey matches every key.
func AnyKey(string) bool { return true }

// KeyIs matches exactly k.
func KeyIs(k string) KeyMatch { return func(key string) bool { return key == k } }

// KeyPrefix matches keys starting with p.
func KeyPrefix(p string) KeyMatch { return func(key string) bool { return strings.HasPrefix(key, p) } }

// Injected errors. Both wrap domain.ErrInfrastructure, as a real network fault would.
var (
	// ErrInjected is returned by FailNext rules; the inner call was not made.
	ErrInjected = fmt.Errorf("injected failure: %w", domain.ErrInfrastructure)
	// ErrLostResponse is returned by LoseResponses rules; the inner call WAS made and its
	// answer (success or error) discarded.
	ErrLostResponse = fmt.Errorf("lost response (injected): %w", domain.ErrInfrastructure)
)

// Faulty wraps a Store and injects faults by rule. It owns no scheduler: a barrier blocks
// the real goroutine making the call until the test releases it, and every other call
// proceeds normally.
//
//   - Hold(op, point, keys) returns a Barrier that blocks every matching call at point
//     until Release. Barrier.WaitArrived lets the test wait until n calls are held.
//   - FailNext(op, keys, n): the next n matching calls fail with ErrInjected without
//     reaching the inner store.
//   - LoseResponses(op, keys, n): the next n matching calls reach the inner store, then
//     return ErrLostResponse instead of its answer.
//
// Order within one call: Before barriers, FailNext, the inner call, After barriers,
// LoseResponses. Faulty is safe for concurrent use.
type Faulty struct {
	inner Store

	mu       sync.Mutex
	barriers []*Barrier
	counted  []*countRule
}

type countRule struct {
	op   Op
	keys KeyMatch
	left int
	lose bool // true: lose the response; false: fail before the call
}

// NewFaulty wraps inner with no rules.
func NewFaulty(inner Store) *Faulty { return &Faulty{inner: inner} }

// Barrier holds matching calls at one point until released. Once released it stays
// open.
type Barrier struct {
	op    Op
	point Point
	keys  KeyMatch

	release chan struct{}
	once    sync.Once

	mu      sync.Mutex
	arrived int
	changed chan struct{} // closed and replaced on every arrival
}

// Hold installs a barrier at point for op calls whose key matches.
func (f *Faulty) Hold(op Op, point Point, keys KeyMatch) *Barrier {
	b := &Barrier{op: op, point: point, keys: keys, release: make(chan struct{}), changed: make(chan struct{})}
	f.mu.Lock()
	f.barriers = append(f.barriers, b)
	f.mu.Unlock()
	return b
}

// Release lets every held call and every later matching call through.
func (b *Barrier) Release() { b.once.Do(func() { close(b.release) }) }

// Arrived reports how many calls have reached the barrier so far.
func (b *Barrier) Arrived() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.arrived
}

// WaitArrived blocks until at least n calls have reached the barrier, or ctx ends.
func (b *Barrier) WaitArrived(ctx context.Context, n int) error {
	for {
		b.mu.Lock()
		got, ch := b.arrived, b.changed
		b.mu.Unlock()
		if got >= n {
			return nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return fmt.Errorf("barrier %s/%s: %d of %d arrived: %w", b.op, b.point, got, n, ctx.Err())
		}
	}
}

func (b *Barrier) arrive() {
	b.mu.Lock()
	b.arrived++
	close(b.changed)
	b.changed = make(chan struct{})
	b.mu.Unlock()
}

// FailNext makes the next n matching calls fail with ErrInjected before the inner call.
func (f *Faulty) FailNext(op Op, keys KeyMatch, n int) {
	f.mu.Lock()
	f.counted = append(f.counted, &countRule{op: op, keys: keys, left: n})
	f.mu.Unlock()
}

// LoseResponses makes the next n matching calls perform the inner call, then return
// ErrLostResponse.
func (f *Faulty) LoseResponses(op Op, keys KeyMatch, n int) {
	f.mu.Lock()
	f.counted = append(f.counted, &countRule{op: op, keys: keys, left: n, lose: true})
	f.mu.Unlock()
}

// Reset releases every barrier and removes every rule.
func (f *Faulty) Reset() {
	f.mu.Lock()
	bs := f.barriers
	f.barriers, f.counted = nil, nil
	f.mu.Unlock()
	for _, b := range bs {
		b.Release()
	}
}

// take consumes one unit of the first matching counted rule of the given kind.
func (f *Faulty) take(op Op, key string, lose bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.counted {
		if r.op == op && r.lose == lose && r.left > 0 && r.keys(key) {
			r.left--
			return true
		}
	}
	return false
}

func (f *Faulty) gate(ctx context.Context, op Op, point Point, key string) error {
	f.mu.Lock()
	var hold []*Barrier
	for _, b := range f.barriers {
		if b.op == op && b.point == point && b.keys(key) {
			hold = append(hold, b)
		}
	}
	f.mu.Unlock()
	for _, b := range hold {
		b.arrive()
		select {
		case <-b.release:
		case <-ctx.Done():
			return infra(string(op), key, fmt.Errorf("held at %s barrier: %w", point, ctx.Err()))
		}
	}
	return nil
}

// around runs call inside the rules for op and key.
func (f *Faulty) around(ctx context.Context, op Op, key string, call func() error) error {
	if err := f.gate(ctx, op, Before, key); err != nil {
		return err
	}
	if f.take(op, key, false) {
		return fmt.Errorf("objstore: %s %q: %w", op, key, ErrInjected)
	}
	err := call()
	if gerr := f.gate(ctx, op, After, key); gerr != nil {
		return gerr
	}
	if f.take(op, key, true) {
		return fmt.Errorf("objstore: %s %q: %w", op, key, ErrLostResponse)
	}
	return err
}

// Put implements Store.
func (f *Faulty) Put(ctx context.Context, key string, body []byte) error {
	return f.around(ctx, OpPut, key, func() error { return f.inner.Put(ctx, key, body) })
}

// PutStream implements Store.
func (f *Faulty) PutStream(ctx context.Context, key string, r io.Reader, size int64) error {
	return f.around(ctx, OpPutStream, key, func() error { return f.inner.PutStream(ctx, key, r, size) })
}

// CreateIfAbsent implements Store.
func (f *Faulty) CreateIfAbsent(ctx context.Context, key string, body []byte) error {
	return f.around(ctx, OpCreateIfAbsent, key, func() error { return f.inner.CreateIfAbsent(ctx, key, body) })
}

// ReplaceIfMatch implements Store.
func (f *Faulty) ReplaceIfMatch(ctx context.Context, key string, body []byte, etag string) (string, error) {
	var out string
	err := f.around(ctx, OpReplaceIfMatch, key, func() (err error) {
		out, err = f.inner.ReplaceIfMatch(ctx, key, body, etag)
		return err
	})
	if err != nil {
		return "", err
	}
	return out, nil
}

// Get implements Store.
func (f *Faulty) Get(ctx context.Context, key string, maxBytes int64) ([]byte, string, error) {
	var body []byte
	var etag string
	err := f.around(ctx, OpGet, key, func() (err error) {
		body, etag, err = f.inner.Get(ctx, key, maxBytes)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	return body, etag, nil
}

// GetStream implements Store.
func (f *Faulty) GetStream(ctx context.Context, key string) (io.ReadCloser, Info, error) {
	var rc io.ReadCloser
	var info Info
	err := f.around(ctx, OpGetStream, key, func() (err error) {
		rc, info, err = f.inner.GetStream(ctx, key)
		return err
	})
	if err != nil {
		if rc != nil {
			_ = rc.Close() // the response is being discarded; its close error is moot
		}
		return nil, Info{}, err
	}
	return rc, info, nil
}

// Head implements Store.
func (f *Faulty) Head(ctx context.Context, key string) (Info, error) {
	var info Info
	err := f.around(ctx, OpHead, key, func() (err error) {
		info, err = f.inner.Head(ctx, key)
		return err
	})
	if err != nil {
		return Info{}, err
	}
	return info, nil
}

// List implements Store. Rules match against prefix.
func (f *Faulty) List(ctx context.Context, prefix, startAfter string, limit int) ([]Info, string, error) {
	var items []Info
	var next string
	err := f.around(ctx, OpList, prefix, func() (err error) {
		items, next, err = f.inner.List(ctx, prefix, startAfter, limit)
		return err
	})
	if err != nil {
		return nil, "", err
	}
	return items, next, nil
}

// Delete implements Store.
func (f *Faulty) Delete(ctx context.Context, key string) error {
	return f.around(ctx, OpDelete, key, func() error { return f.inner.Delete(ctx, key) })
}

// PresignPut implements Store.
func (f *Faulty) PresignPut(ctx context.Context, key string, ttl time.Duration, createIfAbsent bool) (Signed, error) {
	var s Signed
	err := f.around(ctx, OpPresignPut, key, func() (err error) {
		s, err = f.inner.PresignPut(ctx, key, ttl, createIfAbsent)
		return err
	})
	if err != nil {
		return Signed{}, err
	}
	return s, nil
}

// PresignHead implements Store.
func (f *Faulty) PresignHead(ctx context.Context, key string, ttl time.Duration) (Signed, error) {
	var s Signed
	err := f.around(ctx, OpPresignHead, key, func() (err error) {
		s, err = f.inner.PresignHead(ctx, key, ttl)
		return err
	})
	if err != nil {
		return Signed{}, err
	}
	return s, nil
}

// PresignGet implements Store.
func (f *Faulty) PresignGet(ctx context.Context, key string, ttl time.Duration) (Signed, error) {
	var s Signed
	err := f.around(ctx, OpPresignGet, key, func() (err error) {
		s, err = f.inner.PresignGet(ctx, key, ttl)
		return err
	})
	if err != nil {
		return Signed{}, err
	}
	return s, nil
}

var _ Store = (*Faulty)(nil)
