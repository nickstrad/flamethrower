// Story: three questions the operator-visible contract left open, each answered by a
// ruling of 2026-12-25 (PLAN.md section 13.1), each first seen failing on the code before
// the ruling was built.
//
// What these tests prove: a drain of a LOST node is remembered, so the node starts
// DRAINING when it registers again, is granted nothing, and leaves (D27; I6: no grant to
// a node that is not ACTIVE); a Release that arrives after the lease expired is not a
// release: the attempt is LOST and charged exactly once, whichever of the release and the
// reaper comes first, and a success it had already uploaded still wins (D28; I1, I3, I7:
// an expired lease is never treated as live); a missing or wrong token is 401 with kind
// "auth" on a CLI route and on an agent route (D31).
// How they probe: one call at a time on the real Service, real Postgres and the in-memory
// store with the injected clock; the drain and the tokens go through the real HTTP server
// with plain requests, so this file compiles against the code from before the rulings
// (the witness runs are kept with the chunk's report).
// What they do not prove: the general case (TestModelControlPlane models D27 and D28),
// what the CLI prints (internal/cli), every route's token check (internal/httpapi), or
// the agent's side of a drain (internal/agentprop).
// Skips unless FLAME_TEST_PG_URL is set.
package control_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

// rawCall sends one request with an optional bearer token and returns the status and the
// decoded JSON body.
func rawCall(t *testing.T, method, url, token, body string) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("%s %s: status %d, body is not JSON: %v", method, url, resp.StatusCode, err)
	}
	return resp.StatusCode, out
}

func nodeState(t *testing.T, ctx context.Context, e *env, id domain.NodeID) control.NodeState {
	t.Helper()
	nodes, err := e.pg.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes: %v", err)
	}
	for _, n := range nodes {
		if n.NodeID == id {
			return n.State
		}
	}
	t.Fatalf("node %s is not listed", id)
	return ""
}

// Witness for D27. Before the ruling the drain answered 200, changed nothing, and the
// node came back ACTIVE and kept claiming.
func TestDrainOfLostNodeIsRemembered_D27(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnvWith(t, pgURL, memoryBackend, func(c *control.Config) { c.Limits.SessionTTL = 10 * time.Second })
	srv := httptest.NewServer(httpapi.NewServer(e.svc, httpapi.ServerConfig{}, quietLog()))
	defer srv.Close()

	n := e.register(t, ctx)
	e.clock.Advance(e.cfg.Limits.SessionTTL)
	if err := e.svc.ReaperTick(ctx); err != nil {
		t.Fatalf("ReaperTick: %v", err)
	}
	if st := nodeState(t, ctx, e, n.id); st != control.NodeLost {
		t.Fatalf("node is %s after the session TTL; want LOST", st)
	}
	status, reply := rawCall(t, "POST", srv.URL+"/v1/nodes/"+n.id.String()+"/drain", "", "")
	if status != http.StatusOK {
		t.Fatalf("drain of a LOST node: status %d %v; want 200", status, reply)
	}
	if st := nodeState(t, ctx, e, n.id); st != control.NodeLost {
		t.Fatalf("node is %s after the drain; a drain does not bring a LOST node back", st)
	}
	// A job waits, so a node that comes back ACTIVE would be granted it.
	job := domain.NewJobID()
	if _, err := e.svc.Submit(ctx, job, request(0, 3)); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	// The node returns: it must leave, not work.
	back := node{id: n.id, sid: domain.NewSessionID()}
	ans, err := e.svc.Register(ctx, registerInput(back))
	if err != nil {
		t.Fatalf("Register of the returning node: %v", err)
	}
	if ans.Node.State != control.NodeDraining {
		t.Errorf("the returning node registered %s; want DRAINING: the operator asked it to leave while it was LOST (D27)", ans.Node.State)
	}
	gs, err := e.svc.Claim(ctx, back.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(gs) != 0 {
		t.Errorf("Claim by the returning node: %d grants, %v; want none (I6)", len(gs), err)
	}
	hb, err := e.svc.Heartbeat(ctx, control.HeartbeatReq{SessionID: back.sid, Seq: 1})
	if err != nil || !hb.Draining || hb.DrainIn <= 0 {
		t.Errorf("first heartbeat of the returning node: %+v, %v; want draining with time left", hb, err)
	}
	if got, want := reply["state"], "LOST"; got != want {
		t.Errorf("drain reply state = %v; want %q, the state the node was found in (reply %v)", got, want, reply)
	}
	if got := reply["drain_pending"]; got != true {
		t.Errorf("drain reply drain_pending = %v; want true (reply %v)", got, reply)
	}
	if t.Failed() {
		return
	}
	// The agent drains and deregisters; the mark is spent, so a later start is ACTIVE.
	if err := e.svc.Deregister(ctx, back.sid); err != nil {
		t.Fatalf("Deregister: %v", err)
	}
	if st := nodeState(t, ctx, e, n.id); st != control.NodeLeft {
		t.Fatalf("node is %s after deregistering; want LEFT", st)
	}
	again := node{id: n.id, sid: domain.NewSessionID()}
	if ans, err = e.svc.Register(ctx, registerInput(again)); err != nil || ans.Node.State != control.NodeActive {
		t.Fatalf("Register after the drain finished: %s, %v; want ACTIVE (the drain is not repeated)", ans.Node.State, err)
	}
}

// Witness for D28. Before the ruling a Release that beat the reaper to an expired lease
// made the attempt ABANDONED and uncharged; the same history with the reaper first was
// LOST and charged.
func TestReleaseAfterLeaseExpiryIsALoss_D28(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	for _, order := range []string{"release first", "reaper first"} {
		t.Run(order, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			e := newEnv(t, pgURL, memoryBackend)
			job := domain.NewJobID()
			if _, err := e.svc.Submit(ctx, job, request(0, 3)); err != nil {
				t.Fatalf("Submit: %v", err)
			}
			n := e.register(t, ctx)
			gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
			if err != nil || len(gs) != 1 {
				t.Fatalf("Claim: %d grants, %v", len(gs), err)
			}
			a := gs[0].AttemptID
			e.clock.Advance(e.cfg.Limits.Lease) // exactly at expiry: the lease is no longer live
			check := func(when string) {
				t.Helper()
				att, err := e.pg.GetAttempt(ctx, a)
				if err != nil || att.State != domain.AttemptLost || !att.Settled {
					t.Fatalf("%s: attempt is %s settled %v (%v); want LOST and settled: the lease had expired (D28)", when, att.State, att.Settled, err)
				}
				row, err := e.pg.GetJob(ctx, job)
				if err != nil || row.Charged != 1 || row.State != domain.JobPending {
					t.Fatalf("%s: job is %s charged %d (%v); want PENDING charged exactly once (D10, I3)", when, row.State, row.Charged, err)
				}
			}
			release := func() {
				t.Helper()
				if err := e.svc.Release(ctx, n.sid, a); err != nil {
					t.Fatalf("Release: %v; the reply stays idempotent", err)
				}
			}
			reap := func() {
				t.Helper()
				if err := e.svc.ReaperTick(ctx); err != nil {
					t.Fatalf("ReaperTick: %v", err)
				}
			}
			if order == "release first" {
				release()
				check("after the release, before any reaper tick")
				reap()
				check("after the reaper tick that followed")
			} else {
				reap()
				check("after the reaper tick")
				release()
				check("after the release that followed")
			}
			release()
			reap()
			check("after a repeated release and tick")
		})
	}
}

