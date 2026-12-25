// Story: a node's blob cache never serves wrong bytes, never exceeds its cap and never
// evicts a blob an attempt is using.
//
// What these tests prove: every file under a digest hashes to it, so a flipped, short,
// long or failed download is never cached; the bytes on disk (partial downloads included)
// stay within the cap, also with overlapping fetches and after reopening with a smaller
// cap; a pinned blob survives any sequence of other acquires, and a blob that cannot fit
// beside the pinned ones fails with the caller's deadline instead of overcommitting;
// concurrent acquires of one digest download once, and one caller giving up neither fails
// the others nor keeps it waiting.
// How they probe: a rapid state machine drives the real cache on real files against a
// model that only counts pins; rapid families run real goroutines held inside a fake
// in-process Transfer so that their fetches overlap. The fake treats maxBytes as
// httpapi.Transfer does.
// What they do not prove: the eviction order (LRU), anything about HTTP or the object
// store, or durability of cached files across a power loss.
package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/domain"
)

const (
	long  = 10 * time.Second     // for calls that must succeed
	short = 5 * time.Millisecond // for calls that cannot fit, so can only time out
)

type fault int

const (
	good fault = iota
	flipped
	truncated
	extended
	broken // the transfer itself fails part way
)

var errBroken = errors.New("connection reset")

// fakeTransfer serves blobs by URL.
type fakeTransfer struct {
	mu      sync.Mutex
	blobs   map[string][]byte
	next    map[string]fault // consumed by the next Get of that URL
	calls   map[string]int
	gate    chan struct{} // while non-nil, Get stops half way until it closes
	entered chan string   // one value per gated Get
}

func (f *fakeTransfer) Get(ctx context.Context, u SignedURL, w io.Writer, maxBytes int64) (int64, error) {
	f.mu.Lock()
	body := bytes.Clone(f.blobs[u.URL])
	mode, gate := f.next[u.URL], f.gate
	delete(f.next, u.URL)
	f.calls[u.URL]++
	f.mu.Unlock()
	switch mode {
	case flipped:
		body[len(body)/2] ^= 0x01
	case truncated:
		body = body[:len(body)-1]
	case extended:
		body = append(body, "more"...)
	}
	if int64(len(body)) > maxBytes {
		body = body[:maxBytes+1]
	}
	half := len(body) / 2
	n, err := w.Write(body[:half])
	if err != nil {
		return int64(n), err
	}
	if gate != nil {
		f.entered <- u.URL
		select {
		case <-gate:
		case <-ctx.Done():
			return int64(n), ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return int64(n), err
	}
	if mode == broken {
		return int64(n), errBroken
	}
	m, err := w.Write(body[half:])
	total := int64(n + m)
	if err == nil && total > maxBytes {
		err = fmt.Errorf("%w: object larger than %d bytes", domain.ErrValidation, maxBytes)
	}
	return total, err
}

func (f *fakeTransfer) Put(context.Context, SignedURL, io.Reader, int64) error {
	return errors.New("the cache never uploads")
}

func (f *fakeTransfer) Head(context.Context, SignedURL) (int64, error) {
	return 0, errors.New("the cache never asks for a HEAD")
}

// hold makes every Get from now on stop half way until the returned func is called.
func (f *fakeTransfer) hold() (release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	gate := make(chan struct{})
	f.gate = gate
	return sync.OnceFunc(func() {
		f.mu.Lock()
		f.gate = nil
		f.mu.Unlock()
		close(gate)
	})
}

func (f *fakeTransfer) count(ref BlobRef) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[ref.Get.URL]
}

// newBlobs makes distinct blobs of the given sizes and a transfer that serves them.
func newBlobs(sizes []int) ([]BlobRef, *fakeTransfer) {
	f := &fakeTransfer{blobs: map[string][]byte{}, next: map[string]fault{}, calls: map[string]int{}, entered: make(chan string, 128)}
	refs := make([]BlobRef, len(sizes))
	for i, n := range sizes {
		b := bytes.Repeat([]byte{byte('a' + i)}, n)
		url := fmt.Sprintf("fake://%d", i)
		f.blobs[url] = b
		refs[i] = BlobRef{Role: "input", Digest: domain.DigestOf(b), Size: int64(n), Get: SignedURL{Method: "GET", URL: url}}
	}
	return refs, f
}

func acquire(c *BlobCache, ref BlobRef, budget time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	return c.Acquire(ctx, ref)
}

