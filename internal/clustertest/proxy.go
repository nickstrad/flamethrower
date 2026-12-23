package clustertest

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"testing"
	"time"
)

// DropProxy is a reverse proxy in front of flamed. Armed with DropReplyOnce, it lets the
// first matching request reach flamed, reads flamed's whole answer (so whatever flamed
// made durable has landed), and then closes the client's connection without a reply:
// the client sees a lost answer to a call that took effect. Armed with Gate, it holds
// the first request to each named path until one has arrived for every path and then
// lets them go together: a barrier at the I/O boundary, so two clients of different
// speeds (a CLI process and an in-process call) reach flamed at the same time. Every
// other request passes through unchanged.
type DropProxy struct {
	URL      string
	upstream *url.URL
	rp       *httputil.ReverseProxy
	srv      *httptest.Server

	mu       sync.Mutex
	gate     map[string]bool // path -> arrived
	open     chan struct{}   // closed when every gated path has arrived
	method   string
	path     string
	dropped  bool
	upStatus int    // flamed's status for the dropped request
	upBody   []byte // flamed's body for the dropped request
}

// NewDropProxy starts a proxy to upstream (e.g. Cluster.URL); it is closed when the test
// ends.
func NewDropProxy(t testing.TB, upstream string) *DropProxy {
	t.Helper()
	u, err := url.Parse(upstream)
	if err != nil {
		t.Fatalf("clustertest: proxy upstream %q: %v", upstream, err)
	}
	p := &DropProxy{upstream: u, rp: httputil.NewSingleHostReverseProxy(u)}
	p.rp.Transport = &http.Transport{DisableKeepAlives: true}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	p.URL = p.srv.URL
	t.Cleanup(p.srv.Close)
	return p
}

// DropReplyOnce arms the proxy for the next request with this method and path.
func (p *DropProxy) DropReplyOnce(method, path string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.method, p.path, p.dropped = method, path, false
}

// Gate holds the next request to each path until a request to every path has arrived.
func (p *DropProxy) Gate(paths ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gate, p.open = map[string]bool{}, make(chan struct{})
	for _, x := range paths {
		p.gate[x] = false
	}
}

// waitGate holds r if its path is gated and not yet arrived; it reports false if the
// gate did not open within 30 s (the request then goes on alone).
func (p *DropProxy) waitGate(r *http.Request) bool {
	p.mu.Lock()
	arrived, gated := p.gate[r.URL.Path]
	if !gated || arrived {
		p.mu.Unlock()
		return true
	}
	p.gate[r.URL.Path] = true
	all := true
	for _, a := range p.gate {
		all = all && a
	}
	open := p.open
	if all {
		close(open)
	}
	p.mu.Unlock()
	select {
	case <-open:
		return true
	case <-time.After(30 * time.Second):
		return false
	}
}

// GateOpened reports whether every gated path arrived.
func (p *DropProxy) GateOpened() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.open == nil {
		return false
	}
	select {
	case <-p.open:
		return true
	default:
		return false
	}
}

// Dropped reports whether the armed request came, and flamed's answer to it.
func (p *DropProxy) Dropped() (bool, int, []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dropped, p.upStatus, p.upBody
}

func (p *DropProxy) serve(w http.ResponseWriter, r *http.Request) {
	p.waitGate(r)
	p.mu.Lock()
	match := !p.dropped && p.method != "" && r.Method == p.method && r.URL.Path == p.path
	if match {
		p.dropped = true // claimed: a concurrent duplicate passes through
	}
	p.mu.Unlock()
	if !match {
		p.rp.ServeHTTP(w, r)
		return
	}
	body, _ := io.ReadAll(r.Body)
	out, err := http.NewRequestWithContext(r.Context(), r.Method, p.upstream.String()+r.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		panic(err)
	}
	out.Header = r.Header.Clone()
	resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(out)
	status, rb := 0, []byte(nil)
	if err == nil {
		rb, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		status = resp.StatusCode
	}
	p.mu.Lock()
	p.upStatus, p.upBody = status, rb
	p.mu.Unlock()
	// Drop the reply: close the connection with nothing written.
	hj, ok := w.(http.Hijacker)
	if !ok {
		panic("clustertest: proxy response writer cannot be hijacked")
	}
	conn, _, err := hj.Hijack()
	if err == nil {
		conn.Close()
	}
}
