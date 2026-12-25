// Story: flamed checks an agent's protocol number at Register and records its version.
//
// What these tests prove (PLAN.md D38, section 2.5): over the real HTTP server on real
// Postgres, a Register that carries no protocol and no version (an agent from before D38)
// is accepted as protocol 1, and its node is listed with an empty agent_version; one that
// carries protocol 1 and a version is accepted and GET /v1/nodes and GET /v1/status show
// that version; one that carries protocol 2 is answered 409 with kind conflict, code
// protocol_mismatch, retryable false and a message naming both numbers, and changes
// nothing: its node is not listed.
// How they probe: raw JSON bodies through net/http against httpapi.NewServer over the real
// Service (control_test's env, in-memory object store), reading the replies as JSON maps,
// so the test reads exactly what an agent or the CLI receives.
// What they do not prove: what the agent does with the refusal
// (internal/httpapi's TestAgentStopsOnProtocolMismatch and internal/clustertest's
// TestAgentProtocolMismatchExits). This file uses no D38 type, so it also ran against the
// code before D38 as the witness.
package control_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

func TestRegisterProtocolOverHTTP(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	e := newEnv(t, pgURL, memoryBackend)
	srv := httptest.NewServer(httpapi.NewServer(e.svc, httpapi.ServerConfig{JoinToken: "join", APIToken: "api"},
		slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	call := func(method, path, token string, body map[string]any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequestWithContext(ctx, method, srv.URL+path, rd)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		b, _ := io.ReadAll(resp.Body)
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%s %s: %d %q", method, path, resp.StatusCode, b)
		}
		return resp.StatusCode, out
	}
	register := func(name string, extra map[string]any) (domain.NodeID, int, map[string]any) {
		nid := domain.NewNodeID()
		body := map[string]any{"name": name, "arch": "amd64", "capabilities": []string{"firecracker"},
			"fc_version": "v1.19.0", "capacity": map[string]int{"vcpus": 1, "mem_mib": 512, "disk_mib": 1024}}
		for k, v := range extra {
			body[k] = v
		}
		code, out := call("PUT", "/v1/nodes/"+nid.String()+"/sessions/"+domain.NewSessionID().String(), "join", body)
		return nid, code, out
	}
	nodes := func() map[string]map[string]any {
		code, out := call("GET", "/v1/nodes", "api", nil)
		if code != 200 {
			t.Fatalf("GET /v1/nodes: %d %v", code, out)
		}
		m := map[string]map[string]any{}
		list, _ := out["nodes"].([]any)
		for _, x := range list {
			n := x.(map[string]any)
			m[n["node_id"].(string)] = n
		}
		return m
	}

	// An agent from before D38: no protocol, no version. Protocol 1; version "".
	old, code, out := register("old-agent", nil)
	if code != 200 {
		t.Fatalf("Register without protocol: %d %v; want 200 (an agent from before D38 speaks protocol 1)", code, out)
	}
	// An agent of this build.
	cur, code, out := register("current-agent", map[string]any{"protocol": 1, "agent_version": "v1.2.3-test"})
	if code != 200 {
		t.Fatalf("Register with protocol 1: %d %v", code, out)
	}
	// An agent speaking protocol 2.
	newer, code, out := register("newer-agent", map[string]any{"protocol": 2, "agent_version": "v2.0.0"})
	e1, _ := out["error"].(map[string]any)
	if code != http.StatusConflict || e1["code"] != "protocol_mismatch" || e1["kind"] != "conflict" || e1["retryable"] != false {
		t.Fatalf("Register with protocol 2: %d %v; want 409 conflict protocol_mismatch, not retryable", code, out)
	}
	if msg, _ := e1["message"].(string); !strings.Contains(msg, "protocol 2") || !strings.Contains(msg, "protocol 1") {
		t.Fatalf("protocol_mismatch message %q does not name both numbers", msg)
	}

	ns := nodes()
	if _, ok := ns[newer.String()]; ok {
		t.Fatalf("the refused node was registered: %v", ns[newer.String()])
	}
	if v, ok := ns[old.String()]["agent_version"]; !ok || v != "" {
		t.Fatalf("old agent's node: agent_version %v (present %v); want \"\"", v, ok)
	}
	if v := ns[cur.String()]["agent_version"]; v != "v1.2.3-test" {
		t.Fatalf("current agent's node: agent_version %v; want v1.2.3-test", v)
	}
	code, st := call("GET", "/v1/status", "api", nil)
	if code != 200 {
		t.Fatalf("GET /v1/status: %d %v", code, st)
	}
	found := false
	for _, x := range st["nodes"].([]any) {
		n := x.(map[string]any)
		if n["node_id"] == cur.String() {
			found = n["agent_version"] == "v1.2.3-test"
		}
	}
	if !found {
		t.Fatalf("/v1/status does not show the current agent's version: %v", st["nodes"])
	}
}