// D28, the other half of the loss path: the outcome is checked in the same call, so a
// success the agent had uploaded before its lease ran out wins (D11) instead of being
// thrown away as ABANDONED.
func TestReleaseAfterLeaseExpiryChecksTheOutcome_D28(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	job := domain.NewJobID()
	if _, err := e.svc.Submit(ctx, job, request(0, 3)); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	n := e.register(t, ctx)
	gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(gs) != 1 {
		t.Fatalf("Claim: %d grants, %v", len(gs), err)
	}
	a := gs[0].AttemptID
	e.writeOutcome(t, ctx, job, a, n, true)
	e.clock.Advance(e.cfg.Limits.Lease + time.Second)
	if err := e.svc.Release(ctx, n.sid, a); err != nil {
		t.Fatalf("Release: %v", err)
	}
	row, err := e.pg.GetJob(ctx, job)
	if err != nil || row.State != domain.JobSucceeded || row.Charged != 0 || row.Winner != a.String() {
		t.Fatalf("job is %s charged %d winner %q (%v); want SUCCEEDED by the released attempt, uncharged", row.State, row.Charged, row.Winner, err)
	}
}

// D28's boundary: a lease is live strictly before lease_expires_at, the same comparison
// renewal and the reaper use (I7).
func TestReleaseOneMillisecondBeforeExpiryAbandons_D28(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	job := domain.NewJobID()
	if _, err := e.svc.Submit(ctx, job, request(0, 3)); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	n := e.register(t, ctx)
	gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(gs) != 1 {
		t.Fatalf("Claim: %d grants, %v", len(gs), err)
	}
	a := gs[0].AttemptID
	e.clock.Advance(e.cfg.Limits.Lease - time.Millisecond)
	if err := e.svc.Release(ctx, n.sid, a); err != nil {
		t.Fatalf("Release: %v", err)
	}
	att, err := e.pg.GetAttempt(ctx, a)
	if err != nil || att.State != domain.AttemptAbandoned {
		t.Fatalf("attempt is %s (%v); want ABANDONED: the lease was live", att.State, err)
	}
	row, err := e.pg.GetJob(ctx, job)
	if err != nil || row.Charged != 0 || row.State != domain.JobPending {
		t.Fatalf("job is %s charged %d (%v); want PENDING, uncharged (D10)", row.State, row.Charged, err)
	}
}

// Witness for D31. Before the ruling a bad token was 401 with kind "validation", which a
// script could not tell from a bad request.
func TestBadTokenIsKindAuth_D31(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	e := newEnv(t, pgURL, memoryBackend)
	srv := httptest.NewServer(httpapi.NewServer(e.svc, httpapi.ServerConfig{APIToken: "api-secret", JoinToken: "join-secret"}, quietLog()))
	defer srv.Close()
	sid := domain.NewSessionID().String()
	for _, c := range []struct{ name, method, path, token, body string }{
		{"CLI route, no token", "GET", "/v1/jobs", "", ""},
		{"CLI route, wrong token", "GET", "/v1/nodes", "nope", ""},
		{"CLI route, the join token", "GET", "/v1/status", "join-secret", ""},
		{"agent route, no token", "POST", "/v1/sessions/" + sid + "/heartbeats", "", `{"seq":1}`},
		{"agent route, the API token", "DELETE", "/v1/sessions/" + sid, "api-secret", ""},
	} {
		status, body := rawCall(t, c.method, srv.URL+c.path, c.token, c.body)
		errBody, _ := body["error"].(map[string]any)
		if status != http.StatusUnauthorized || errBody["kind"] != "auth" || errBody["code"] != "unauthorized" || errBody["retryable"] != false {
			t.Errorf("%s: status %d, error %v; want 401 with kind \"auth\", code \"unauthorized\", retryable false (D31)", c.name, status, errBody)
		}
	}
	if status, _ := rawCall(t, "GET", srv.URL+"/v1/jobs", "api-secret", ""); status != http.StatusOK {
		t.Errorf("the right token: status %d; want 200", status)
	}
}
