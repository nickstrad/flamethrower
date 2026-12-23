package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// ErrBlobCorrupt is returned when a downloaded blob does not hash to its digest. The
// bytes are discarded, never cached.
var ErrBlobCorrupt = errors.New("blob corrupt")

// BlobCache is the node's content-addressed blob cache (PLAN.md section 4, step 2).
// Fetches of one digest are coalesced; a fetch reserves its size before it starts;
// entries are pinned while an attempt uses them and are never evicted while pinned; the
// cap is never exceeded; a fetch that cannot reserve waits (inside the caller's ctx).
type BlobCache struct {
	dir string
	cap int64
	tr  Transfer

	mu      sync.Mutex
	used    int64 // bytes of entries plus reservations
	entries map[string]*cacheEntry
	sf      singleflight.Group
	changed chan struct{} // closed and replaced whenever space may have been freed
}

type cacheEntry struct {
	size     int64
	pins     int
	lastUsed time.Time
	ready    bool
}

// NewBlobCache opens (and indexes) a cache directory.
func NewBlobCache(dir string, capBytes int64, tr Transfer) (*BlobCache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	c := &BlobCache{dir: dir, cap: capBytes, tr: tr, entries: map[string]*cacheEntry{}, changed: make(chan struct{})}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range ents {
		info, err := e.Info()
		if err != nil || !e.Type().IsRegular() {
			continue
		}
		if _, err := domain.ParseDigest("sha256:" + e.Name()); err != nil {
			_ = os.Remove(filepath.Join(dir, e.Name())) // partial download
			continue
		}
		c.entries[e.Name()] = &cacheEntry{size: info.Size(), lastUsed: info.ModTime(), ready: true}
		c.used += info.Size()
	}
	return c, nil
}

// Path is where a ready blob lives.
func (c *BlobCache) Path(d domain.Digest) string { return filepath.Join(c.dir, d.Hex()) }

// Stats reports usage.
func (c *BlobCache) Stats() (used, capBytes int64, entries int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used, c.cap, len(c.entries)
}

func (c *BlobCache) signal() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// Acquire makes the blob present and pins it. The caller must Release it.
func (c *BlobCache) Acquire(ctx context.Context, ref BlobRef) error {
	h := ref.Digest.Hex()
	for {
		c.mu.Lock()
		if e, ok := c.entries[h]; ok && e.ready {
			e.pins++
			e.lastUsed = time.Now()
			c.mu.Unlock()
			return nil
		}
		c.mu.Unlock()
		_, err, _ := c.sf.Do(h, func() (any, error) { return nil, c.fetch(ctx, ref) })
		if err != nil {
			return err
		}
	}
}

// Release unpins a blob.
func (c *BlobCache) Release(d domain.Digest) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[d.Hex()]; ok && e.pins > 0 {
		e.pins--
		if e.pins == 0 {
			c.signal()
		}
	}
}

// reserve waits until size bytes can be reserved, evicting unpinned entries LRU-first.
func (c *BlobCache) reserve(ctx context.Context, h string, size int64) error {
	if size > c.cap {
		return fmt.Errorf("%w: blob of %d bytes exceeds the cache cap %d", domain.ErrValidation, size, c.cap)
	}
	for {
		c.mu.Lock()
		if _, ok := c.entries[h]; ok {
			c.mu.Unlock()
			return nil // someone else holds it
		}
		if c.used+size > c.cap {
			var victims []string
			for k, e := range c.entries {
				if e.ready && e.pins == 0 {
					victims = append(victims, k)
				}
			}
			sort.Slice(victims, func(i, j int) bool { return c.entries[victims[i]].lastUsed.Before(c.entries[victims[j]].lastUsed) })
			for _, k := range victims {
				if c.used+size <= c.cap {
					break
				}
				_ = os.Remove(filepath.Join(c.dir, k))
				c.used -= c.entries[k].size
				delete(c.entries, k)
			}
		}
		if c.used+size <= c.cap {
			c.entries[h] = &cacheEntry{size: size}
			c.used += size
			c.mu.Unlock()
			return nil
		}
		wait := c.changed
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return fmt.Errorf("cache full: %w", ctx.Err())
		case <-wait:
		case <-time.After(time.Second):
		}
	}
}

func (c *BlobCache) unreserve(h string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[h]; ok && !e.ready {
		c.used -= e.size
		delete(c.entries, h)
		c.signal()
	}
}

func (c *BlobCache) fetch(ctx context.Context, ref BlobRef) error {
	h := ref.Digest.Hex()
	if err := c.reserve(ctx, h, ref.Size); err != nil {
		return err
	}
	c.mu.Lock()
	if e := c.entries[h]; e != nil && e.ready {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()
	tmp, err := os.CreateTemp(c.dir, ".part-*")
	if err != nil {
		c.unreserve(h)
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp.Name())
			c.unreserve(h)
		}
	}()
	hs := sha256.New()
	n, err := c.tr.Get(ctx, ref.Get, io.MultiWriter(tmp, hs), ref.Size)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("fetch %s: %w", ref.Digest, err)
	}
	if n != ref.Size || hex.EncodeToString(hs.Sum(nil)) != h {
		return fmt.Errorf("%w: %s (%d bytes)", ErrBlobCorrupt, ref.Digest, n)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(c.dir, h)); err != nil {
		return err
	}
	c.mu.Lock()
	c.entries[h].ready = true
	c.entries[h].lastUsed = time.Now()
	c.mu.Unlock()
	ok = true
	return nil
}
