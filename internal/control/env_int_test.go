// Story: the control-plane integration tests share one way to stand up the real thing.
//
// What these tests prove: the fixture itself (explain, the sequential-order checker the
// concurrent families rely on) accepts a history some order of its calls explains and
// rejects one no order explains, including calls whose reply was an infrastructure error.
// How they probe: hand-built histories with replies worked out by hand.
// What they do not prove: anything about the control plane; the fixtures in this file
// (a control.Service on real Postgres in a fresh schema, on the in-memory object store or
// on SeaweedFS under a fresh prefix, behind objstore.Faulty, with an injected clock, and
// a fake agent that writes outcome.json and output.tar the way internal/agent does) are
// exercised by happy_int_test.go, submit_family_int_test.go and decide_family_int_test.go.
// Every integration test skips unless FLAME_TEST_PG_URL is set; the SeaweedFS variants
// also need FLAME_TEST_S3_ENDPOINT (make test-int sets both).
package control_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

// ---- backends ----

// backend is one object store the tests run on.
type backend struct {
	name string
	// maxChecks caps the rapid cases a family runs on this backend unless -rapid.checks
	// is given (see caseBudget).
	// SeaweedFS holds each losing concurrent conditional writer about a second, so its
	// families run few cases.
	maxChecks int
	open      func(t pgstoretest.T) objstore.Store
}

var (
	runPrefix  = "control-test-" + randHex(6)
	bucketOnce sync.Once
	bucketErr  error
)

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

var memoryBackend = backend{name: "memory", maxChecks: 40, open: func(t pgstoretest.T) objstore.Store {
	m := objstore.NewMemory("ctl-" + randHex(6))
	srv := httptest.NewServer(m.Handler())
	t.Cleanup(srv.Close)
	m.SetBaseURL(srv.URL)
	return m
}}

func s3Backend(t *testing.T) (backend, bool) {
	endpoint := os.Getenv("FLAME_TEST_S3_ENDPOINT")
	if endpoint == "" {
		return backend{}, false
	}
	bucket := os.Getenv("FLAME_TEST_S3_BUCKET")
	if bucket == "" {
		bucket = "flamethrower-test"
	}
	return backend{name: "seaweedfs", maxChecks: 10, open: func(t pgstoretest.T) objstore.Store {
		t.Helper()
		st, err := objstore.NewS3(context.Background(), objstore.S3Config{
			Endpoint: endpoint, Bucket: bucket, Prefix: runPrefix + "/" + randHex(6),
			AccessKey: os.Getenv("FLAME_TEST_S3_ACCESS_KEY"), SecretKey: os.Getenv("FLAME_TEST_S3_SECRET_KEY"),
			Timeout: 30 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewS3: %v", err)
		}
		bucketOnce.Do(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			bucketErr = st.EnsureBucket(ctx)
		})
		if bucketErr != nil {
			t.Fatalf("EnsureBucket(%s): %v", bucket, bucketErr)
		}
		t.Cleanup(func() { deleteAll(t, st) })
		return st
	}}, true
}

// deleteAll removes every object under the store's root prefix.
func deleteAll(t pgstoretest.T, st objstore.Store) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	after := ""
	for {
		items, next, err := st.List(ctx, "", after, 1000)
		if err != nil {
			t.Logf("cleanup list: %v", err)
			return
		}
		for _, it := range items {
			if err := st.Delete(ctx, it.Key); err != nil {
				t.Logf("cleanup delete %q: %v", it.Key, err)
			}
		}
		if next == "" {
			return
		}
		after = next
	}
}

// eachBackend runs f once per backend as a subtest: always on the in-memory store, and on
// SeaweedFS when FLAME_TEST_S3_ENDPOINT is set (the subtest skips otherwise). It skips the
// whole test when FLAME_TEST_PG_URL is unset.
func eachBackend(t *testing.T, f func(t *testing.T, pgURL string, b backend)) {
	pgURL := pgstoretest.URL(t)
	t.Run(memoryBackend.name, func(t *testing.T) { f(t, pgURL, memoryBackend) })
	t.Run("seaweedfs", func(t *testing.T) {
		b, ok := s3Backend(t)
		if !ok {
			t.Skip("FLAME_TEST_S3_ENDPOINT unset: skipping the SeaweedFS variant (make test-int sets it)")
		}
		f(t, pgURL, b)
	})
}

