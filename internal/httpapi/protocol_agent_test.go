// Story: an agent that flamed refuses for its protocol number stops at once.
//
// What these tests prove (PLAN.md D38): when Register is answered 409 protocol_mismatch,
// the real agent (internal/agent.Node through the real httpapi.Client) sends Register
// once, does not retry, and Run returns an error carrying flamed's message, which names
// both protocol numbers, and the agent's own number; the error wraps
// agent.ErrProtocolMismatch, which cmd/flame-agent turns into exit status 3 (the systemd
// unit does not restart on 3).
// How they probe: an httptest server that answers every Register with flamed's 409 body
// and counts the calls; the agent runs on a temp state directory with no runner (it never
// gets as far as claiming).
// What they do not prove: that flamed answers so (internal/control's
// TestRegisterProtocolOverHTTP), or the binary's exit status (internal/clustertest's
// TestAgentProtocolMismatchExits).
package httpapi_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/httpapi"
)

func TestAgentStopsOnProtocolMismatch(t *testing.T) {
	var registers atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/v1/nodes/") {
			registers.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"kind":"conflict","code":"protocol_mismatch","message":"agent speaks protocol 2, flamed speaks protocol 1","retryable":false}}`)
	}))
	defer srv.Close()

	state := t.TempDir()
	cache, err := agent.NewBlobCache(state+"/cache", 1<<20, httpapi.NewTransfer())
	if err != nil {
		t.Fatal(err)
	}
	cfg := agent.Config{StateDir: state, Name: "proto", Arch: "amd64", FCVersion: "v1.19.0",
		Capacity: agent.Capacity{VCPUs: 1, MemMiB: 512, DiskMiB: 1024}, CallTimeout: 2 * time.Second}
	setProtocol(&cfg, 2, "v-test")
	n := agent.NewNode(httpapi.NewClient(srv.URL, "join"), httpapi.NewTransfer(), nil, cache, cfg,
		slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- n.Run(ctx) }()
	select {
	case err = <-done:
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatalf("Run still going 5 s after a protocol_mismatch answer (%d Register calls): the agent retries a refusal that cannot change", registers.Load())
	}
	if err == nil || !strings.Contains(err.Error(), "agent speaks protocol 2, flamed speaks protocol 1") {
		t.Fatalf("Run returned %v; want flamed's message naming both numbers", err)
	}
	if got := registers.Load(); got != 1 {
		t.Fatalf("%d Register calls, want 1", got)
	}
	checkMismatch(t, err)
}