func async(ctx context.Context, c *BlobCache, ref BlobRef) <-chan error {
	ch := make(chan error, 1)
	go func() { ch <- c.Acquire(ctx, ref) }()
	return ch
}

type failer interface {
	Helper()
	Fatalf(format string, args ...any)
}

func await[T any](t failer, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(long):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// diskBytes is what the cache directory holds, partial downloads included. The names are
// read in one pass, so files listed together existed together.
func diskBytes(t failer, dir string) (total int64) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read cache dir: %v", err)
	}
	for _, e := range ents {
		if info, err := e.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

// checkCap needs that no space is being freed while it looks. The disk is read first, so
// fetches that are still starting cannot make it look bigger than the reservations.
func checkCap(t failer, c *BlobCache, dir string) {
	t.Helper()
	n := diskBytes(t, dir)
	used, capBytes, _ := c.Stats()
	if used > capBytes {
		t.Fatalf("reserved %d bytes, cap %d", used, capBytes)
	}
	if n > used {
		t.Fatalf("%d bytes on disk, only %d reserved (cap %d)", n, used, capBytes)
	}
}

// checkBlob fails unless the file at Path(ref) holds exactly the bytes of its digest.
func checkBlob(t failer, c *BlobCache, ref BlobRef) {
	t.Helper()
	b, err := os.ReadFile(c.Path(ref.Digest))
	if err != nil {
		t.Fatalf("pinned blob is gone: %v", err)
	}
	if got := domain.DigestOf(b); got != ref.Digest {
		t.Fatalf("blob at %s hashes to %s", ref.Digest, got)
	}
}

// cacheMachine is the model: the sizes, the cap and the pins. What else is cached is the
// cache's own choice, read from the directory.
type cacheMachine struct {
	dir  string
	cap  int64
	c    *BlobCache
	tr   *fakeTransfer
	refs []BlobRef
	pins []int
}

func (m *cacheMachine) present(k int) bool {
	_, err := os.Stat(m.c.Path(m.refs[k].Digest))
	return err == nil
}

// fits reports whether all of keys can be pinned together with what is pinned now.
func (m *cacheMachine) fits(keys ...int) bool {
	var n int64
	for k, ref := range m.refs {
		if m.pins[k] > 0 || slices.Contains(keys, k) {
			n += ref.Size
		}
	}
	return n <= m.cap
}

// expect acquires k once and holds the outcome to the model.
func (m *cacheMachine) expect(t *rapid.T, k int, mode fault) {
	ref := m.refs[k]
	present, before := m.present(k), m.tr.count(ref)
	fits := m.fits(k)
	budget := long
	if !fits && ref.Size <= m.cap { // larger than the cap is refused at once
		budget = short
	}
	m.tr.mu.Lock()
	m.tr.next[ref.Get.URL] = mode
	m.tr.mu.Unlock()
	err := acquire(m.c, ref, budget)
	m.tr.mu.Lock()
	delete(m.tr.next, ref.Get.URL)
	m.tr.mu.Unlock()
	downloads := m.tr.count(ref) - before

	switch {
	case ref.Size > m.cap:
		if !errors.Is(err, domain.ErrValidation) || downloads != 0 {
			t.Fatalf("blob %d larger than the cap: err %v, %d downloads", k, err, downloads)
		}
	case !fits:
		if !errors.Is(err, context.DeadlineExceeded) || downloads != 0 {
			t.Fatalf("blob %d does not fit beside the pinned ones: err %v, %d downloads", k, err, downloads)
		}
	case present:
		if err != nil || downloads != 0 {
			t.Fatalf("cached blob %d: err %v, %d downloads", k, err, downloads)
		}
		m.pins[k]++
	case mode == good:
		if err != nil || downloads != 1 {
			t.Fatalf("blob %d: err %v, %d downloads", k, err, downloads)
		}
		m.pins[k]++
	default:
		want := ErrBlobCorrupt
		if mode == broken {
			want = errBroken
		}
		if !errors.Is(err, want) || downloads != 1 {
			t.Fatalf("blob %d with fault %d: err %v, %d downloads, want %v", k, mode, err, downloads, want)
		}
		if m.present(k) {
			t.Fatalf("blob %d with fault %d was cached", k, mode)
		}
	}
}

func (m *cacheMachine) key(t *rapid.T, label string) int {
	return rapid.IntRange(0, len(m.refs)-1).Draw(t, label)
}

func (m *cacheMachine) acquire(t *rapid.T) { m.expect(t, m.key(t, "k"), good) }

func (m *cacheMachine) acquireBad(t *rapid.T) {
	m.expect(t, m.key(t, "k"), rapid.SampledFrom([]fault{flipped, truncated, extended, broken}).Draw(t, "fault"))
}

func (m *cacheMachine) release(t *rapid.T) {
	var pinned []int
	for k, n := range m.pins {
		if n > 0 {
			pinned = append(pinned, k)
		}
	}
	if len(pinned) == 0 {
		t.Skip("nothing pinned")
	}
	k := rapid.SampledFrom(pinned).Draw(t, "k")
	m.c.Release(m.refs[k].Digest)
	m.pins[k]--
}

// pair acquires b while a's download is held half way.
func (m *cacheMachine) pair(t *rapid.T) {
	a, b := m.key(t, "a"), m.key(t, "b")
	if m.present(a) || m.refs[a].Size > m.cap || m.refs[b].Size > m.cap || !m.fits(a) {
		t.Skip("a would not be downloading")
	}
	before := m.tr.count(m.refs[b])
	release := m.tr.hold()
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), long)
	defer cancel()
	first := async(ctx, m.c, m.refs[a])
	await(t, m.tr.entered, "a's download")
	bctx, bcancel := context.WithTimeout(context.Background(), long)
	if !m.fits(a, b) {
		bctx, bcancel = context.WithTimeout(context.Background(), short)
	}
	defer bcancel()
	present := m.present(b)
	second := async(bctx, m.c, m.refs[b])
	switch {
	case !m.fits(a, b):
		if err := await(t, second, "b"); !errors.Is(err, context.DeadlineExceeded) || m.tr.count(m.refs[b]) != before {
			t.Fatalf("b does not fit beside a: err %v", err)
		}
		checkCap(t, m.c, m.dir)
		release()
		if err := await(t, first, "a"); err != nil {
			t.Fatalf("a: %v", err)
		}
		m.pins[a]++
		return
	case a != b && !present:
		await(t, m.tr.entered, "b's download beside a's")
	}
	checkCap(t, m.c, m.dir)
	release()
	if err := await(t, first, "a"); err != nil {
		t.Fatalf("blob %d: %v", a, err)
	}
	m.pins[a]++
	if err := await(t, second, "b"); err != nil {
		t.Fatalf("blob %d: %v", b, err)
	}
	m.pins[b]++
	if a == b && m.tr.count(m.refs[b]) != before+1 {
		t.Fatalf("two acquires of blob %d downloaded %d times", a, m.tr.count(m.refs[b])-before)
	}
}

