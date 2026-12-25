// Story: what an operator is told when they drain a node, and what they see when a
// cluster has more nodes, or a bucket more garbage, than one reply should carry.
//
// What these tests prove: the drain reply names the state the node was found in and
// whether the drain is pending, for every state, a repeat answers the same, an unknown
// node is 404 unknown_node, and evict drops a pending drain (D27, PLAN.md sections 2.4
// and 2.5); GET /v1/nodes pages by node ID exactly like the job list (default 100, at
// most 500, `next` only when a page is full) and the client's Nodes follows the pages to
// every node, each once; GET /v1/status lists at most 500 node rows, nodes with a session
// first, says `nodes_truncated`, and still counts every node; GET /v1/gc names at most
// 500 keys, says `truncated`, and its counts and bytes are of the whole plan (PLAN.md
// section 13.1, bounded lists). Both flags are also read off the wire as plain JSON, at
// exactly the bound (false, everything listed) and one above it (true), by the key each
// route is ruled to use.
// How they probe: the real Service on real Postgres and the in-memory store behind the
// real HTTP server and typed client.
// What they do not prove: what the CLI prints from these replies (internal/cli), or that
// offline GC deletes the whole plan (rebuild_int_test.go: `flamed gc` does not go through
// this route).
// Skips unless FLAME_TEST_PG_URL is set.
package control_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

// Pins: D27.
func TestDrainReplyByState_D27(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnvWith(t, pgURL, memoryBackend, func(c *control.Config) { c.Limits.SessionTTL = 10 * time.Second })
	srv := httptest.NewServer(httpapi.NewServer(e.svc, httpapi.ServerConfig{}, quietLog()))
	defer srv.Close()
	cl := httpapi.NewClient(srv.URL, "")
	drain := func(id domain.NodeID, wantState string, wantPending bool) {
		t.Helper()
		r, err := cl.Drain(ctx, id)
		if err != nil || r.NodeID != id.String() || r.State != wantState || r.DrainPending != wantPending {
			t.Fatalf("drain: %+v, %v; want found %s, pending %v", r, err, wantState, wantPending)
		}
	}
	n := e.register(t, ctx)
	drain(n.id, "ACTIVE", false)
	if st := nodeState(t, ctx, e, n.id); st != control.NodeDraining {
		t.Fatalf("node is %s after the drain; want DRAINING", st)
	}
	drain(n.id, "DRAINING", false) // idempotent: nothing to do
	if err := e.svc.Deregister(ctx, n.sid); err != nil {
		t.Fatalf("Deregister: %v", err)
	}
	drain(n.id, "LEFT", false)
	if st := nodeState(t, ctx, e, n.id); st != control.NodeLeft {
		t.Fatalf("node is %s after a drain of a LEFT node; want LEFT", st)
	}

	lost := e.register(t, ctx)
	e.clock.Advance(e.cfg.Limits.SessionTTL)
	if err := e.svc.ReaperTick(ctx); err != nil {
		t.Fatalf("ReaperTick: %v", err)
	}
	drain(lost.id, "LOST", true)
	drain(lost.id, "LOST", true) // a repeat: still pending, nothing else changes
	nodes, err := cl.Nodes(ctx)
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	for _, d := range nodes {
		if want := d.NodeID == lost.id.String(); d.DrainPending != want {
			t.Fatalf("node %s (%s) lists drain_pending %v; want %v", d.NodeID, d.State, d.DrainPending, want)
		}
	}
	// evict is the immediate override: the node is LEFT and the drain is dropped with it,
	// so a later start of that node is an ordinary one.
	if err := cl.Evict(ctx, lost.id); err != nil {
		t.Fatalf("Evict: %v", err)
	}
	drain(lost.id, "LEFT", false)
	back := node{id: lost.id, sid: domain.NewSessionID()}
	if ans, err := e.svc.Register(ctx, registerInput(back)); err != nil || ans.Node.State != control.NodeActive {
		t.Fatalf("Register after an evict: %s, %v; want ACTIVE (the evict dropped the drain)", ans.Node.State, err)
	}

	_, err = cl.Drain(ctx, domain.NewNodeID())
	var ae *httpapi.APIError
	if !errors.As(err, &ae) || ae.Status != http.StatusNotFound || ae.Body.Kind != "not_found" || ae.Body.Code != "unknown_node" {
		t.Fatalf("drain of an unknown node: %v; want 404 not_found unknown_node", err)
	}
}

