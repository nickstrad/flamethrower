// Story: an operator drains a node that may be gone, lists a large cluster, asks what
// garbage collection would delete, or runs any command with a bad token.
//
// What these tests prove: `flame node drain` says which of the four cases happened, in
// words, from the state flamed found the node in, and that a drain of a LOST node is
// recorded and pending, and prints the reply itself with --json (D27); `flame node ls`
// follows the pages of GET /v1/nodes to the last one, prints every node once sorted by
// name, and marks a LOST node whose drain is pending; `flame top` says when the node list
// was truncated and how many nodes there are in all; `flame gc` prints the counts of the
// whole set and says when the listing was cut (PLAN.md section 13.1, bounded lists); a 401
// with kind "auth" is printed as an authentication failure that names FLAME_API_TOKEN, and
// exits 1 like any other runtime failure, while a usage error still exits 2 (D31).
// How they probe: the real command tree (Main) against a stand-in flamed that serves
// canned replies in the wire shapes of internal/httpapi.
// What they do not prove: that flamed sends those replies
// (internal/control/operator_int_test.go and internal/httpapi/auth_test.go do).
package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nickstrad/flamethrower/internal/httpapi"
)

const testNode = "0123456789abcdef0123456789abcdef"

// run runs flame against srv and returns the exit code, stdout and stderr.
func run(t *testing.T, srv *httptest.Server, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := Main(append([]string{"--url", srv.URL}, args...), &out, &errb)
	return code, out.String(), errb.String()
}

func jsonReply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func TestNodeDrainSaysWhatHappened_D27(t *testing.T) {
	for _, c := range []struct {
		state   string
		pending bool
		want    []string
	}{
		{"ACTIVE", false, []string{testNode, "was ACTIVE", "draining now"}},
		{"DRAINING", false, []string{"already DRAINING", "nothing to do"}},
		{"LEFT", false, []string{"already LEFT", "nothing to drain"}},
		{"LOST", true, []string{"is LOST", "drain recorded and pending", "registers again", "flame node evict"}},
	} {
		mux := http.NewServeMux()
		mux.HandleFunc("POST /v1/nodes/{node_id}/drain", func(w http.ResponseWriter, r *http.Request) {
			jsonReply(w, 200, httpapi.DrainResponse{NodeID: r.PathValue("node_id"), State: c.state, DrainPending: c.pending})
		})
		srv := httptest.NewServer(mux)
		code, out, errOut := run(t, srv, "node", "drain", testNode)
		if code != 0 || errOut != "" {
			t.Fatalf("%s: exit %d, stderr %q", c.state, code, errOut)
		}
		for _, w := range c.want {
			if !strings.Contains(out, w) {
				t.Errorf("drain of a %s node printed %q; missing %q", c.state, out, w)
			}
		}
		if strings.Count(out, "\n") != 1 {
			t.Errorf("drain of a %s node printed %d lines; want one: %q", c.state, strings.Count(out, "\n"), out)
		}
		code, out, _ = run(t, srv, "--json", "node", "drain", testNode)
		var got httpapi.DrainResponse
		if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || got.State != c.state || got.DrainPending != c.pending || got.NodeID != testNode {
			t.Errorf("--json drain of a %s node: exit %d, %q (%v)", c.state, code, out, err)
		}
		srv.Close()
	}
	// An unknown node is an error, exit 1, with flamed's code.
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/nodes/{node_id}/drain", func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, 404, httpapi.ErrorBody{Error: httpapi.ErrorDTO{Kind: "not_found", Code: "unknown_node", Message: "node is not known"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	if code, out, errOut := run(t, srv, "node", "drain", testNode); code != 1 || out != "" || !strings.Contains(errOut, "unknown_node") {
		t.Fatalf("drain of an unknown node: exit %d, stdout %q, stderr %q; want exit 1 naming unknown_node", code, out, errOut)
	}
}

