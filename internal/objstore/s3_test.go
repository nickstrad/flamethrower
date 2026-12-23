// Story: the S3 adapter keeps the object-store contract on SeaweedFS.
//
// What these tests prove: against the real SeaweedFS 4.48 from compose.yaml, the S3
// adapter passes the same contract suite as the fake (one winner for create-if-absent and
// compare-and-swap among concurrent writers, read-after-write, paginated listing, lost
// responses, signed conditional PUTs honoured with 412, signed URLs bound to one key and
// method and expiring); its own retry rides out a burst of 503s, never repeats a 412,
// and stops at its bound on a dead endpoint and at once on a cancelled context; the store's observed quirks (listing order where "/" meets a smaller byte,
// conditional-write status codes) are what docs/knowledge says; and, opt-in, an
// acknowledged write survives a SeaweedFS restart. Offline: signed URLs point at the
// advertised endpoint with If-None-Match among the signed headers, and invalid
// configuration is refused at construction.
// How they probe: objstoretest.RunWith with a fresh random root prefix per subtest in one
// bucket (rapid cases capped at 10 per property, because SeaweedFS makes each losing
// concurrent conditional writer wait in steps of about one second); a counting reverse
// proxy in front of SeaweedFS that answers 503 to the first requests; a dead endpoint for
// the retry bound; docker compose restart of this project's seaweedfs service for the
// restart case.
// What they do not prove: behaviour of any other S3 store, multi-host concurrency, or
// durability across host power loss. The SeaweedFS tests skip unless
// FLAME_TEST_S3_ENDPOINT is set; the restart test also needs FLAME_TEST_S3_RESTART=1.
package objstore_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/objstore/objstoretest"
)

var (
	runPrefix  = "objstore-test-" + randomHex(6)
	bucketOnce sync.Once
	bucketErr  error
)

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func s3Config(t *testing.T) objstore.S3Config {
	t.Helper()
	endpoint := os.Getenv("FLAME_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("FLAME_TEST_S3_ENDPOINT unset: skipping SeaweedFS integration test " +
			"(docker compose up -d --wait, then set FLAME_TEST_S3_ENDPOINT=http://127.0.0.1:28333, " +
			"FLAME_TEST_S3_ACCESS_KEY, FLAME_TEST_S3_SECRET_KEY)")
	}
	bucket := os.Getenv("FLAME_TEST_S3_BUCKET")
	if bucket == "" {
		bucket = "flamethrower-test"
	}
	return objstore.S3Config{
		Endpoint:  endpoint,
		Region:    "us-east-1",
		Bucket:    bucket,
		Prefix:    runPrefix + "/" + randomHex(6),
		AccessKey: os.Getenv("FLAME_TEST_S3_ACCESS_KEY"),
		SecretKey: os.Getenv("FLAME_TEST_S3_SECRET_KEY"),
		Timeout:   30 * time.Second,
	}
}

// newS3 returns an adapter under its own random root prefix, deleting what it wrote when
// the test ends.
func newS3(t *testing.T) *objstore.S3 {
	t.Helper()
	cfg := s3Config(t)
	st, err := objstore.NewS3(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewS3: %v", err)
	}
	bucketOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		bucketErr = st.EnsureBucket(ctx)
	})
	if bucketErr != nil {
		t.Fatalf("EnsureBucket(%s): %v", cfg.Bucket, bucketErr)
	}
	t.Cleanup(func() { cleanup(t, st) })
	return st
}

