// Package objstoretest is the object-store contract suite (PLAN.md section 7, layer 5;
// CODING-APPROACH.md section 8.2). Every objstore.Store implementation runs it: the
// in-memory fake from memory_test.go, SeaweedFS from s3_test.go. A fake that has not
// passed it may not be used in another test.
//
// It is test-only code: it imports testing and pgregory.net/rapid and is linked into no
// binary.
package objstoretest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
)

// Options tunes the suite for a slow or shared backend.
type Options struct {
	// MaxChecks caps how many rapid cases a property runs against the store (0: no cap,
	// rapid's -rapid.checks decides). Cases past the cap pass without touching the store.
	MaxChecks int
}

// Run runs the whole contract suite. newStore returns a store with its own empty root
// prefix; the suite calls it once per subtest.
func Run(t *testing.T, newStore func(t *testing.T) objstore.Store) {
	RunWith(t, Options{}, newStore)
}

// RunWith is Run with options.
func RunWith(t *testing.T, opts Options, newStore func(t *testing.T) objstore.Store) {
	c := &suite{opts: opts, newStore: newStore}
	t.Run("ReadAfterWrite", c.readAfterWrite)
	t.Run("NotFound", c.notFound)
	t.Run("GetBound", c.getBound)
	t.Run("StreamRoundTrip", c.streamRoundTrip)
	t.Run("InvalidArguments", c.invalidArguments)
	t.Run("CreateIfAbsentTwice", c.createTwice)
	t.Run("CreateIfAbsentOneWinner", c.createOneWinner)
	t.Run("ReplaceIfMatchOneWinner", c.replaceOneWinner)
	t.Run("ReplaceIfMatchStaleOrAbsent", c.replaceStaleOrAbsent)
	t.Run("ListPages", c.listPages)
	t.Run("ListReportsWriteTime", c.listWriteTime)
	t.Run("LostResponseOtherBodyWon", c.lostResponseOtherWon)
	t.Run("LostResponseOwnBodyWon", c.lostResponseOwnWon)
	t.Run("LostResponseReplace", c.lostResponseReplace)
	t.Run("SignedGet", c.signedGet)
	t.Run("SignedHead", c.signedHead)
	t.Run("SignedConditionalPut", c.signedConditionalPut)
	t.Run("SignedPutUnconditional", c.signedPutUnconditional)
	t.Run("SignedURLBoundToKeyAndMethod", c.signedBound)
	t.Run("SignedURLNeedsSignedHeader", c.signedNeedsHeader)
	t.Run("SignedURLExpires", c.signedExpires)
}

type suite struct {
	opts     Options
	newStore func(t *testing.T) objstore.Store
}

func ctxFor(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func randHex(t interface{ Fatalf(string, ...any) }, n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("crypto/rand: %v", err)
	}
	return hex.EncodeToString(b)
}

// capped reports whether a rapid case past the cap should be skipped.
func (c *suite) capped(n *atomic.Int64) bool {
	return c.opts.MaxChecks > 0 && n.Add(1) > int64(c.opts.MaxChecks)
}

func mustGet(ctx context.Context, t testing.TB, st objstore.Store, key string) ([]byte, string) {
	t.Helper()
	b, etag, err := st.Get(ctx, key, 1<<20)
	if err != nil {
		t.Fatalf("Get(%q): %v", key, err)
	}
	return b, etag
}