// caseBudget caps the rapid cases of an expensive property when -rapid.checks was not
// given (each case migrates a fresh schema), so make test-int stays fast; with
// -rapid.checks=N every one of the N cases runs. Once a case fails, every later case
// runs, so rapid's shrinking still reproduces the failure.
type caseBudget struct {
	max    int64
	n      atomic.Int64
	failed atomic.Bool
}

func newCaseBudget(def int) *caseBudget {
	b := &caseBudget{max: int64(def)}
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "rapid.checks" {
			b.max = 0
		}
	})
	return b
}

// check runs prop as a rapid property within the budget.
func (b *caseBudget) check(t *testing.T, prop func(*rapid.T)) {
	t.Helper()
	rapid.Check(t, func(rt *rapid.T) {
		if b.max > 0 && !b.failed.Load() && b.n.Add(1) > b.max {
			return
		}
		defer func() {
			if r := recover(); r != nil {
				b.failed.Store(true)
				panic(r)
			}
			if rt.Failed() {
				b.failed.Store(true)
			}
		}()
		prop(rt)
	})
}

// ---- clock ----

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// ---- the environment ----

// env is one control plane: the real Service on real Postgres (its own schema) and a
// real object store (its own prefix) behind Faulty. raw bypasses the fault rules: the
// fake agent and the test's observations use it.
type env struct {
	svc   *control.Service
	pg    *pgstore.Store
	raw   objstore.Store
	fault *objstore.Faulty
	clock *fakeClock
	cfg   control.Config
	crash *crasher // the Service's crash points (see crasher)

	m1, m2 domain.Manifest // the image tag's first and second manifests
	d1     domain.Digest   // digest of m1's encoding, the tag's value after setup
}

const (
	imageName = "alpine"
	imageTag  = "v1"
)

// newEnv builds and starts a Service and publishes image alpine:v1 = m1. m2 is
// uploaded (its blobs) but not tagged.
func newEnv(t pgstoretest.T, pgURL string, b backend) *env {
	t.Helper()
	return newEnvWith(t, pgURL, b, nil)
}

