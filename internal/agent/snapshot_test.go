// Story: the node's snapshot reports what the blob cache holds and pins.
//
// What these tests prove: used bytes and entries count every cached blob; pinned bytes
// and entries count only blobs an attempt holds, once however many hold them.
// How they probe: a cache indexed from files on disk, pinned and released by hand.
// What they do not prove: fetch reservations (cache_test.go covers the cap) or the
// node's attempt counts.
package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nickstrad/flamethrower/internal/domain"
)

func TestCacheSnapshot(t *testing.T) {
	dir := t.TempDir()
	a, b := []byte("aaaa"), []byte("bbbbbbbbbb")
	for _, blob := range [][]byte{a, b} {
		if err := os.WriteFile(filepath.Join(dir, domain.DigestOf(blob).Hex()), blob, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := NewBlobCache(dir, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	ref := BlobRef{Digest: domain.DigestOf(b), Size: int64(len(b))}
	for range 2 {
		if err := c.Acquire(context.Background(), ref); err != nil {
			t.Fatal(err)
		}
	}
	want := CacheSnapshot{UsedBytes: 14, CapBytes: 100, Entries: 2, PinnedBytes: 10, PinnedEntries: 1}
	if got := c.Snapshot(); got != want {
		t.Fatalf("%+v, want %+v", got, want)
	}
	c.Release(ref.Digest)
	c.Release(ref.Digest)
	want.PinnedBytes, want.PinnedEntries = 0, 0
	if got := c.Snapshot(); got != want {
		t.Fatalf("%+v, want %+v", got, want)
	}
}