func (c *suite) readAfterWrite(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "raw/obj.json"
	if err := st.Put(ctx, key, []byte("one")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	body, etag := mustGet(ctx, t, st, key)
	if string(body) != "one" || etag == "" {
		t.Fatalf("Get after Put = %q, etag %q; want \"one\" and an etag", body, etag)
	}
	info, err := st.Head(ctx, key)
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	// "one" is 3 bytes; Head's ETag is the same opaque token Get returned.
	if info.Size != 3 || info.ETag != etag || info.Key != key {
		t.Fatalf("Head = %+v; want size 3, etag %q, key %q", info, etag, key)
	}
	if err := st.Put(ctx, key, []byte("second")); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	body2, etag2 := mustGet(ctx, t, st, key)
	if string(body2) != "second" || etag2 == etag {
		t.Fatalf("Get after overwrite = %q, etag %q (old %q); want \"second\" and a new etag", body2, etag2, etag)
	}
	if err := st.Put(ctx, "raw/empty", nil); err != nil {
		t.Fatalf("Put empty: %v", err)
	}
	if b, _ := mustGet(ctx, t, st, "raw/empty"); len(b) != 0 {
		t.Fatalf("empty object read back as %d bytes", len(b))
	}
}

func (c *suite) notFound(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "nf/missing"
	if _, _, err := st.Get(ctx, key, 10); !errors.Is(err, objstore.ErrNotFound) || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Get missing: %v; want ErrNotFound wrapping domain.ErrNotFound", err)
	}
	if _, err := st.Head(ctx, key); !errors.Is(err, objstore.ErrNotFound) {
		t.Fatalf("Head missing: %v; want ErrNotFound", err)
	}
	if _, _, err := st.GetStream(ctx, key); !errors.Is(err, objstore.ErrNotFound) {
		t.Fatalf("GetStream missing: %v; want ErrNotFound", err)
	}
	if err := st.Delete(ctx, key); err != nil {
		t.Fatalf("Delete missing: %v; want nil", err)
	}
	if err := st.Put(ctx, key, []byte("x")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := st.Delete(ctx, key); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, _, err := st.Get(ctx, key, 10); !errors.Is(err, objstore.ErrNotFound) {
		t.Fatalf("Get after Delete: %v; want ErrNotFound", err)
	}
	// A create-if-absent after a delete succeeds.
	if err := st.CreateIfAbsent(ctx, key, []byte("y")); err != nil {
		t.Fatalf("CreateIfAbsent after Delete: %v", err)
	}
}

func (c *suite) getBound(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "bound/ten"
	if err := st.Put(ctx, key, []byte("0123456789")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	// Ten bytes: a bound of exactly 10 reads it, a bound of 9 refuses it.
	if b, _, err := st.Get(ctx, key, 10); err != nil || len(b) != 10 {
		t.Fatalf("Get bound 10 = %d bytes, %v; want 10 bytes", len(b), err)
	}
	if _, _, err := st.Get(ctx, key, 9); !errors.Is(err, objstore.ErrTooLarge) || !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("Get bound 9: %v; want ErrTooLarge wrapping domain.ErrValidation", err)
	}
}

func (c *suite) streamRoundTrip(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	// 1 MiB + 1 byte, so nothing lines up with a power-of-two buffer.
	data := make([]byte, 1<<20+1)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]io.Reader{
		"seekable":   bytes.NewReader(data),
		"unseekable": io.MultiReader(bytes.NewReader(data[:100]), bytes.NewReader(data[100:])),
	} {
		key := "stream/" + name
		if err := st.PutStream(ctx, key, r, int64(len(data))); err != nil {
			t.Fatalf("PutStream %s: %v", name, err)
		}
		rc, info, err := st.GetStream(ctx, key)
		if err != nil {
			t.Fatalf("GetStream %s: %v", name, err)
		}
		got, err := io.ReadAll(rc)
		if cerr := rc.Close(); cerr != nil {
			t.Fatalf("Close: %v", cerr)
		}
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if !bytes.Equal(got, data) || info.Size != int64(len(data)) || info.ETag == "" {
			t.Fatalf("%s: read %d bytes (equal=%v), info %+v; want %d identical bytes", name, len(got), bytes.Equal(got, data), info, len(data))
		}
	}
	if err := st.PutStream(ctx, "stream/neg", bytes.NewReader(nil), -1); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("PutStream size -1: %v; want validation", err)
	}
}