// restart reopens the directory, perhaps with another cap, over a leftover partial file.
func (m *cacheMachine) restart(t *rapid.T) {
	var sum int64
	for _, r := range m.refs {
		sum += r.Size
	}
	m.cap = rapid.Int64Range(1, sum).Draw(t, "newCap")
	if err := os.WriteFile(filepath.Join(m.dir, ".part-left"), []byte("junk"), 0o600); err != nil {
		t.Fatalf("plant partial: %v", err)
	}
	c, err := NewBlobCache(m.dir, m.cap, m.tr)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	m.c = c
	clear(m.pins)
}

func (m *cacheMachine) check(t *rapid.T) {
	checkCap(t, m.c, m.dir)
	used, _, entries := m.c.Stats()
	ents, err := os.ReadDir(m.dir)
	if err != nil {
		t.Fatalf("read cache dir: %v", err)
	}
	if n := diskBytes(t, m.dir); n != used || len(ents) != entries {
		t.Fatalf("idle cache accounts %d bytes in %d entries; disk has %d in %d", used, entries, n, len(ents))
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("partial download %s left behind", e.Name())
		}
	}
	for k, ref := range m.refs {
		if m.pins[k] > 0 || m.present(k) {
			checkBlob(t, m.c, ref)
		}
	}
}