// statusOnTheWire reads GET /v1/status as plain JSON, the way a script does, and checks
// the node rows and their flag by the keys of PLAN.md section 2.5: `nodes_truncated`,
// since status carries two bounded lists (live attempts and node rows) and a bare
// `truncated` would not say which was cut. The typed client would hide a key spelled
// differently on both sides.
func statusOnTheWire(t *testing.T, base string, wantRows int, wantTruncated bool) {
	t.Helper()
	code, body := rawCall(t, "GET", base+"/v1/status", "", "")
	rows, _ := body["nodes"].([]any)
	flag, isBool := body["nodes_truncated"].(bool)
	if code != http.StatusOK || len(rows) != wantRows || !isBool || flag != wantTruncated {
		t.Fatalf("GET /v1/status: status %d, %d node rows, nodes_truncated %v (present as a boolean: %v); want %d rows and %v",
			code, len(rows), body["nodes_truncated"], isBool, wantRows, wantTruncated)
	}
	if _, has := body["truncated"]; has {
		t.Fatalf("GET /v1/status carries a bare `truncated` key (%v); its flag for the node rows is `nodes_truncated`", body["truncated"])
	}
}

// gcOnTheWire reads GET /v1/gc as plain JSON and checks the number of keys named and
// the `truncated` flag by the keys of PLAN.md section 2.5.
func gcOnTheWire(t *testing.T, base string, wantListed int, wantTruncated bool) {
	t.Helper()
	code, body := rawCall(t, "GET", base+"/v1/gc", "", "")
	listed := 0
	for _, k := range []string{"losing_attempt_files", "old_epoch_attempt_files", "unreachable_blobs"} {
		keys, ok := body[k].([]any)
		if !ok {
			t.Fatalf("GET /v1/gc: %q is %v; want a list", k, body[k])
		}
		listed += len(keys)
	}
	flag, isBool := body["truncated"].(bool)
	if code != http.StatusOK || listed != wantListed || !isBool || flag != wantTruncated {
		t.Fatalf("GET /v1/gc: status %d, %d keys named, truncated %v (present as a boolean: %v); want %d keys and %v",
			code, listed, body["truncated"], isBool, wantListed, wantTruncated)
	}
	if _, has := body["nodes_truncated"]; has {
		t.Fatalf("GET /v1/gc carries `nodes_truncated`; its flag is `truncated`")
	}
}

// Pins: PLAN.md section 13.1 (bounded lists), section 2.5 (lists paginate).
func TestNodeListsAreBounded(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	srv := httptest.NewServer(httpapi.NewServer(e.svc, httpapi.ServerConfig{}, quietLog()))
	defer srv.Close()
	cl := httpapi.NewClient(srv.URL, "")

	const total = control.MaxListed + 5
	all := map[string]node{}
	var some []node
	for i := range total {
		n := node{id: domain.NewNodeID(), sid: domain.NewSessionID()}
		in := registerInput(n)
		in.Name = fmt.Sprintf("n-%04d", i)
		if _, err := e.svc.Register(ctx, in); err != nil {
			t.Fatalf("Register %d: %v", i, err)
		}
		all[n.id.String()] = n
		if i < 3 {
			some = append(some, n)
		}
		if i == control.MaxListed-1 {
			// Exactly the bound: every node is listed and the wire says so.
			statusOnTheWire(t, srv.URL, control.MaxListed, false)
		}
		if i == control.MaxListed {
			// One above the bound.
			statusOnTheWire(t, srv.URL, control.MaxListed, true)
		}
		if i == 2 {
			// Few nodes: everything is listed and nothing says truncated.
			st, err := cl.Status(ctx)
			if err != nil || len(st.Nodes) != 3 || st.NodesTruncated {
				t.Fatalf("status with 3 nodes: %d rows, truncated %v, %v", len(st.Nodes), st.NodesTruncated, err)
			}
			pg, err := cl.NodesPage(ctx, "", 0)
			if err != nil || len(pg.Nodes) != 3 || pg.Next != "" {
				t.Fatalf("nodes with 3 nodes: %d rows, next %q, %v", len(pg.Nodes), pg.Next, err)
			}
		}
	}

	// /v1/nodes: the default page is 100, a limit above 500 falls back to it, and
	// following `next` reaches every node exactly once, in ID order.
	first, err := cl.NodesPage(ctx, "", 0)
	if err != nil || len(first.Nodes) != 100 || first.Next != first.Nodes[99].NodeID {
		t.Fatalf("default page: %d nodes, next %q, %v; want 100 and the last ID", len(first.Nodes), first.Next, err)
	}
	if over, err := cl.NodesPage(ctx, "", 5000); err != nil || len(over.Nodes) != 100 {
		t.Fatalf("limit 5000: %d nodes, %v; want the default 100", len(over.Nodes), err)
	}
	seen := map[string]bool{}
	after, pages := "", 0
	for {
		pg, err := cl.NodesPage(ctx, after, 200)
		if err != nil {
			t.Fatalf("page after %q: %v", after, err)
		}
		pages++
		for _, d := range pg.Nodes {
			if _, ok := all[d.NodeID]; !ok || seen[d.NodeID] || d.NodeID <= after {
				t.Fatalf("page %d lists %s (known %v, seen before %v) after %q", pages, d.NodeID, ok, seen[d.NodeID], after)
			}
			seen[d.NodeID] = true
			after = d.NodeID
		}
		if pg.Next == "" {
			break
		}
		if pg.Next != after || len(pg.Nodes) != 200 {
			t.Fatalf("page %d: next %q with %d nodes; next is the last ID of a full page", pages, pg.Next, len(pg.Nodes))
		}
	}
	if len(seen) != total || pages != 3 {
		t.Fatalf("paging reached %d of %d nodes in %d pages; want all in 3", len(seen), total, pages)
	}
	if got, err := cl.Nodes(ctx); err != nil || len(got) != total {
		t.Fatalf("Client.Nodes: %d nodes, %v; want %d", len(got), err, total)
	}

	// /v1/status: 500 rows, flagged, every node still counted.
	st, err := cl.Status(ctx)
	if err != nil || len(st.Nodes) != control.MaxListed || !st.NodesTruncated || st.NodeStates["ACTIVE"] != total {
		t.Fatalf("status: %d rows, truncated %v, %d ACTIVE, %v; want %d rows, truncated, %d counted", len(st.Nodes),
			st.NodesTruncated, st.NodeStates["ACTIVE"], err, control.MaxListed, total)
	}
	// Nodes with a session come first: with ten gone, every node still working is listed.
	gone := map[string]bool{}
	for id, n := range all {
		if len(gone) == 10 {
			break
		}
		if n.id == some[0].id {
			continue
		}
		if err := e.svc.Evict(ctx, n.id); err != nil {
			t.Fatalf("Evict: %v", err)
		}
		gone[id] = true
	}
	st, err = cl.Status(ctx)
	if err != nil || len(st.Nodes) != control.MaxListed || !st.NodesTruncated {
		t.Fatalf("status after evicting 10: %d rows, truncated %v, %v", len(st.Nodes), st.NodesTruncated, err)
	}
	withSession := 0
	for i, d := range st.Nodes {
		if d.SessionID != "" {
			withSession++
			if i >= total-10 {
				t.Fatalf("row %d has a session; the %d nodes with one come first", i, total-10)
			}
		}
	}
	if withSession != total-10 || st.NodeStates["ACTIVE"] != total-10 || st.NodeStates["LEFT"] != 10 {
		t.Fatalf("status lists %d nodes with a session, counts %v; want all %d of them listed and LEFT 10", withSession, st.NodeStates, total-10)
	}
}