func (c *suite) invalidArguments(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	for _, key := range []string{"", "/abs", "a//b", "a/../b", "a/./b", "trailing/", "ctl\x01"} {
		if err := st.Put(ctx, key, nil); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("Put(%q): %v; want validation", key, err)
		}
	}
	for _, limit := range []int{0, -1, objstore.MaxListLimit + 1} {
		if _, _, err := st.List(ctx, "", "", limit); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("List limit %d: %v; want validation", limit, err)
		}
	}
	if _, err := st.PresignGet(ctx, "k", 0); !errors.Is(err, domain.ErrValidation) {
		t.Errorf("PresignGet ttl 0: %v; want validation", err)
	}
}

func (c *suite) createTwice(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "once/spec.json"
	if err := st.CreateIfAbsent(ctx, key, []byte("first")); err != nil {
		t.Fatalf("first create: %v", err)
	}
	err := st.CreateIfAbsent(ctx, key, []byte("second"))
	if !errors.Is(err, objstore.ErrExists) || !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("second create: %v; want ErrExists wrapping domain.ErrConflict", err)
	}
	if b, _ := mustGet(ctx, t, st, key); string(b) != "first" {
		t.Fatalf("body after refused create = %q; want \"first\"", b)
	}
}

// release starts n goroutines that each wait on a shared start signal, run f(i), and
// record its error; it returns once all have finished.
func race(n int, f func(i int) error) []error {
	errs := make([]error, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = f(i)
		}()
	}
	close(start)
	wg.Wait()
	return errs
}

// Pins: I4, I11 (at most one spec or result per key: the store's create-if-absent admits
// exactly one writer, and the stored bytes are that writer's).
func (c *suite) createOneWinner(t *testing.T) {
	st := c.newStore(t)
	var n atomic.Int64
	rapid.Check(t, func(rt *rapid.T) {
		writers := rapid.IntRange(2, 8).Draw(rt, "writers")
		tail := rapid.SliceOfN(rapid.Byte(), 0, 64).Draw(rt, "tail")
		if c.capped(&n) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		key := "family/create/" + randHex(rt, 8)
		bodies := make([][]byte, writers)
		for i := range bodies {
			bodies[i] = append([]byte(fmt.Sprintf("writer-%d:", i)), tail...) // distinct by index
		}
		errs := race(writers, func(i int) error { return st.CreateIfAbsent(ctx, key, bodies[i]) })
		winner := -1
		for i, err := range errs {
			switch {
			case err == nil:
				if winner >= 0 {
					rt.Fatalf("writers %d and %d both created %q", winner, i, key)
				}
				winner = i
			case errors.Is(err, objstore.ErrExists):
			default:
				rt.Fatalf("writer %d: %v; want nil or ErrExists", i, err)
			}
		}
		if winner < 0 {
			rt.Fatalf("no writer won among %d: %v", writers, errs)
		}
		for range 2 { // read twice: the bytes must not change
			b, _, err := st.Get(ctx, key, 1<<20)
			if err != nil || !bytes.Equal(b, bodies[winner]) {
				rt.Fatalf("stored %q, %v; want winner %d's body %q", b, err, winner, bodies[winner])
			}
		}
	})
}

// Pins: I4 (the one mutable kind, image tags, moves by compare-and-swap: one winner).
func (c *suite) replaceOneWinner(t *testing.T) {
	st := c.newStore(t)
	var n atomic.Int64
	rapid.Check(t, func(rt *rapid.T) {
		casers := rapid.IntRange(2, 8).Draw(rt, "casers")
		if c.capped(&n) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		key := "family/cas/" + randHex(rt, 8)
		if err := st.Put(ctx, key, []byte("v0")); err != nil {
			rt.Fatalf("Put: %v", err)
		}
		info, err := st.Head(ctx, key)
		if err != nil {
			rt.Fatalf("Head: %v", err)
		}
		bodies := make([][]byte, casers)
		etags := make([]string, casers)
		for i := range bodies {
			bodies[i] = []byte(fmt.Sprintf("v1-from-%d", i))
		}
		errs := race(casers, func(i int) (err error) {
			etags[i], err = st.ReplaceIfMatch(ctx, key, bodies[i], info.ETag)
			return err
		})
		winner := -1
		for i, err := range errs {
			switch {
			case err == nil:
				if winner >= 0 {
					rt.Fatalf("casers %d and %d both replaced %q", winner, i, key)
				}
				winner = i
			case errors.Is(err, objstore.ErrPrecondition) && errors.Is(err, domain.ErrConflict):
			default:
				rt.Fatalf("caser %d: %v; want nil or ErrPrecondition", i, err)
			}
		}
		if winner < 0 {
			rt.Fatalf("no caser won among %d: %v", casers, errs)
		}
		b, etag, err := st.Get(ctx, key, 1<<20)
		if err != nil || !bytes.Equal(b, bodies[winner]) || etag != etags[winner] {
			rt.Fatalf("stored %q etag %q, %v; want winner %d's body %q etag %q", b, etag, err, winner, bodies[winner], etags[winner])
		}
	})
}

