// Story: `flame preflight --remote` reports a signed round trip only after making one.
//
// What these tests prove (PLAN.md section 4.2 item 2, S12; Fable review finding 6): every
// run writes fresh bytes through a signed PUT and reads them back through a signed GET;
// a second run on the same store still makes both requests; a store the node cannot
// reach fails the row even after an earlier run passed; a flamed that offers no PUT, or
// a GET that returns other bytes, fails the row.
// How they probe: signedRoundTrip against an httptest flamed that answers
// POST /v1/blobs/uploads the way control.BlobUploads does, signing URLs on a second
// httptest server that plays the object store and counts requests.
// The address row (`remote: object store address`) names the host flamed signs URLs for
// and fails when a node on another host could not dial it: a loopback address behind a
// flamed that is not on loopback, a name that resolves to loopback here (an alias,
// "localhost."), or a name that does not resolve (a Compose service name). Hosts are judged
// by the addresses they resolve to: an alias of loopback on both sides is still one host.
// What they do not prove: real S3 signatures (demo-s0 runs `flame preflight` against the
// development SeaweedFS) or a second host (`make demo-cluster` runs it across the tailnet).
package cli

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/httpapi"
)

type fakeStore struct {
	mu         sync.Mutex
	objs       map[string][]byte
	puts, gets int
	corrupt    bool // GET answers other bytes
}

func (f *fakeStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.URL.Path
	switch r.Method {
	case http.MethodPut:
		b, _ := io.ReadAll(r.Body)
		f.objs[key] = b
		f.puts++
	case http.MethodGet:
		f.gets++
		b, ok := f.objs[key]
		if !ok {
			http.Error(w, "no such key", http.StatusNotFound)
			return
		}
		if f.corrupt {
			b = append([]byte("x"), b...)
		}
		_, _ = w.Write(b)
	}
}

// fakeFlamed answers POST /v1/blobs/uploads: a signed GET for stored digests, a signed
// PUT for the rest (alwaysPresent: claims every digest is stored and signs no PUT).
func fakeFlamed(t *testing.T, st *fakeStore, storeURL string, alwaysPresent bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/blobs/uploads" {
			http.NotFound(w, r)
			return
		}
		var req httpapi.BlobUploadsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
		}
		out := httpapi.BlobUploadsResponse{}
		for _, d := range req.Digests {
			key := "/blobs/" + d
			st.mu.Lock()
			_, ok := st.objs[key]
			st.mu.Unlock()
			u := httpapi.BlobUploadDTO{Digest: d}
			if ok || alwaysPresent {
				u.Present = true
				u.Get = &httpapi.SignedDTO{Method: "GET", URL: storeURL + key}
			} else {
				u.Put = &httpapi.SignedDTO{Method: "PUT", URL: storeURL + key}
			}
			out.Uploads = append(out.Uploads, u)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
}

func probeEnv(t *testing.T, alwaysPresent bool) (*fakeStore, *httptest.Server, *httpapi.Client) {
	st := &fakeStore{objs: map[string][]byte{}}
	ss := httptest.NewServer(st)
	t.Cleanup(ss.Close)
	fl := fakeFlamed(t, st, ss.URL, alwaysPresent)
	t.Cleanup(fl.Close)
	return st, ss, httpapi.NewClient(fl.URL, "")
}

func probe(cl *httpapi.Client) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return signedRoundTrip(ctx, cl, &http.Client{Timeout: 5 * time.Second})
}

func TestSignedRoundTripWritesAndReadsEveryRun(t *testing.T) {
	st, _, cl := probeEnv(t, false)
	for run := 1; run <= 2; run++ {
		ev, err := probe(cl)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		st.mu.Lock()
		puts, gets := st.puts, st.gets
		st.mu.Unlock()
		if puts != run || gets != run {
			t.Fatalf("run %d: store saw %d PUTs and %d GETs; want %d of each (evidence %q)", run, puts, gets, run, ev)
		}
		if !strings.Contains(ev, "PUT then GET") {
			t.Fatalf("evidence %q does not describe the round trip", ev)
		}
	}
}

// The defect: after one run anywhere the constant probe blob existed, no PUT was made,
// and the row passed on a node that could not reach the store.
func TestSignedRoundTripFailsWhenStoreUnreachableAfterAPass(t *testing.T) {
	_, ss, cl := probeEnv(t, false)
	if _, err := probe(cl); err != nil {
		t.Fatalf("first run: %v", err)
	}
	ss.Close()
	if ev, err := probe(cl); err == nil {
		t.Fatalf("store unreachable, yet the row passed: %q", ev)
	}
}

