// Story: clients misbehave at the HTTP boundary (PLAN.md slice 8 fault harness). A client
// that sends headers slowly, one that stops halfway through a body, and one that resets
// its connection mid-body each lose their connection within the configured timeout, never
// cause the request's side effect (a body that did not fully arrive is never acted on),
// and never stop a well-behaved client from being served at the same time. The server
// under test is the one flamed builds (NewHTTPServer) with short timeouts, over real
// TCP connections.
package httpapi

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type faultRig struct {
	addr  string
	acted atomic.Int64 // side effects: bodies fully decoded and acted on
}

func startFaultRig(t *testing.T) *faultRig {
	t.Helper()
	rig := &faultRig{}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/thing", func(w http.ResponseWriter, r *http.Request) {
		var v struct{ Name string }
		if err := decode(r, &v); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		rig.acted.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	srv := NewHTTPServer(mux, Timeouts{ReadHeader: 300 * time.Millisecond, Read: 600 * time.Millisecond, Idle: time.Second})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	rig.addr = ln.Addr().String()
	return rig
}

// goodRequest must succeed promptly whatever the bad clients are doing.
func (rig *faultRig) goodRequest(t *testing.T) {
	t.Helper()
	c := &http.Client{Timeout: 2 * time.Second}
	req, _ := http.NewRequest(http.MethodPut, "http://"+rig.addr+"/v1/thing", strings.NewReader(`{"Name":"ok"}`))
	t0 := time.Now()
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("well-behaved request failed while a bad client was connected: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || time.Since(t0) > time.Second {
		t.Fatalf("well-behaved request: status %d after %v", resp.StatusCode, time.Since(t0))
	}
}

// closedWithin waits for the server to drop conn and reports how long it took.
func closedWithin(t *testing.T, conn net.Conn, limit time.Duration) time.Duration {
	t.Helper()
	t0 := time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(limit))
	_, err := io.Copy(io.Discard, conn) // returns when the server closes (or our deadline)
	took := time.Since(t0)
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("server still held the connection after %v", limit)
	}
	return took
}

func TestSlowHeadersAreCut(t *testing.T) {
	rig := startFaultRig(t)
	conn, err := net.Dial("tcp", rig.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "PUT /v1/thing HTTP/1.1\r\nHost: x\r\n") // headers never finish
	rig.goodRequest(t)
	closedWithin(t, conn, 3*time.Second)
	if n := rig.acted.Load(); n != 1 {
		t.Fatalf("side effects %d, want 1 (only the good request)", n)
	}
}

func TestHungBodyIsCutAndNotActedOn(t *testing.T) {
	rig := startFaultRig(t)
	conn, err := net.Dial("tcp", rig.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `{"Name":"never-finished"}`
	fmt.Fprintf(conn, "PUT /v1/thing HTTP/1.1\r\nHost: x\r\nContent-Length: %d\r\n\r\n%s", len(body), body[:8])
	rig.goodRequest(t)
	// The server answers 400 (body read timed out) or just closes; either way, no effect.
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("half a body was acted on")
		}
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatalf("server still held a hung body after 3s")
	}
	if n := rig.acted.Load(); n != 1 {
		t.Fatalf("side effects %d, want 1 (only the good request)", n)
	}
}

func TestResetMidBodyIsNotActedOn(t *testing.T) {
	rig := startFaultRig(t)
	for i := 0; i < 20; i++ {
		conn, err := net.Dial("tcp", rig.addr)
		if err != nil {
			t.Fatal(err)
		}
		body := `{"Name":"reset"}`
		fmt.Fprintf(conn, "PUT /v1/thing HTTP/1.1\r\nHost: x\r\nContent-Length: %d\r\n\r\n%s", len(body), body[:5])
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetLinger(0) // close sends RST
		}
		conn.Close()
	}
	rig.goodRequest(t)
	time.Sleep(200 * time.Millisecond)
	if n := rig.acted.Load(); n != 1 {
		t.Fatalf("side effects %d, want 1 (only the good request)", n)
	}
}