func (c *suite) replaceStaleOrAbsent(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "images/base/latest.json"
	if err := st.Put(ctx, key, []byte("a")); err != nil {
		t.Fatal(err)
	}
	_, old := mustGet(ctx, t, st, key)
	newTag, err := st.ReplaceIfMatch(ctx, key, []byte("b"), old)
	if err != nil {
		t.Fatalf("replace with current etag: %v", err)
	}
	if _, err := st.ReplaceIfMatch(ctx, key, []byte("c"), old); !errors.Is(err, objstore.ErrPrecondition) {
		t.Fatalf("replace with stale etag: %v; want ErrPrecondition", err)
	}
	if b, etag := mustGet(ctx, t, st, key); string(b) != "b" || etag != newTag {
		t.Fatalf("after stale replace: %q etag %q; want \"b\" etag %q", b, etag, newTag)
	}
	// An absent key is "not replaced": ErrPrecondition (SeaweedFS, Memory) or ErrNotFound.
	_, err = st.ReplaceIfMatch(ctx, "images/base/absent.json", []byte("x"), old)
	if !errors.Is(err, objstore.ErrPrecondition) && !errors.Is(err, objstore.ErrNotFound) {
		t.Fatalf("replace absent key: %v; want ErrPrecondition or ErrNotFound", err)
	}
	if _, _, err := st.Get(ctx, "images/base/absent.json", 10); !errors.Is(err, objstore.ErrNotFound) {
		t.Fatalf("absent key after refused replace: %v; want ErrNotFound", err)
	}
}

// listAll pages through prefix with limit, checking each page's size.
func listAll(ctx context.Context, st objstore.Store, prefix, startAfter string, limit int) ([]objstore.Info, int, error) {
	var all []objstore.Info
	pages := 0
	for {
		items, next, err := st.List(ctx, prefix, startAfter, limit)
		if err != nil {
			return nil, pages, err
		}
		pages++
		if len(items) > limit {
			return nil, pages, fmt.Errorf("page of %d items for limit %d", len(items), limit)
		}
		all = append(all, items...)
		if next == "" {
			return all, pages, nil
		}
		if next <= startAfter && startAfter != "" {
			return nil, pages, fmt.Errorf("next %q does not advance past %q", next, startAfter)
		}
		startAfter = next
		if pages > 10_000 {
			return nil, pages, errors.New("listing does not terminate")
		}
	}
}

func keysOf(items []objstore.Info) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Key
	}
	return out
}