func cleanup(t *testing.T, st objstore.Store) {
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

func TestS3Contract(t *testing.T) {
	s3Config(t) // skip early when unset
	objstoretest.RunWith(t, objstoretest.Options{MaxChecks: 10}, func(t *testing.T) objstore.Store { return newS3(t) })
}

// The adapter's own retry: a burst of 503s shorter than the try bound is ridden out; a
// 412 is answered at once and never repeated.
func TestS3RetryRidesOut503s(t *testing.T) {
	cfg := s3Config(t)
	newS3(t) // the bucket exists
	direct, err := objstore.NewS3(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanup(t, direct) }) // same root, straight to SeaweedFS
	target, err := url.Parse(cfg.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	var requests, failLeft atomic.Int64
	proxy := httputil.NewSingleHostReverseProxy(target) // keeps the signed Host header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if failLeft.Add(-1) >= 0 {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `<Error><Code>ServiceUnavailable</Code><Message>injected</Message></Error>`)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer srv.Close()
	cfg.Endpoint = srv.URL
	cfg.MaxTries = 4
	st, err := objstore.NewS3(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// Three 503s, then success: four requests, within MaxTries 4.
	failLeft.Store(3)
	if err := st.CreateIfAbsent(ctx, "retry/k", []byte("v")); err != nil {
		t.Fatalf("create through three 503s: %v", err)
	}
	if n := requests.Load(); n != 4 {
		t.Fatalf("requests = %d; want 4 (three 503s and the success)", n)
	}
	// A 412 is not retried: exactly one request.
	requests.Store(0)
	if err := st.CreateIfAbsent(ctx, "retry/k", []byte("v")); !errors.Is(err, objstore.ErrExists) {
		t.Fatalf("second create: %v; want ErrExists", err)
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("requests for a 412 = %d; want 1", n)
	}
	// Four 503s exhaust MaxTries 4: an infrastructure error after four requests.
	requests.Store(0)
	failLeft.Store(4)
	if _, err := st.Head(ctx, "retry/k"); !errors.Is(err, domain.ErrInfrastructure) {
		t.Fatalf("Head through four 503s: %v; want infrastructure", err)
	}
	if n := requests.Load(); n != 4 {
		t.Fatalf("requests = %d; want 4", n)
	}
}

// The adapter's retry bound: against an endpoint that refuses connections, a call fails
// with an infrastructure error after its tries, well inside the caller's deadline.
func TestS3RetryStopsAtBound(t *testing.T) {
	cfg := s3Config(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil { // nothing listens there now: connections are refused
		t.Fatal(err)
	}
	cfg.Endpoint = "http://" + addr
	cfg.MaxTries = 3
	st, err := objstore.NewS3(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	_, err = st.Head(ctx, "k")
	// Three tries with backoff of about 50 ms and 100 ms (±50 %) between them: well under
	// two seconds.
	if !errors.Is(err, domain.ErrInfrastructure) || errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Head on a dead endpoint: %v; want infrastructure", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("gave up after %s; want under 2 s", d)
	}
	// A context that is already over stops at once.
	dead, dcancel := context.WithCancel(context.Background())
	dcancel()
	if _, err := st.Head(dead, "k"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Head with a cancelled context: %v; want context.Canceled in the chain", err)
	}
}

// Observed SeaweedFS 4.48 behaviour recorded in docs/knowledge. If an upgrade changes it,
// this test says which fact moved.
func TestS3ObservedBehaviour(t *testing.T) {
	st := newS3(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// ETags: a quoted 32-hex MD5 for single-part PUTs, identical from Get, Head and List.
	if err := st.Put(ctx, "etag/x", []byte("abc")); err != nil {
		t.Fatal(err)
	}
	_, getTag, err := st.Get(ctx, "etag/x", 10)
	if err != nil {
		t.Fatal(err)
	}
	// md5("abc") = 900150983cd24fb0d6963f7d28e17f72.
	if getTag != `"900150983cd24fb0d6963f7d28e17f72"` {
		t.Errorf("ETag form = %s; recorded fact is the quoted MD5 hex", getTag)
	}
	// Listing order: keys k/a, k/a-x, k/a/x. Byte order is k/a, k/a-x, k/a/x ('-' 0x2d <
	// '/' 0x2f). SeaweedFS walks k/a's directory first: k/a, k/a/x, k/a-x. A plain file
	// and a directory cannot share the name k/a in a filer, so use k/b as the file.
	for _, k := range []string{"order/k/a-x", "order/k/a/x", "order/k/b"} {
		if err := st.Put(ctx, k, []byte(k)); err != nil {
			t.Fatal(err)
		}
	}
	var all []string
	after := ""
	for {
		items, next, err := st.List(ctx, "order/", after, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			all = append(all, it.Key)
		}
		if next == "" {
			break
		}
		after = next
	}
	// Paging with StartAfter follows the same walk, so nothing is lost or repeated.
	if want := []string{"order/k/a/x", "order/k/a-x", "order/k/b"}; strings.Join(all, " ") != strings.Join(want, " ") {
		t.Errorf("listing order with page size 1 = %q; recorded fact is %q", all, want)
	}
	// Conditional conflicts answer 412 PreconditionFailed (never 409 in any run so far),
	// for If-None-Match: * on a taken key and for If-Match on an absent key.
	if err := st.CreateIfAbsent(ctx, "cond/a", []byte("1")); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateIfAbsent(ctx, "cond/a", []byte("2")); !errors.Is(err, objstore.ErrExists) || !strings.Contains(err.Error(), "HTTP 412") {
		t.Errorf("create on a taken key: %v; recorded fact is HTTP 412", err)
	}
	if _, err := st.ReplaceIfMatch(ctx, "cond/absent", []byte("2"), getTag); !errors.Is(err, objstore.ErrPrecondition) || !strings.Contains(err.Error(), "HTTP 412") {
		t.Errorf("If-Match on an absent key: %v; recorded fact is HTTP 412", err)
	}
	// Concurrent conditional writers on one key are serialised: each loser also gets 412,
	// but a loser whose request overlaps another can wait in steps of about a second
	// (seen in probes: up to about n-2 seconds for n overlapping writers). Logged, not
	// asserted: the timing depends on how the requests overlap.
	errs := make([]error, 3)
	var wg sync.WaitGroup
	gate := make(chan struct{})
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			errs[i] = st.CreateIfAbsent(ctx, "cond/race", []byte{byte(i)})
		}()
	}
	start := time.Now()
	close(gate)
	wg.Wait()
	wins := 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case !strings.Contains(err.Error(), "HTTP 412"):
			t.Errorf("concurrent loser: %v; recorded fact is HTTP 412", err)
		}
	}
	if wins != 1 {
		t.Errorf("%d winners among 3 concurrent creates", wins)
	}
	t.Logf("three concurrent creates on one key took %s", time.Since(start).Round(time.Millisecond))
}