func TestNodeLsFollowsPages(t *testing.T) {
	// Three pages by node ID; names are in the opposite order, so the sort is visible.
	ids := []string{"1" + testNode[1:], "2" + testNode[1:], "3" + testNode[1:], "4" + testNode[1:], "5" + testNode[1:]}
	var asked []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/nodes", func(w http.ResponseWriter, r *http.Request) {
		after := r.URL.Query().Get("after")
		asked = append(asked, after)
		out := httpapi.NodesResponse{Nodes: []httpapi.NodeDTO{}}
		for i, id := range ids {
			if id > after && len(out.Nodes) < 2 {
				d := httpapi.NodeDTO{NodeID: id, Name: fmt.Sprintf("node-%c", 'e'-i), Arch: "amd64", State: "ACTIVE", SessionID: testNode}
				if i == 4 {
					d.State, d.SessionID, d.DrainPending = "LOST", "", true
				}
				out.Nodes = append(out.Nodes, d)
			}
		}
		if len(out.Nodes) == 2 {
			out.Next = out.Nodes[1].NodeID
		}
		jsonReply(w, 200, out)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	code, out, errOut := run(t, srv, "node", "ls")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
	if want := []string{"", ids[1], ids[3]}; fmt.Sprint(asked) != fmt.Sprint(want) {
		t.Fatalf("pages asked after %q; want %q: each page starts after the last one's `next`", asked, want)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 6 {
		t.Fatalf("printed %d lines; want a header and five nodes:\n%s", len(lines), out)
	}
	for i, name := range []string{"node-a", "node-b", "node-c", "node-d", "node-e"} {
		if !strings.HasPrefix(lines[i+1], name+" ") {
			t.Errorf("row %d is %q; want %s (sorted by name)", i, lines[i+1], name)
		}
	}
	if !strings.Contains(lines[1], "LOST (drain pending)") {
		t.Errorf("the LOST node's row does not say its drain is pending: %q", lines[1])
	}
	asked = nil
	code, out, _ = run(t, srv, "--json", "node", "ls")
	var got []httpapi.NodeDTO
	if err := json.Unmarshal([]byte(out), &got); code != 0 || err != nil || len(got) != 5 || len(asked) != 3 {
		t.Fatalf("--json: exit %d, %d nodes over %d pages (%v); want 5 over 3", code, len(got), len(asked), err)
	}
}

func TestTopSaysWhenNodesAreTruncated(t *testing.T) {
	st := httpapi.StatusResponse{NodeStates: map[string]int{"ACTIVE": 480, "LOST": 30, "LEFT": 90},
		Nodes: []httpapi.StatusNodeDTO{
			{NodeDTO: httpapi.NodeDTO{NodeID: "n1", Name: "a", State: "ACTIVE", SessionID: "s"}},
			{NodeDTO: httpapi.NodeDTO{NodeID: "n2", Name: "b", State: "LOST", DrainPending: true}},
		}, NodesTruncated: true}
	var b bytes.Buffer
	if err := renderTop(&b, st); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"node list truncated: 2 of 600 nodes shown", "flame node ls", "LOST (drain pending)"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in:\n%s", want, b.String())
		}
	}
	st.NodesTruncated = false
	b.Reset()
	if err := renderTop(&b, st); err != nil || strings.Contains(b.String(), "truncated") {
		t.Errorf("a complete node list says truncated (%v):\n%s", err, b.String())
	}
}

func TestGCSaysWhenTheListingIsCut(t *testing.T) {
	rep := httpapi.GCReport{LosingAttempts: []string{"jobs/a/attempts/b/outcome.json"}, OldAttempts: []string{}, Blobs: []string{"blobs/sha256/aa/x"},
		LosingCount: 700, OldCount: 3, BlobCount: 40, Truncated: true, Bytes: 9000, KeptSpecs: 5}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/gc", func(w http.ResponseWriter, r *http.Request) { jsonReply(w, 200, rep) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	code, out, _ := run(t, srv, "gc")
	for _, want := range []string{"deletable: 700 losing-attempt files, 3 old-epoch attempt files, 40 unreachable blobs, 9000 bytes",
		"  jobs/a/attempts/b/outcome.json", "(listing truncated: 2 of 743 keys shown"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("exit %d; missing %q in:\n%s", code, want, out)
		}
	}
	rep.Truncated, rep.LosingCount, rep.OldCount, rep.BlobCount = false, 1, 0, 1
	if _, out, _ = run(t, srv, "gc"); strings.Contains(out, "truncated") || !strings.Contains(out, "deletable: 1 losing-attempt files, 0 old-epoch attempt files, 1 unreachable blobs") {
		t.Errorf("a complete listing:\n%s", out)
	}
}

func TestBadTokenIsAnAuthenticationFailure_D31(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, 401, httpapi.ErrorBody{Error: httpapi.ErrorDTO{Kind: "auth", Code: "unauthorized", Message: "missing or wrong token"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	for _, args := range [][]string{{"node", "ls"}, {"top", "--once"}, {"gc"}, {"node", "drain", testNode}, {"job", "ls"}} {
		code, out, errOut := run(t, srv, args...)
		if code != 1 || out != "" {
			t.Errorf("flame %v: exit %d, stdout %q; want exit 1 and nothing on stdout", args, code, out)
		}
		for _, want := range []string{"flame: authentication failed", "FLAME_API_TOKEN", "unauthorized", srv.URL} {
			if !strings.Contains(errOut, want) {
				t.Errorf("flame %v: stderr %q; missing %q", args, errOut, want)
			}
		}
	}
	// Other failures keep their words and codes.
	bad := http.NewServeMux()
	bad.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, 400, httpapi.ErrorBody{Error: httpapi.ErrorDTO{Kind: "validation", Code: "validation", Message: "nope"}})
	})
	srv2 := httptest.NewServer(bad)
	defer srv2.Close()
	if code, _, errOut := run(t, srv2, "node", "ls"); code != 1 || strings.Contains(errOut, "authentication") {
		t.Errorf("a validation error: exit %d, stderr %q; want exit 1 and no talk of authentication", code, errOut)
	}
	if code, _, _ := run(t, srv, "node", "drain"); code != 2 {
		t.Errorf("a usage error: exit %d; want 2", code)
	}
}