// newEnvWith is newEnv with the configuration adjusted by tweak (applied after the
// defaults and the never-expiring session TTL, so tweak may restore expiry).
func newEnvWith(t pgstoretest.T, pgURL string, b backend, tweak func(*control.Config)) *env {
	t.Helper()
	pg := pgstoretest.Open(t, pgURL)
	raw := b.open(t)
	fault := objstore.NewFaulty(raw)
	clock := newClock()
	cfg := control.DefaultConfig()
	// Node sessions never expire in these tests unless tweak says otherwise: the clock
	// moves only to expire leases.
	cfg.Limits.SessionTTL = 1000 * time.Hour
	if tweak != nil {
		tweak(&cfg)
	}
	crash := &crasher{}
	svc := control.New(pg, objstore.ForControl{S: fault}, clock, cfg, quietLog(), crash.hit)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	e := &env{svc: svc, pg: pg, raw: raw, fault: fault, clock: clock, cfg: cfg, crash: crash}
	e.m1 = e.manifest(t, ctx, "1")
	e.m2 = e.manifest(t, ctx, "2")
	d1, err := svc.PutTag(ctx, e.m1, nil)
	if err != nil {
		t.Fatalf("PutTag m1: %v", err)
	}
	e.d1 = d1
	return e
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// restart replaces the control plane with a new Service over the same Postgres schema,
// object store and clock, and starts it (PLAN.md section 2: flamed holds no state).
func (e *env) restart(t pgstoretest.T, ctx context.Context) {
	t.Helper()
	if err := e.tryRestart(ctx); err != nil {
		t.Fatalf("restart: Start: %v", err)
	}
}

// tryRestart is restart that reports Start's error instead of failing the test (a start
// under an injected fault may fail; the process would exit and be started again). The new
// Service replaces the old one either way.
func (e *env) tryRestart(ctx context.Context) error {
	e.svc = control.New(e.pg, objstore.ForControl{S: e.fault}, e.clock, e.cfg, quietLog(), e.crash.hit)
	return e.svc.Start(ctx)
}

// crasher stands in for internal/crashpoint inside the test process: when the point
// passed to hit is armed, hit disarms it and panics with crashed. The test recovers the
// panic and replaces the Service (restart), which is what flamed's supervisor does after
// os.Exit(86). Crash points sit between transactions, so the unwinding runs no deferred
// commit; a deferred rollback is what the lost connection would do.
type crasher struct {
	mu    sync.Mutex
	armed string
}

type crashed struct{ point string }

func (c *crasher) arm(point string) { c.mu.Lock(); c.armed = point; c.mu.Unlock() }

func (c *crasher) disarm() { c.arm("") }

func (c *crasher) hit(point string) {
	c.mu.Lock()
	fire := c.armed != "" && c.armed == point
	if fire {
		c.armed = ""
	}
	c.mu.Unlock()
	if fire {
		panic(crashed{point})
	}
}

// manifest uploads a kernel and rootfs blob (distinct per gen) and returns the manifest.
func (e *env) manifest(t pgstoretest.T, ctx context.Context, gen string) domain.Manifest {
	t.Helper()
	return e.manifestFor(t, ctx, imageTag, gen, domain.ArchAMD64)
}

// manifestFor uploads a kernel and rootfs blob per architecture (distinct per gen and
// arch) and returns the manifest of imageName:tag for those architectures.
func (e *env) manifestFor(t pgstoretest.T, ctx context.Context, tag, gen string, archs ...string) domain.Manifest {
	t.Helper()
	put := func(body string) domain.Digest {
		d := domain.DigestOf([]byte(body))
		if err := e.raw.Put(ctx, domain.BlobKey(d).String(), []byte(body)); err != nil {
			t.Fatalf("put blob: %v", err)
		}
		return d
	}
	m := domain.Manifest{Version: 1, Name: imageName, Tag: tag, InitContract: 1, Archs: map[string]domain.ArchImage{}}
	for _, a := range archs {
		sfx := gen
		if a != domain.ArchAMD64 {
			sfx = gen + "-" + a
		}
		m.Archs[a] = domain.ArchImage{Kernel: put("kernel-" + sfx), Rootfs: put("rootfs-" + sfx), BootArgs: "console=ttyS0 gen=" + sfx}
	}
	return m
}

// publishImage tags imageName:tag with a manifest for archs (create-if-absent).
func (e *env) publishImage(t pgstoretest.T, ctx context.Context, tag string, archs ...string) {
	t.Helper()
	if _, err := e.svc.PutTag(ctx, e.manifestFor(t, ctx, tag, tag, archs...), nil); err != nil {
		t.Fatalf("PutTag %s: %v", tag, err)
	}
}

// imageGen names which manifest a spec pinned: "m1", "m2" or "?".
func (e *env) imageGen(m domain.Manifest) string {
	switch {
	case bytes.Equal(domain.Encode(m), domain.Encode(e.m1)):
		return "m1"
	case bytes.Equal(domain.Encode(m), domain.Encode(e.m2)):
		return "m2"
	}
	return "?"
}

// moveTag moves alpine:v1 from m1 to m2 (PutTag with expect).
func (e *env) moveTag(ctx context.Context) error {
	_, err := e.svc.PutTag(ctx, e.m2, &e.d1)
	return err
}

// request is a job request; variants differ only in the command, so they hash apart.
func request(variant, maxAttempts int) domain.JobRequest {
	return domain.JobRequest{
		Image:       domain.ImageName{Name: imageName, Tag: imageTag},
		Command:     []string{"/bin/sh", "-c", fmt.Sprintf("echo variant-%d > /work/out/v.txt", variant)},
		MaxAttempts: maxAttempts,
	}
}

// ---- the fake agent ----

type node struct {
	id  domain.NodeID
	sid domain.SessionID
}

func (e *env) register(t pgstoretest.T, ctx context.Context) node {
	t.Helper()
	n := node{id: domain.NewNodeID(), sid: domain.NewSessionID()}
	_, err := e.svc.Register(ctx, registerInput(n))
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	return n
}

func registerInput(n node) control.RegisterInput {
	return control.RegisterInput{NodeID: n.id, SessionID: n.sid, Name: "node-" + n.id.String()[:8],
		Arch: domain.ArchAMD64, Capabilities: []string{domain.CapFirecracker}, FCVersion: "v1.19.0",
		Capacity: control.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192}}
}