func TestCachePropertyStateMachine(t *testing.T) {
	root := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		sizes := rapid.SliceOfN(rapid.IntRange(1, 64), 2, 6).Draw(t, "sizes")
		var sum int
		for _, n := range sizes {
			sum += n
		}
		dir, err := os.MkdirTemp(root, "c")
		if err != nil {
			t.Fatalf("temp dir: %v", err)
		}
		defer os.RemoveAll(dir)
		m := &cacheMachine{dir: dir, pins: make([]int, len(sizes))}
		m.refs, m.tr = newBlobs(sizes)
		m.cap = int64(rapid.IntRange(slices.Max(sizes), sum).Draw(t, "cap"))
		if m.c, err = NewBlobCache(dir, m.cap, m.tr); err != nil {
			t.Fatalf("open: %v", err)
		}
		t.Repeat(map[string]func(*rapid.T){
			"acquire":    m.acquire,
			"acquireBad": m.acquireBad,
			"release":    m.release,
			"pair":       m.pair,
			"restart":    m.restart,
			"":           m.check,
		})
	})
}

// Two to four distinct blobs fetched at once into a cache that may not hold them all.
func TestCachePropertyOverlappingFetchesStayUnderCap(t *testing.T) {
	root := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		sizes := rapid.SliceOfN(rapid.IntRange(2, 64), 2, 4).Draw(t, "sizes")
		var sum int
		for _, n := range sizes {
			sum += n
		}
		capBytes := rapid.IntRange(slices.Max(sizes), sum).Draw(t, "cap")
		// Whatever order they reserve in, at least as many as the largest ones that fit
		// together must be downloading at once.
		desc := slices.Clone(sizes)
		slices.Sort(desc)
		slices.Reverse(desc)
		overlap, total := 0, 0
		for _, n := range desc {
			if total += n; total > capBytes {
				break
			}
			overlap++
		}
		dir, err := os.MkdirTemp(root, "c")
		if err != nil {
			t.Fatalf("temp dir: %v", err)
		}
		defer os.RemoveAll(dir)
		refs, tr := newBlobs(sizes)
		c, err := NewBlobCache(dir, int64(capBytes), tr)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		release := tr.hold()
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), long)
		defer cancel()
		done := make(chan error, len(refs))
		for _, ref := range refs {
			go func() {
				err := c.Acquire(ctx, ref)
				if err == nil {
					var b []byte
					if b, err = os.ReadFile(c.Path(ref.Digest)); err == nil && domain.DigestOf(b) != ref.Digest {
						err = fmt.Errorf("pinned blob %s has other bytes", ref.Digest)
					}
					c.Release(ref.Digest)
				}
				done <- err
			}()
		}
		for range overlap {
			await(t, tr.entered, "an overlapping download")
		}
		checkCap(t, c, dir)
		release()
		for range refs {
			if err := await(t, done, "acquire"); err != nil {
				t.Fatalf("acquire: %v", err)
			}
			// Others are still running, so usage and disk cannot be compared with each
			// other, only each with the cap.
			used, _, _ := c.Stats()
			if n := diskBytes(t, dir); used > int64(capBytes) || n > int64(capBytes) {
				t.Fatalf("%d bytes reserved, %d on disk, cap %d", used, n, capBytes)
			}
		}
		checkCap(t, c, dir)
	})
}

// Several callers want one blob; some give up while its download is held.
func TestCachePropertySingleflightAndCallerDeadlines(t *testing.T) {
	root := t.TempDir()
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(2, 5).Draw(t, "callers")
		quits := rapid.SliceOfN(rapid.Bool(), n, n).Draw(t, "quits")
		dir, err := os.MkdirTemp(root, "c")
		if err != nil {
			t.Fatalf("temp dir: %v", err)
		}
		defer os.RemoveAll(dir)
		refs, tr := newBlobs([]int{32, 32}) // room for one of the two
		c, err := NewBlobCache(dir, 32, tr)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		release := tr.hold()
		defer release()

		results := make([]<-chan error, n)
		cancels := make([]context.CancelFunc, n)
		for i := range n {
			ctx, cancel := context.WithTimeout(context.Background(), long)
			defer cancel()
			cancels[i] = cancel
			results[i] = async(ctx, c, refs[0])
			if i == 0 {
				await(t, tr.entered, "the first caller's download") // caller 0 leads
			}
		}
		time.Sleep(time.Millisecond) // let the others join; the property holds either way
		for i, quit := range quits {
			if !quit {
				continue
			}
			cancels[i]()
			if err := await(t, results[i], "a caller that gave up, download still held"); !errors.Is(err, context.Canceled) {
				t.Fatalf("caller %d gave up and got %v", i, err)
			}
		}
		release()
		stayed := 0
		for i, quit := range quits {
			if quit {
				continue
			}
			stayed++
			if err := await(t, results[i], "a caller that stayed"); err != nil {
				t.Fatalf("caller %d stayed (gave up: %v) and got %v", i, quits, err)
			}
			checkBlob(t, c, refs[0])
		}
		checkCap(t, c, dir)
		if !quits[0] && tr.count(refs[0]) != 1 {
			t.Fatalf("%d downloads for %d callers", tr.count(refs[0]), n)
		}
		// Every caller that stayed holds its own pin: the blob stays until the last Release.
		for range stayed {
			if err := acquire(c, refs[1], short); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("acquire beside a pinned blob: %v", err)
			}
			checkBlob(t, c, refs[0])
			c.Release(refs[0].Digest)
		}
		if err := acquire(c, refs[1], long); err != nil {
			t.Fatalf("acquire after the last release: %v", err)
		}
		checkCap(t, c, dir)
	})
}