// Pins: PLAN.md section 13.1 (the listing of GET /v1/gc stops at 500).
func TestGCReportIsBounded(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	srv := httptest.NewServer(httpapi.NewServer(e.svc, httpapi.ServerConfig{}, quietLog()))
	defer srv.Close()
	cl := httpapi.NewClient(srv.URL, "")
	before, err := cl.GC(ctx)
	if err != nil || before.Truncated || before.BlobCount != len(before.Blobs) {
		t.Fatalf("report before: %+v, %v; want everything listed", before, err)
	}
	named := before.LosingCount + before.OldCount + before.BlobCount
	if named >= control.MaxListed {
		t.Fatalf("the fresh store already has %d deletable keys; the test needs room below the bound", named)
	}
	const extra = control.MaxListed + 7
	var bytes int64
	for i := range extra {
		// On the wire, at the bound and one above it.
		if named+i == control.MaxListed {
			gcOnTheWire(t, srv.URL, control.MaxListed, false)
		}
		if named+i == control.MaxListed+1 {
			gcOnTheWire(t, srv.URL, control.MaxListed, true)
		}
		body := []byte(fmt.Sprintf("an unreachable blob %d", i))
		if err := e.raw.CreateIfAbsent(ctx, domain.BlobKey(domain.DigestOf(body)).String(), body); err != nil {
			t.Fatalf("write blob: %v", err)
		}
		bytes += int64(len(body))
	}
	r, err := cl.GC(ctx)
	if err != nil {
		t.Fatalf("GC: %v", err)
	}
	listed := len(r.LosingAttempts) + len(r.OldAttempts) + len(r.Blobs)
	if listed != control.MaxListed || !r.Truncated {
		t.Fatalf("report lists %d keys, truncated %v; want %d and truncated", listed, r.Truncated, control.MaxListed)
	}
	if r.BlobCount != before.BlobCount+extra || r.Bytes != before.Bytes+bytes {
		t.Fatalf("report counts %d unreachable blobs, %d bytes; want %d and %d: the counts are of the whole plan",
			r.BlobCount, r.Bytes, before.BlobCount+extra, before.Bytes+bytes)
	}
	// The plan itself is not cut: offline GC deletes all of it.
	p, err := e.svc.PlanGC(ctx)
	if err != nil || len(p.Blobs) != r.BlobCount {
		t.Fatalf("PlanGC: %d blobs, %v; want %d", len(p.Blobs), err, r.BlobCount)
	}
}
