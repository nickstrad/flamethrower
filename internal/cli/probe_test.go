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
// What they do not prove: real S3 signatures or a remote host (demo-s0 runs
// `flame preflight` against the development SeaweedFS).
package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
