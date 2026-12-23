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
	"sync/atomic"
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
	clk     Clock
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
	c := &BlobCache{dir: dir, cap: capBytes, tr: tr, entries: map[string]*cacheEntry{}, changed: make(chan struct{}), clk: RealClock}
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
	c.evict(0) // the cap may be smaller than it was
	return c, nil
}

// UseClock makes the cache read the time (least-recently-used order, the wait for
// space) from clk. Call it before the cache is shared.
func (c *BlobCache) UseClock(clk Clock) { c.clk = clockOr(clk) }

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
			e.lastUsed = c.clk.Now()
			c.mu.Unlock()
			return nil
		}
		c.mu.Unlock()
		if err := c.coalesced(ctx, ref); err != nil {
			return err
		}
	}
}

// abandoned marks a fetch that failed after the ctx it ran under had ended. That says
// nothing about the blob, so callers still waiting for it fetch again.
type abandoned struct{ error }

func (a abandoned) Unwrap() error { return a.error }

// coalesced runs or joins the one fetch of a digest. It returns as soon as ctx ends
// (after its own fetch, if it is the one running it, has cleaned up), and nil when the
// caller should look in the cache again.
func (c *BlobCache) coalesced(ctx context.Context, ref BlobRef) error {
	var running atomic.Bool // this caller's ctx is the one the fetch runs under
	done := c.sf.DoChan(ref.Digest.Hex(), func() (any, error) {
		running.Store(true)
		err := ctx.Err()
		if err == nil {
			err = c.fetch(ctx, ref)
		}
		if err != nil && ctx.Err() != nil {
			err = abandoned{err}
		}
		return nil, err
	})
	var res singleflight.Result
	select {
	case res = <-done:
	case <-ctx.Done():
		if !running.Load() {
			return fmt.Errorf("fetch %s: %w", ref.Digest, ctx.Err())
		}
		res = <-done
	}
	if errors.As(res.Err, new(abandoned)) && ctx.Err() == nil {
		return nil
	}
	return res.Err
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
		c.evict(size)
		if c.used+size <= c.cap {
			c.entries[h] = &cacheEntry{size: size}
			c.used += size
			c.mu.Unlock()
			return nil
		}
		wait := c.changed
		c.mu.Unlock()
		poll, stop := c.clk.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			stop()
			return fmt.Errorf("cache full: %w", ctx.Err())
		case <-wait:
		case <-poll:
		}
		stop()
	}
}

// evict removes unpinned entries, least recently used first, until size more bytes fit
// or none is left. The caller holds mu (or owns c alone).
func (c *BlobCache) evict(size int64) {
	if c.used+size <= c.cap {
		return
	}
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
	// An object longer than its digest's size is wrong bytes, though the transfer
	// stops past the limit with an error of its own.
	if n > ref.Size {
		return fmt.Errorf("%w: %s (more than %d bytes)", ErrBlobCorrupt, ref.Digest, ref.Size)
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
	c.entries[h].lastUsed = c.clk.Now()
	c.mu.Unlock()
	ok = true
	return nil
}