func TestSignedRoundTripFailsWithoutAPut(t *testing.T) {
	_, _, cl := probeEnv(t, true)
	if ev, err := probe(cl); err == nil || !strings.Contains(err.Error(), "no PUT") {
		t.Fatalf("flamed offered no PUT: %q, %v; want a failure naming it", ev, err)
	}
}

func TestSignedRoundTripFailsOnOtherBytes(t *testing.T) {
	st, _, cl := probeEnv(t, false)
	st.corrupt = true
	if ev, err := probe(cl); err == nil || !strings.Contains(err.Error(), "differ") {
		t.Fatalf("GET returned other bytes: %q, %v; want a failure", ev, err)
	}
}

// The cluster leg (PLAN.md D40, section 4.2 item 2): a node on another host is handed
// signed URLs that name whatever flamed was told to advertise. The address row says which
// address that is and fails, naming the setting to change, when no node elsewhere could
// dial it; the round trip alone would only say "transport error".
func TestStoreAddressRow(t *testing.T) {
	// resolves("name=addr,addr", ...): the names this host can look up and their addresses;
	// a bare name resolves to a public address.
	resolves := func(names ...string) func(context.Context, string) ([]string, error) {
		return func(_ context.Context, h string) ([]string, error) {
			for _, n := range names {
				name, addrs, given := strings.Cut(n, "=")
				if name != h {
					continue
				}
				if !given {
					return []string{"203.0.113.7"}, nil
				}
				return strings.Split(addrs, ","), nil
			}
			return nil, &net.DNSError{Err: "no such host", Name: h, IsNotFound: true}
		}
	}
	for _, c := range []struct {
		name, flamed, signed string
		lookup               func(context.Context, string) ([]string, error)
		wantErr              string // empty: the row passes
		wantEv               string
	}{
		{name: "tailnet address on both", flamed: "http://100.70.66.48:36700", signed: "http://100.70.66.48:36333/b/k?X-Amz-Signature=1",
			lookup: resolves(), wantEv: "100.70.66.48:36333"},
		{name: "a name that resolves", flamed: "http://ctl.example:7700", signed: "http://store.example:8333/b/k",
			lookup: resolves("store.example"), wantEv: "store.example:8333"},
		{name: "loopback on both: one host", flamed: "http://127.0.0.1:7700", signed: "http://127.0.0.1:38333/b/k",
			lookup: resolves(), wantEv: "127.0.0.1:38333"},
		{name: "localhost on both: one host", flamed: "http://localhost:7700", signed: "http://localhost:38333/b/k",
			lookup: resolves("localhost=::1,127.0.0.1"), wantEv: "localhost:38333"},
		{name: "an alias of loopback on both: one host", flamed: "http://ctl.internal:7700", signed: "http://127.0.0.1:38333/b/k",
			lookup: resolves("ctl.internal=127.0.0.1"), wantEv: "127.0.0.1:38333"},
		{name: "aliases of loopback on both: one host", flamed: "http://ctl.internal:7700", signed: "http://store.internal:38333/b/k",
			lookup: resolves("ctl.internal=127.0.0.1", "store.internal=127.0.1.1"), wantEv: "store.internal:38333 (resolves to 127.0.1.1) (loopback"},
		{name: "remote names on both", flamed: "http://ctl.example:7700", signed: "http://store.example:8333/b/k",
			lookup: resolves("ctl.example=100.70.66.48", "store.example=100.70.66.48"), wantEv: "store.example:8333 (resolves to 100.70.66.48)"},
		{name: "flamed remote, store loopback", flamed: "http://100.70.66.48:36700", signed: "http://127.0.0.1:38333/b/k",
			lookup: resolves(), wantErr: "FLAME_S3_ADVERTISED_ENDPOINT"},
		{name: "flamed remote, store localhost", flamed: "http://100.70.66.48:36700", signed: "http://localhost:38333/b/k",
			lookup: resolves("localhost=::1,127.0.0.1"), wantErr: "loopback"},
		{name: "flamed remote, store a name that resolves to loopback", flamed: "http://100.70.66.48:36700", signed: "http://localhost.:37333/b/k",
			lookup: resolves("localhost.=::1,127.0.0.1"), wantErr: "localhost.:37333 (resolves to ::1, 127.0.0.1), a loopback address"},
		{name: "flamed a remote name, store an alias of loopback", flamed: "http://ctl.example:7700", signed: "http://store.internal:8333/b/k",
			lookup: resolves("ctl.example=100.70.66.48", "store.internal=127.0.0.1"), wantErr: "loopback"},
		{name: "flamed remote, store a name with one loopback address among others", flamed: "http://100.70.66.48:36700", signed: "http://mixed.example:8333/b/k",
			lookup: resolves("mixed.example=100.70.66.48,127.0.0.1"), wantErr: "loopback"},
		// The local-store exception needs flamed shown to be on this host: every address
		// of its name local. One local answer among others does not show it.
		{name: "flamed a name with one loopback address among others, store loopback", flamed: "http://control.example:7700", signed: "http://127.0.0.1:38333/b/k",
			lookup: resolves("control.example=192.0.2.1,127.0.0.1"), wantErr: "control.example:7700 (resolves to 192.0.2.1, 127.0.0.1, not only to this host)"},
		{name: "flamed a name with one loopback address among others, store an alias of loopback", flamed: "http://control.example:7700", signed: "http://store.internal:38333/b/k",
			lookup: resolves("control.example=127.0.0.1,192.0.2.1", "store.internal=127.0.0.1"), wantErr: "loopback"},
		{name: "flamed localhost with an address elsewhere, store loopback", flamed: "http://localhost:7700", signed: "http://127.0.0.1:38333/b/k",
			lookup: resolves("localhost=127.0.0.1,192.0.2.1"), wantErr: "not only to this host"},
		{name: "flamed a name with two loopback addresses, store loopback: one host", flamed: "http://ctl.internal:7700", signed: "http://127.0.0.1:38333/b/k",
			lookup: resolves("ctl.internal=::1,127.0.0.1"), wantEv: "127.0.0.1:38333 (loopback"},
		{name: "flamed a name with one loopback address among others, store remote", flamed: "http://control.example:7700", signed: "http://100.70.66.48:36333/b/k",
			lookup: resolves("control.example=192.0.2.1,127.0.0.1"), wantEv: "100.70.66.48:36333"},
		{name: "flamed remote, store the unspecified address", flamed: "http://100.70.66.48:36700", signed: "http://0.0.0.0:8333/b/k",
			lookup: resolves(), wantErr: "FLAME_S3_ADVERTISED_ENDPOINT"},
		{name: "flamed a name that does not resolve, store loopback", flamed: "http://gone.example:7700", signed: "http://127.0.0.1:8333/b/k",
			lookup: resolves(), wantErr: "loopback"},
		{name: "flamed remote, store ::1", flamed: "http://ctl.example:7700", signed: "http://[::1]:38333/b/k",
			lookup: resolves("ctl.example"), wantErr: "loopback"},
		{name: "a Compose service name", flamed: "http://100.70.66.48:36700", signed: "http://seaweedfs:8333/b/k",
			lookup: resolves(), wantErr: "seaweedfs"},
		{name: "not a URL", flamed: "http://100.70.66.48:36700", signed: "::::", lookup: resolves(), wantErr: "signed URL"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fu, err := url.Parse(c.flamed)
			if err != nil {
				t.Fatal(err)
			}
			ev, err := storeAddress(context.Background(), fu, c.signed, c.lookup)
			switch {
			case c.wantErr == "" && err != nil:
				t.Fatalf("want a pass, got %v", err)
			case c.wantErr == "" && !strings.Contains(ev, c.wantEv):
				t.Fatalf("evidence %q does not name %s", ev, c.wantEv)
			case c.wantErr != "" && err == nil:
				t.Fatalf("want a failure naming %q, got a pass: %q", c.wantErr, ev)
			case c.wantErr != "" && !strings.Contains(err.Error(), c.wantErr):
				t.Fatalf("failure %q does not name %q", err, c.wantErr)
			}
		})
	}
}

// The row is made from a URL flamed really signed: a flamed that signs for a Compose
// service name fails it, and the same flamed signing for the store's real address passes.
func TestStoreAddressRowAsksFlamed(t *testing.T) {
	st, ss, cl := probeEnv(t, false)
	ctx := context.Background()
	fu, _ := url.Parse("http://127.0.0.1:7700")
	ev, err := signedStoreAddress(ctx, cl, fu)
	if err != nil || !strings.Contains(ev, strings.TrimPrefix(ss.URL, "http://")) {
		t.Fatalf("store at %s: evidence %q, err %v", ss.URL, ev, err)
	}
	st.mu.Lock()
	puts := st.puts
	st.mu.Unlock()
	if puts != 0 {
		t.Fatalf("the address row wrote %d objects; it must only ask for a URL", puts)
	}
	bad := fakeFlamed(t, st, "http://seaweedfs.invalid:8333", false)
	defer bad.Close()
	if ev, err := signedStoreAddress(ctx, httpapi.NewClient(bad.URL, ""), fu); err == nil || !strings.Contains(err.Error(), "seaweedfs.invalid") {
		t.Fatalf("a name that does not resolve: %q, %v; want a failure naming it", ev, err)
	}
}
