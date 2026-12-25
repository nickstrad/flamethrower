// Story: one frame of `flame top` shows the nodes, the queue and the running attempts.
//
// What these tests prove: renderTop prints queue depth and age, each node's state,
// capacity and use, each listed attempt with its whole job ID, says how many attempts
// are not listed, and drops control characters from a node's name.
// The watching `flame top` (no --once) stops on the first authentication failure with
// the error `flame` prints as one (D31): a wrong token does not get better by asking
// again, so there is one request, not a screen that repeats the error for ever. Any other
// failure is shown in the frame and the next tick asks again, since flamed may be
// restarting.
// How they probe: rendering a fixed status response into a buffer; the watch loop runs
// the real command against a stand-in flamed that counts its requests.
// What they do not prove: signal handling, or the server's numbers.
package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"

	"github.com/nickstrad/flamethrower/internal/httpapi"
)

func TestRenderTop(t *testing.T) {
	st := httpapi.StatusResponse{QueueDepth: 4, QueueAgeMS: 65_000, Running: 3,
		Nodes: []httpapi.StatusNodeDTO{{NodeDTO: httpapi.NodeDTO{NodeID: "node-1", Name: "node\x1b[2J-01", Arch: "amd64",
			State: "ACTIVE", SessionID: "abcdef0123456789", Capacity: httpapi.CapacityDTO{VCPUs: 4, MemMiB: 2048, DiskMiB: 8192}},
			Used: httpapi.CapacityDTO{VCPUs: 1, MemMiB: 256, DiskMiB: 208}}},
		Attempts: []httpapi.StatusAttemptDTO{{JobID: "0193e5a2c7b47d0e8f3a1b2c3d4e5f60", AttemptID: "0123456789abcdef",
			Ordinal: 2, NodeID: "node-1", State: "RUNNING", AgeMS: 3000}},
	}
	var b bytes.Buffer
	if err := renderTop(&b, st); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{"queue depth 4", "queue age 1m5s", "running 3", "node[2J-01", "abcdef01",
		"4c/2048M/8192M", "1c/256M/208M", "0193e5a2c7b47d0e8f3a1b2c3d4e5f60", "01234567 #2", "(2 more not listed)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.ContainsRune(out, 0x1b) {
		t.Errorf("escape sequence reached the terminal: %q", out)
	}
}

// Pins: D31. Review finding 4.
func TestTopWatchingStopsOnABadToken_D31(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// A second request means the loop went round: end the watch so the test can say so.
		if calls.Add(1) >= 2 {
			defer cancel()
		}
		jsonReply(w, http.StatusUnauthorized, httpapi.ErrorBody{Error: httpapi.ErrorDTO{Kind: "auth", Code: "unauthorized",
			Message: "missing or wrong token"}})
	}))
	defer srv.Close()
	var out bytes.Buffer
	cmd := topCmd(&Env{Out: &out, Err: io.Discard, URL: srv.URL, Token: "wrong"})
	cmd.SetArgs([]string{"--interval", "100ms"})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	err := cmd.ExecuteContext(ctx)
	if calls.Load() != 1 || !errors.Is(err, domain.ErrAuth) {
		t.Fatalf("watching top against a 401: %d status requests, error %v; want one request and an authentication error", calls.Load(), err)
	}
	if strings.Contains(out.String(), "flame top:") {
		t.Fatalf("the authentication failure was drawn as a frame, not returned:\n%s", out.String())
	}

	// Through Main, as the operator runs it: the guidance on stderr and exit 1.
	calls.Store(-1000) // no cancel on this leg
	var stdout, stderr bytes.Buffer
	if code := Main([]string{"--url", srv.URL, "top", "--interval", "100ms"}, &stdout, &stderr); code != 1 {
		t.Fatalf("flame top with a bad token: exit %d; want 1", code)
	}
	for _, want := range []string{"flame: authentication failed", "FLAME_API_TOKEN"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr %q; missing %q", stderr.String(), want)
		}
	}
}

// A failure that may pass is drawn and asked again; the frame after it is the cluster.
func TestTopWatchingRefreshesThroughATransientFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch calls.Add(1) {
		case 1:
			jsonReply(w, http.StatusServiceUnavailable, httpapi.ErrorBody{Error: httpapi.ErrorDTO{Kind: "infrastructure",
				Code: "infrastructure", Message: "postgres is away", Retryable: true}})
		case 2:
			jsonReply(w, http.StatusOK, httpapi.StatusResponse{QueueDepth: 7})
		default:
			cancel()
			jsonReply(w, http.StatusOK, httpapi.StatusResponse{QueueDepth: 7})
		}
	}))
	defer srv.Close()
	var out bytes.Buffer
	cmd := topCmd(&Env{Out: &out, Err: io.Discard, URL: srv.URL})
	cmd.SetArgs([]string{"--interval", "100ms"})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	if err := cmd.ExecuteContext(ctx); err != nil {
		t.Fatalf("watching top through a 503: %v; want it to keep going until interrupted", err)
	}
	if calls.Load() < 2 || !strings.Contains(out.String(), "flame top: ") || !strings.Contains(out.String(), "queue depth 7") {
		t.Fatalf("%d requests; want the failure drawn and then a frame with the queue:\n%s", calls.Load(), out.String())
	}
}
