// Story: the in-memory object store behaves like the real one.
//
// What these tests prove: Memory passes the whole objstore contract suite (one winner
// for create-if-absent and compare-and-swap, read-after-write, not-found, size bounds,
// paginated listing, lost responses through Faulty, and signed URLs served by its own
// handler that honour If-None-Match: *, are bound to one key and method, need their
// signed header and expire), so other packages may use it in place of SeaweedFS.
// How they probe: objstoretest.Run against a fresh Memory per subtest, mounted on an
// httptest server for the signed-URL cases; rapid draws family sizes and page sizes; plus
// a clock-driven expiry check and a check that two roots do not see each other.
// What they do not prove: that SeaweedFS behaves the same way (s3_test.go runs the same
// suite against it), or anything about durability across restarts.
package objstore_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/objstore/objstoretest"
)

func newMemory(t *testing.T) objstore.Store {
	m := objstore.NewMemory("root/")
	srv := httptest.NewServer(m.Handler())
	t.Cleanup(srv.Close)
	m.SetBaseURL(srv.URL)
	return m
}

func TestMemoryContract(t *testing.T) {
	objstoretest.Run(t, newMemory)
}

// Two Memory stores never share objects, and a root prefix isolates List.
func TestMemoryRootsAreIsolated(t *testing.T) {
	ctx := context.Background()
	a, b := objstore.NewMemory("a"), objstore.NewMemory("b")
	if err := a.Put(ctx, "k", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Head(ctx, "k"); !errors.Is(err, objstore.ErrNotFound) {
		t.Fatalf("other store sees the key: %v", err)
	}
	items, next, err := a.List(ctx, "", "", 10)
	if err != nil || next != "" || len(items) != 1 || items[0].Key != "k" {
		t.Fatalf("List = %+v, %q, %v; want one item with relative key \"k\"", items, next, err)
	}
}

// Signed-URL expiry follows the injected clock: valid until its expiry second, refused
// after.
func TestMemorySignedExpiryUsesClock(t *testing.T) {
	m := objstore.NewMemory("")
	srv := httptest.NewServer(m.Handler())
	defer srv.Close()
	m.SetBaseURL(srv.URL)
	var mu sync.Mutex
	now := time.Unix(1_000_000, 0)
	m.SetClock(func() time.Time { mu.Lock(); defer mu.Unlock(); return now })
	ctx := context.Background()
	if err := m.Put(ctx, "k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	s, err := m.PresignGet(ctx, "k", 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	get := func() int {
		resp, err := http.Get(s.URL)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	// Signed at 1_000_000 with a 10 s TTL: expiry 1_000_010, inclusive.
	for _, c := range []struct {
		at   int64
		want int
	}{{1_000_000, 200}, {1_000_010, 200}, {1_000_011, 403}} {
		mu.Lock()
		now = time.Unix(c.at, 0)
		mu.Unlock()
		if got := get(); got != c.want {
			t.Errorf("at %d: status %d; want %d", c.at, got, c.want)
		}
	}
}

func TestMemoryPresignNeedsBaseURL(t *testing.T) {
	m := objstore.NewMemory("")
	if _, err := m.PresignGet(context.Background(), "k", time.Minute); err == nil {
		t.Fatal("presign without a base URL succeeded")
	}
}