var nodeFree = control.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192}

// outputFor is the output.tar the fake agent "committed" for an attempt.
func outputFor(a domain.AttemptID) []byte {
	return []byte("output.tar of attempt " + a.String() + "\n")
}

// outcomeFor builds the outcome.json internal/agent writes after a run (node.go
// runGrant): success carries the output digest and length and exit code 0.
func outcomeFor(job domain.JobID, a domain.AttemptID, n node, success bool) domain.Outcome {
	start := time.Date(2026, 12, 23, 12, 0, 1, 0, time.UTC)
	o := domain.Outcome{Version: 1, JobID: job, AttemptID: a, NodeID: n.id, SessionID: n.sid,
		CommandStarted: true, StartedAt: start, EndedAt: start.Add(time.Second)}
	if success {
		out := outputFor(a)
		d := domain.DigestOf(out)
		code := int32(0)
		o.State, o.Reason, o.ExitCode, o.OutputDigest, o.OutputLen, o.Entries =
			domain.AttemptSucceeded, domain.ReasonOK, &code, &d, int64(len(out)), 1
	} else {
		code := int32(1)
		o.State, o.Reason, o.ExitCode = domain.AttemptFailed, domain.ReasonExitNonzero, &code
	}
	return o
}

// writeOutcome writes output.tar (on success) then outcome.json, create-if-absent, the
// order internal/agent uses, straight to the store (no faults).
func (e *env) writeOutcome(t pgstoretest.T, ctx context.Context, job domain.JobID, a domain.AttemptID, n node, success bool) {
	t.Helper()
	if success {
		if err := e.raw.CreateIfAbsent(ctx, domain.OutputKey(job, a).String(), outputFor(a)); err != nil {
			t.Fatalf("write output.tar: %v", err)
		}
	}
	if err := e.raw.CreateIfAbsent(ctx, domain.OutcomeKey(job, a).String(), domain.Encode(outcomeFor(job, a, n, success))); err != nil {
		t.Fatalf("write outcome.json: %v", err)
	}
}

// signedPut sends body through a signed URL the way internal/httpapi.Transfer does.
func signedPut(ctx context.Context, s control.Signed, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, s.Method, s.URL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.ContentLength = int64(len(body))
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}

// ---- observations ----