// Everything pinned and no room: a named error when the budget ends, and nothing evicted.
func TestCacheFullOfPinnedBlobsFails(t *testing.T) {
	refs, tr := newBlobs([]int{8, 8})
	dir := t.TempDir()
	c, err := NewBlobCache(dir, 15, tr)
	if err != nil {
		t.Fatal(err)
	}
	if err := acquire(c, refs[0], long); err != nil {
		t.Fatal(err)
	}
	err = acquire(c, refs[1], 50*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "cache full") {
		t.Fatalf("err = %v, want a cache full deadline", err)
	}
	checkBlob(t, c, refs[0])
	checkCap(t, c, dir)
}

func TestCacheOversizedObjectIsCorrupt(t *testing.T) {
	refs, tr := newBlobs([]int{8})
	c, err := NewBlobCache(t.TempDir(), 64, tr)
	if err != nil {
		t.Fatal(err)
	}
	tr.next[refs[0].Get.URL] = extended
	if err := acquire(c, refs[0], long); !errors.Is(err, ErrBlobCorrupt) {
		t.Fatalf("err = %v, want blob corrupt", err)
	}
	if used, _, entries := c.Stats(); used != 0 || entries != 0 {
		t.Fatalf("%d bytes in %d entries after a rejected blob", used, entries)
	}
	if err := acquire(c, refs[0], long); err != nil {
		t.Fatalf("good transfer after a bad one: %v", err)
	}
	checkBlob(t, c, refs[0])
}

func TestCacheReopenWithSmallerCapEvicts(t *testing.T) {
	refs, tr := newBlobs([]int{2})
	dir := t.TempDir()
	c, err := NewBlobCache(dir, 2, tr)
	if err != nil {
		t.Fatal(err)
	}
	if err := acquire(c, refs[0], long); err != nil {
		t.Fatal(err)
	}
	if c, err = NewBlobCache(dir, 1, tr); err != nil {
		t.Fatal(err)
	}
	checkCap(t, c, dir)
}

// The stage budget or a stop of the attempt that started a download is its own affair.
func TestCacheWaiterSurvivesCancelledFetcher(t *testing.T) {
	refs, tr := newBlobs([]int{8})
	c, err := NewBlobCache(t.TempDir(), 8, tr)
	if err != nil {
		t.Fatal(err)
	}
	release := tr.hold()
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), long)
	defer cancel()
	fctx, fcancel := context.WithCancel(ctx)
	fetcher := async(fctx, c, refs[0])
	await(t, tr.entered, "the download")
	waiter := async(ctx, c, refs[0])
	time.Sleep(10 * time.Millisecond) // let it join
	fcancel()
	if err := await(t, fetcher, "the cancelled fetcher"); !errors.Is(err, context.Canceled) {
		t.Fatalf("fetcher: %v", err)
	}
	release()
	if err := await(t, waiter, "the waiter"); err != nil {
		t.Fatalf("waiter: %v", err)
	}
	checkBlob(t, c, refs[0])
}

func TestCacheWaiterLeavesOnItsOwnContext(t *testing.T) {
	refs, tr := newBlobs([]int{8})
	c, err := NewBlobCache(t.TempDir(), 8, tr)
	if err != nil {
		t.Fatal(err)
	}
	release := tr.hold()
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), long)
	defer cancel()
	fetcher := async(ctx, c, refs[0])
	await(t, tr.entered, "the download")
	wctx, wcancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer wcancel()
	if err := await(t, async(wctx, c, refs[0]), "the waiter, download still held"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiter: %v", err)
	}
	release()
	if err := await(t, fetcher, "the fetcher"); err != nil {
		t.Fatalf("fetcher: %v", err)
	}
}