func repoRoot(t *testing.T) string {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "compose.yaml")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("compose.yaml not found above the test directory")
		}
		dir = parent
	}
}

// An acknowledged write survives a SeaweedFS restart. Opt-in: it restarts the shared
// seaweedfs service of compose project "flamethrower", which disturbs any other test run
// using it.
func TestS3WriteSurvivesRestart(t *testing.T) {
	s3Config(t) // skip early when unset
	if os.Getenv("FLAME_TEST_S3_RESTART") != "1" {
		t.Skip("FLAME_TEST_S3_RESTART!=1: skipping the SeaweedFS restart test (it restarts the shared container)")
	}
	st := newS3(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	key := "restart/" + randomHex(8)
	body := []byte("acknowledged before restart " + key)
	if err := st.CreateIfAbsent(ctx, key, body); err != nil {
		t.Fatalf("create: %v", err)
	}
	cmd := exec.CommandContext(ctx, "docker", "compose", "-p", "flamethrower", "restart", "seaweedfs")
	cmd.Dir = repoRoot(t)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("docker compose restart seaweedfs: %v\n%s", err, out)
	}
	deadline := time.Now().Add(90 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		b, _, err := st.Get(ctx, key, 1<<10)
		if err == nil {
			if string(b) != string(body) {
				t.Fatalf("after restart read %q; want %q", b, body)
			}
			t.Logf("read back after restart")
			return
		}
		// While SeaweedFS starts, reads fail (refused connections, 5xx, or 404 while the
		// filer loads); poll until the deadline and report the last error.
		lastErr = err
		time.Sleep(time.Second)
	}
	t.Fatalf("object not readable within 90 s of the restart: %v", lastErr)
}

// Offline: signed URLs point at the advertised endpoint, not the one flamed dials, and
// a conditional PUT signs If-None-Match into the request.
func TestS3PresignUsesAdvertisedEndpoint(t *testing.T) {
	st, err := objstore.NewS3(context.Background(), objstore.S3Config{
		Endpoint:           "http://127.0.0.1:28333",
		AdvertisedEndpoint: "http://nodes.example:9000",
		Bucket:             "b",
		Prefix:             "root",
		AccessKey:          "ak",
		SecretKey:          "sk",
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := st.PresignPut(context.Background(), "jobs/j/attempts/a/outcome.json", time.Minute, true)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	// Path style: /<bucket>/<root>/<key>.
	if u.Host != "nodes.example:9000" || u.Path != "/b/root/jobs/j/attempts/a/outcome.json" {
		t.Fatalf("signed URL host %q path %q; want nodes.example:9000 and /b/root/jobs/j/attempts/a/outcome.json", u.Host, u.Path)
	}
	if s.Method != "PUT" || s.Headers["If-None-Match"] != "*" || !strings.Contains(u.Query().Get("X-Amz-SignedHeaders"), "if-none-match") {
		t.Fatalf("signed %s headers %v signed-headers %q; want PUT with If-None-Match: * signed", s.Method, s.Headers, u.Query().Get("X-Amz-SignedHeaders"))
	}
	if _, ok := s.Headers["Host"]; ok {
		t.Fatalf("Headers carries Host; net/http sets it from the URL")
	}
}

func TestS3ConfigValidation(t *testing.T) {
	good := objstore.S3Config{Endpoint: "http://h:1", Bucket: "b", AccessKey: "a", SecretKey: "s"}
	if _, err := objstore.NewS3(context.Background(), good); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	for name, edit := range map[string]func(*objstore.S3Config){
		"no endpoint":       func(c *objstore.S3Config) { c.Endpoint = "" },
		"endpoint not http": func(c *objstore.S3Config) { c.Endpoint = "ftp://h" },
		"bad advertised":    func(c *objstore.S3Config) { c.AdvertisedEndpoint = "nodes:9000" },
		"no bucket":         func(c *objstore.S3Config) { c.Bucket = "" },
		"no access key":     func(c *objstore.S3Config) { c.AccessKey = "" },
		"no secret key":     func(c *objstore.S3Config) { c.SecretKey = "" },
	} {
		c := good
		edit(&c)
		if _, err := objstore.NewS3(context.Background(), c); !errors.Is(err, domain.ErrValidation) {
			t.Errorf("%s: %v; want validation", name, err)
		}
	}
}