func equalKeys(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Keys are fixed-width under each level so the store's listing order is byte order
// (SeaweedFS differs only where "/" and a smaller byte meet at one position).
// listWriteTime: a listing says when each object was last written (GET /v1/images shows
// it for a tag, N4). The store's clock is not ours, so the check is loose: within an hour
// of now, and not earlier after a replace.
func (c *suite) listWriteTime(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "images/listed/one.json"
	if err := st.CreateIfAbsent(ctx, key, []byte("a")); err != nil {
		t.Fatalf("create: %v", err)
	}
	first := listOne(ctx, t, st, key)
	if d := time.Since(first.Modified); first.Modified.IsZero() || d > time.Hour || d < -time.Hour {
		t.Fatalf("listed write time %v, now %v", first.Modified, time.Now())
	}
	_, etag := mustGet(ctx, t, st, key)
	if _, err := st.ReplaceIfMatch(ctx, key, []byte("b"), etag); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if again := listOne(ctx, t, st, key); again.Modified.Before(first.Modified) {
		t.Fatalf("write time went back after a replace: %v then %v", first.Modified, again.Modified)
	}
}

func listOne(ctx context.Context, t *testing.T, st objstore.Store, key string) objstore.Info {
	items, _, err := st.List(ctx, key, "", 10)
	if err != nil || len(items) != 1 || items[0].Key != key {
		t.Fatalf("list %s: %v %v", key, items, err)
	}
	return items[0]
}

func (c *suite) listPages(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	var want []string // byte order: a/k00..a/k09, b/k00.., c/k00..
	for _, p := range []string{"a", "b", "c"} {
		for i := range 10 {
			want = append(want, fmt.Sprintf("list/%s/k%02d", p, i))
		}
	}
	decoys := []string{"lis/k00", "listx/a/k00", "a/k00", "zz/list/a/k00"}
	for _, k := range append(append([]string{}, want...), decoys...) {
		if err := st.Put(ctx, k, []byte(k)); err != nil {
			t.Fatalf("Put %q: %v", k, err)
		}
	}
	// 30 keys in pages of 7: 7+7+7+7+2, so 5 pages (a store may add one empty page when
	// the count is a multiple of the limit; 30 is not one of 7).
	got, pages, err := listAll(ctx, st, "list/", "", 7)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if !equalKeys(keysOf(got), want) {
		t.Fatalf("list in pages of 7:\n got %q\nwant %q", keysOf(got), want)
	}
	if pages != 5 {
		t.Errorf("pages = %d; want 5", pages)
	}
	for _, it := range got {
		if it.Size != int64(len(it.Key)) {
			t.Fatalf("listed %q with size %d; want %d", it.Key, it.Size, len(it.Key))
		}
	}
	// A listed ETag is the same token Head and Get give, so it can drive ReplaceIfMatch.
	head, err := st.Head(ctx, got[0].Key)
	if err != nil || head.ETag != got[0].ETag {
		t.Fatalf("Head(%q) etag %q, %v; List gave %q", got[0].Key, head.ETag, err, got[0].ETag)
	}
	// Sub-prefix isolation.
	gotB, _, err := listAll(ctx, st, "list/b/", "", 4)
	if err != nil || !equalKeys(keysOf(gotB), want[10:20]) {
		t.Fatalf("list list/b/: %q, %v; want %q", keysOf(gotB), err, want[10:20])
	}
	// startAfter honoured: after list/a/k04 comes list/a/k05 (index 5).
	gotAfter, _, err := listAll(ctx, st, "list/", "list/a/k04", 1000)
	if err != nil || !equalKeys(keysOf(gotAfter), want[5:]) {
		t.Fatalf("list after list/a/k04: %q, %v; want %q", keysOf(gotAfter), err, want[5:])
	}
	// startAfter sorting before the prefix changes nothing; after the last key, nothing.
	if g, _, err := listAll(ctx, st, "list/", "a", 1000); err != nil || !equalKeys(keysOf(g), want) {
		t.Fatalf("list after \"a\": %q, %v; want all 30", keysOf(g), err)
	}
	if g, _, err := listAll(ctx, st, "list/", "list/c/k09", 1000); err != nil || len(g) != 0 {
		t.Fatalf("list after last key: %q, %v; want none", keysOf(g), err)
	}
	if g, _, err := listAll(ctx, st, "nothing/", "", 5); err != nil || len(g) != 0 {
		t.Fatalf("list empty prefix: %q, %v; want none", keysOf(g), err)
	}
	// Any page size yields every key exactly once, in order.
	var n atomic.Int64
	rapid.Check(t, func(rt *rapid.T) {
		limit := rapid.IntRange(1, 31).Draw(rt, "limit")
		if c.capped(&n) {
			return
		}
		g, _, err := listAll(ctx, st, "list/", "", limit)
		if err != nil || !equalKeys(keysOf(g), want) {
			rt.Fatalf("limit %d: %q, %v", limit, keysOf(g), err)
		}
	})
}

// A writer's response is lost while a different writer wins. The writer sees an
// infrastructure error, retries, gets ErrExists, and reading shows the other body: a 412
// is only decided by reading (PLAN.md section 2.3).
func (c *suite) lostResponseOtherWon(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	f := objstore.NewFaulty(st)
	key := "jobs/j1/result.json"
	held := f.Hold(objstore.OpCreateIfAbsent, objstore.Before, objstore.KeyIs(key))
	f.LoseResponses(objstore.OpCreateIfAbsent, objstore.KeyIs(key), 1)
	done := make(chan error, 1)
	go func() { done <- f.CreateIfAbsent(ctx, key, []byte("mine")) }()
	if err := held.WaitArrived(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateIfAbsent(ctx, key, []byte("theirs")); err != nil { // the other writer
		t.Fatalf("other writer: %v", err)
	}
	held.Release()
	err := <-done
	if !errors.Is(err, objstore.ErrLostResponse) || !errors.Is(err, domain.ErrInfrastructure) || errors.Is(err, domain.ErrConflict) {
		t.Fatalf("first try: %v; want a lost response (infrastructure, not conflict)", err)
	}
	if err := f.CreateIfAbsent(ctx, key, []byte("mine")); !errors.Is(err, objstore.ErrExists) {
		t.Fatalf("retry: %v; want ErrExists", err)
	}
	if b, _ := mustGet(ctx, t, f, key); string(b) != "theirs" {
		t.Fatalf("read back %q; want the other writer's \"theirs\"", b)
	}
}

// The writer's own write landed but its response was lost: the retry's ErrExists is its
// own write, which only reading shows.
func (c *suite) lostResponseOwnWon(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	f := objstore.NewFaulty(st)
	key := "jobs/j2/spec.json"
	f.LoseResponses(objstore.OpCreateIfAbsent, objstore.KeyIs(key), 1)
	if err := f.CreateIfAbsent(ctx, key, []byte("mine")); !errors.Is(err, domain.ErrInfrastructure) {
		t.Fatalf("first try: %v; want infrastructure", err)
	}
	if err := f.CreateIfAbsent(ctx, key, []byte("mine")); !errors.Is(err, objstore.ErrExists) {
		t.Fatalf("retry: %v; want ErrExists", err)
	}
	if b, _ := mustGet(ctx, t, f, key); string(b) != "mine" {
		t.Fatalf("read back %q; want own \"mine\"", b)
	}
}

// A replace whose response was lost: the retry sees ErrPrecondition (its own write moved
// the ETag); re-reading shows what was sent, so the move is done (PLAN.md section 2.3).
func (c *suite) lostResponseReplace(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	f := objstore.NewFaulty(st)
	key := "images/base/v1.json"
	if err := st.Put(ctx, key, []byte("old")); err != nil {
		t.Fatal(err)
	}
	_, etag := mustGet(ctx, t, st, key)
	f.LoseResponses(objstore.OpReplaceIfMatch, objstore.KeyIs(key), 1)
	if _, err := f.ReplaceIfMatch(ctx, key, []byte("new"), etag); !errors.Is(err, domain.ErrInfrastructure) {
		t.Fatalf("first try: %v; want infrastructure", err)
	}
	if _, err := f.ReplaceIfMatch(ctx, key, []byte("new"), etag); !errors.Is(err, objstore.ErrPrecondition) {
		t.Fatalf("retry: %v; want ErrPrecondition", err)
	}
	if b, _ := mustGet(ctx, t, f, key); string(b) != "new" {
		t.Fatalf("read back %q; want \"new\"", b)
	}
}

var httpClient = &http.Client{Timeout: 20 * time.Second}

// send performs a signed request with body (nil for none), applying edit to the request
// first, and returns the status code and response body.
func send(t *testing.T, s objstore.Signed, body []byte, edit func(*http.Request)) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(s.Method, s.URL, rd)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	if edit != nil {
		edit(req)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("%s signed URL: %v", s.Method, err)
	}
	defer resp.Body.Close() //nolint:errcheck // test read side
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, b
}

func (c *suite) signedGet(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "blobs/sha256/ab/signed-get"
	if err := st.Put(ctx, key, []byte("blob bytes")); err != nil {
		t.Fatal(err)
	}
	s, err := st.PresignGet(ctx, key, time.Minute)
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	if s.Method != http.MethodGet {
		t.Fatalf("method %q; want GET", s.Method)
	}
	if code, b := send(t, s, nil, nil); code != http.StatusOK || string(b) != "blob bytes" {
		t.Fatalf("signed GET = %d %q; want 200 \"blob bytes\"", code, b)
	}
	miss, err := st.PresignGet(ctx, "blobs/sha256/ab/absent", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := send(t, miss, nil, nil); code != http.StatusNotFound {
		t.Fatalf("signed GET of absent key = %d; want 404", code)
	}
}

// A signed HEAD answers the object's size and nothing else (PLAN.md section 2.3: the
// agent's check after a 412 on its own PUT), and is bound to its method.
func (c *suite) signedHead(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "jobs/j7/attempts/a1/output.tar"
	if err := st.Put(ctx, key, []byte("twelve bytes")); err != nil {
		t.Fatal(err)
	}
	s, err := st.PresignHead(ctx, key, time.Minute)
	if err != nil {
		t.Fatalf("PresignHead: %v", err)
	}
	if s.Method != http.MethodHead {
		t.Fatalf("method %q; want HEAD", s.Method)
	}
	var length int64 = -1
	code, b := send(t, s, nil, nil)
	if code != http.StatusOK || len(b) != 0 {
		t.Fatalf("signed HEAD = %d with %d body bytes; want 200 and no body", code, len(b))
	}
	req, err := http.NewRequest(s.Method, s.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("signed HEAD: %v", err)
	}
	length = resp.ContentLength
	_ = resp.Body.Close()
	if length != int64(len("twelve bytes")) {
		t.Fatalf("signed HEAD Content-Length = %d; want %d", length, len("twelve bytes"))
	}
	if code, _ := send(t, objstore.Signed{Method: http.MethodGet, URL: s.URL, Headers: s.Headers}, nil, nil); code != http.StatusForbidden {
		t.Fatalf("HEAD URL used for GET = %d; want 403", code)
	}
	miss, err := st.PresignHead(ctx, "jobs/j7/attempts/a1/absent", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := send(t, miss, nil, nil); code != http.StatusNotFound {
		t.Fatalf("signed HEAD of absent key = %d; want 404", code)
	}
}

func (c *suite) signedConditionalPut(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "jobs/j3/attempts/a1/outcome.json"
	s, err := st.PresignPut(ctx, key, time.Minute, true)
	if err != nil {
		t.Fatalf("PresignPut: %v", err)
	}
	if s.Method != http.MethodPut || s.Headers["If-None-Match"] != "*" {
		t.Fatalf("signed = %s with headers %v; want PUT carrying If-None-Match: *", s.Method, s.Headers)
	}
	if code, b := send(t, s, []byte("first"), nil); code != http.StatusOK {
		t.Fatalf("first signed conditional PUT = %d %s; want 200", code, b)
	}
	// The same URL again, and a freshly signed one: both refused with 412.
	if code, _ := send(t, s, []byte("second"), nil); code != http.StatusPreconditionFailed {
		t.Fatalf("second PUT on the same signed URL = %d; want 412", code)
	}
	s2, err := st.PresignPut(ctx, key, time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := send(t, s2, []byte("third"), nil); code != http.StatusPreconditionFailed {
		t.Fatalf("fresh signed conditional PUT on a taken key = %d; want 412", code)
	}
	if b, _ := mustGet(ctx, t, st, key); string(b) != "first" {
		t.Fatalf("body = %q; want \"first\"", b)
	}
}

func (c *suite) signedPutUnconditional(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "blobs/sha256/cd/unconditional"
	s, err := st.PresignPut(ctx, key, time.Minute, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"one", "two"} {
		if code, b := send(t, s, []byte(body), nil); code != http.StatusOK {
			t.Fatalf("unconditional signed PUT %q = %d %s; want 200", body, code, b)
		}
	}
	if b, _ := mustGet(ctx, t, st, key); string(b) != "two" {
		t.Fatalf("body = %q; want \"two\"", b)
	}
}

// A signed URL is for one key and one method.
func (c *suite) signedBound(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "jobs/j4/attempts/a1/outcome.json"
	victim := "jobs/j4/attempts/a1/victim.json"
	s, err := st.PresignPut(ctx, key, time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	other := s
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = path.Join(path.Dir(u.Path), path.Base(victim))
	u.RawPath = ""
	other.URL = u.String()
	if code, _ := send(t, other, []byte("evil"), nil); code != http.StatusForbidden {
		t.Fatalf("signed PUT redirected to another key = %d; want 403", code)
	}
	if _, _, err := st.Get(ctx, victim, 10); !errors.Is(err, objstore.ErrNotFound) {
		t.Fatalf("victim key after refused PUT: %v; want ErrNotFound", err)
	}
	// The PUT URL used for a GET, and a GET URL used for a PUT.
	if code, _ := send(t, objstore.Signed{Method: http.MethodGet, URL: s.URL, Headers: s.Headers}, nil, nil); code != http.StatusForbidden {
		t.Fatalf("PUT URL used for GET = %d; want 403", code)
	}
	g, err := st.PresignGet(ctx, key, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := send(t, objstore.Signed{Method: http.MethodPut, URL: g.URL, Headers: g.Headers}, []byte("evil"), nil); code != http.StatusForbidden {
		t.Fatalf("GET URL used for PUT = %d; want 403", code)
	}
	if _, _, err := st.Get(ctx, key, 10); !errors.Is(err, objstore.ErrNotFound) {
		t.Fatalf("key after refused PUTs: %v; want ErrNotFound", err)
	}
}

// Dropping the signed If-None-Match header must not turn a conditional URL into an
// overwrite.
func (c *suite) signedNeedsHeader(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "jobs/j5/attempts/a1/outcome.json"
	if err := st.Put(ctx, key, []byte("original")); err != nil {
		t.Fatal(err)
	}
	s, err := st.PresignPut(ctx, key, time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	code, _ := send(t, s, []byte("overwrite"), func(r *http.Request) { r.Header.Del("If-None-Match") })
	if code == http.StatusOK {
		t.Fatalf("conditional signed PUT without its If-None-Match header was accepted")
	}
	if code != http.StatusForbidden {
		t.Errorf("conditional signed PUT without its header = %d; want 403", code)
	}
	if b, _ := mustGet(ctx, t, st, key); string(b) != "original" {
		t.Fatalf("body = %q; want \"original\"", b)
	}
}

func (c *suite) signedExpires(t *testing.T) {
	ctx, st := ctxFor(t), c.newStore(t)
	key := "jobs/j6/attempts/a1/outcome.json"
	put, err := st.PresignPut(ctx, key, time.Second, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Put(ctx, "jobs/j6/blob", []byte("b")); err != nil {
		t.Fatal(err)
	}
	get, err := st.PresignGet(ctx, "jobs/j6/blob", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// Signed with a 1 s lifetime at second resolution: 2.5 s later both have expired.
	time.Sleep(2500 * time.Millisecond)
	if code, _ := send(t, put, []byte("late"), nil); code != http.StatusForbidden {
		t.Fatalf("expired signed PUT = %d; want 403", code)
	}
	if code, _ := send(t, get, nil, nil); code != http.StatusForbidden {
		t.Fatalf("expired signed GET = %d; want 403", code)
	}
	if _, _, err := st.Get(ctx, key, 10); !errors.Is(err, objstore.ErrNotFound) {
		t.Fatalf("key after expired PUT: %v; want ErrNotFound", err)
	}
}