func codeOf(err error) string {
	var ce *control.CodedError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

// readStable reads key n times and requires the same answer every time. It returns nil
// for an absent object.
func readStable(t pgstoretest.T, ctx context.Context, st objstore.Store, key string, n int) []byte {
	t.Helper()
	var first []byte
	for i := 0; i < n; i++ {
		b, _, err := st.Get(ctx, key, 1<<20)
		if errors.Is(err, domain.ErrNotFound) {
			b = nil
		} else if err != nil {
			t.Fatalf("read %s: %v", key, err)
		}
		if i > 0 && !bytes.Equal(b, first) {
			t.Fatalf("%s changed between reads: %q then %q", key, first, b)
		}
		first = b
	}
	return first
}

// listKeys lists every key under prefix, sorted.
func listKeys(t pgstoretest.T, ctx context.Context, st objstore.Store, prefix string) []string {
	t.Helper()
	var out []string
	after := ""
	for {
		items, next, err := st.List(ctx, prefix, after, 1000)
		if err != nil {
			t.Fatalf("list %s: %v", prefix, err)
		}
		for _, it := range items {
			out = append(out, it.Key)
		}
		if next == "" {
			sort.Strings(out)
			return out
		}
		after = next
	}
}

// ---- explain: is there a sequential order of the calls that explains every reply? ----

// call is one call of a concurrent family as the model sees it. apply runs the call on
// the model and returns the model's next state and whether the observed reply is what
// the model would have answered in that state. alt, if set, is a second way the call may
// have gone (a call made of two transactions, with another call's effect between them).
type call[M any] struct {
	name   string
	apply  func(m M) (M, bool)
	alt    func(m M) (M, bool)
	failed bool // the call got an infrastructure error: it may or may not have taken effect, and its reply says nothing
}

// explain searches for an order of the calls that explains every reply and ends in a
// model state final accepts. groups run in sequence (a later group started after every
// call of the earlier one returned); calls within a group may be in any order. A failed
// call may be applied (its effect landed, either way) or skipped. It returns the order found, or
// ok=false.
func explain[M any](init M, groups [][]call[M], final func(M) bool) (order []string, ok bool) {
	var walk func(m M, g int, used []bool, path []string) bool
	walk = func(m M, g int, used []bool, path []string) bool {
		if g == len(groups) {
			if final(m) {
				order = append([]string(nil), path...)
				return true
			}
			return false
		}
		done := true
		for i, c := range groups[g] {
			if used[i] {
				continue
			}
			done = false
			used[i] = true
			if next, match := c.apply(m); match || c.failed {
				if walk(next, g, used, append(path, c.name)) {
					return true
				}
			}
			if c.alt != nil {
				if next, match := c.alt(m); match || c.failed {
					if walk(next, g, used, append(path, c.name+"(alt)")) {
						return true
					}
				}
			}
			if c.failed && walk(m, g, used, append(path, c.name+"(no effect)")) {
				return true
			}
			used[i] = false
		}
		if done {
			nextUsed := []bool(nil)
			if g+1 < len(groups) {
				nextUsed = make([]bool, len(groups[g+1]))
			}
			return walk(m, g+1, nextUsed, path)
		}
		return false
	}
	used := []bool(nil)
	if len(groups) > 0 {
		used = make([]bool, len(groups[0]))
	}
	ok = walk(init, 0, used, nil)
	return order, ok
}

// counter model for TestExplain: inc replies the value after incrementing.
type counter struct{ n int }

func inc(want int, failed bool) call[counter] {
	return call[counter]{name: fmt.Sprintf("inc->%d", want), failed: failed, apply: func(m counter) (counter, bool) {
		m.n++
		return m, m.n == want
	}}
}

// withAlt gives c an alternative effect: add d, replying the new value, expected want.
func withAlt(c call[counter], d, want int) call[counter] {
	c.alt = func(m counter) (counter, bool) {
		m.n += d
		return m, m.n == want
	}
	return c
}

func TestExplain(t *testing.T) {
	is := func(n int) func(counter) bool { return func(m counter) bool { return m.n == n } }
	cases := []struct {
		name   string
		groups [][]call[counter]
		final  func(counter) bool
		want   bool
	}{
		// Replies 2 then 1 within one group: the order inc->1, inc->2 explains them.
		{"reordered", [][]call[counter]{{inc(2, false), inc(1, false)}}, is(2), true},
		// Two calls both replying 1: no order explains that.
		{"duplicate reply", [][]call[counter]{{inc(1, false), inc(1, false)}}, is(2), false},
		// Groups are ordered: a later group cannot reply 1 after an earlier one replied 1.
		{"group order", [][]call[counter]{{inc(1, false)}, {inc(1, false)}}, is(2), false},
		// A failed call may have landed: replies 1 and 3 with a failure between explain n=3.
		{"failed landed", [][]call[counter]{{inc(1, false), inc(0, true), inc(3, false)}}, is(3), true},
		// ...or not: replies 1 and 2 with a failure, final 2.
		{"failed lost", [][]call[counter]{{inc(1, false), inc(0, true), inc(2, false)}}, is(2), true},
		// The alternative effect explains what apply cannot: a reply of 7 is no
		// increment's answer, but the alternative (add 5 to 2) is.
		{"alternative", [][]call[counter]{{inc(1, false), inc(2, false), withAlt(inc(7, false), 5, 7)}}, is(7), true},
		{"no alternative", [][]call[counter]{{inc(1, false), inc(2, false), inc(7, false)}}, is(7), false},
		// The final state must match: replies 1 and 2 but the store holds 5.
		{"final mismatch", [][]call[counter]{{inc(1, false), inc(2, false)}}, is(5), false},
	}
	for _, c := range cases {
		order, ok := explain(counter{}, c.groups, c.final)
		if ok != c.want {
			t.Errorf("%s: explain = %v (order %v), want %v", c.name, ok, order, c.want)
		}
	}
}

// hbReq is a heartbeat naming one held attempt, optionally reporting it started.
func hbReq(n node, seq int64, a domain.AttemptID, started bool) control.HeartbeatReq {
	r := control.HeartbeatReq{SessionID: n.sid, Seq: seq, Holding: []domain.AttemptID{a}}
	if started {
		r.Started = []domain.AttemptID{a}
	}
	return r
}
