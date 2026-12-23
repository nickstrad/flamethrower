// Story: on real Postgres, the snapshot and the status route report what happened to
// the jobs, and the reaper keeps job_events bounded without touching live jobs.
//
// What these tests prove: Snapshot's jobs by state, queue depth and age, live attempts,
// node use and node states follow submit, claim, complete and cancel; a repeated
// Complete counts once; GET /v1/status needs the API token and carries the same numbers;
// events of a job terminal longer than the retention (and of a dropped admission) are
// deleted, younger ones and those of unfinished jobs are kept, and an over-long history
// keeps its first and last events.
// How they probe: the real Service over the real pgstore in a schema of its own, the
// in-memory object store and a hand-moved clock. Skipped without FLAME_TEST_PG_URL.
// What they do not prove: behaviour under concurrency, the cost of the queries on a
// large database, or anything about the agent.
package control_test

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore"
)

type handClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *handClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *handClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type rig struct {
	t     *testing.T
	ctx   context.Context
	clock *handClock
	store *pgstore.Store
	obj   *objstore.Memory
	svc   *control.Service
	node  domain.NodeID
	ses   domain.SessionID
}

func newRig(t *testing.T, cfg control.Config) *rig {
	t.Helper()
	url := os.Getenv("FLAME_TEST_PG_URL")
	if url == "" {
		t.Skip("FLAME_TEST_PG_URL not set (make deps-up, make test-int)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	id := domain.NewJobID().String()
	st, err := pgstore.Open(ctx, pgstore.Config{URL: url, Schema: "status_" + id[len(id)-16:], MaxConns: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := st.DropSchema(context.Background()); err != nil {
			t.Error(err)
		}
	})
	r := &rig{t: t, ctx: ctx, clock: &handClock{t: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}, store: st,
		obj: objstore.NewMemory(""), node: domain.NewNodeID(), ses: domain.NewSessionID()}
	r.obj.SetBaseURL("http://objects.invalid") // grants are signed, never fetched
	r.svc = control.New(st, objstore.ForControl{S: r.obj}, r.clock, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	r.ok(r.svc.Start(ctx))

	blob := []byte("kernel and rootfs stand-in")
	d := domain.DigestOf(blob)
	r.ok(r.obj.Put(ctx, domain.BlobKey(d).String(), blob))
	_, err = r.svc.PutTag(ctx, domain.Manifest{Version: 1, Name: "img", Tag: "v1", InitContract: 1,
		Archs: map[string]domain.ArchImage{domain.ArchAMD64: {Kernel: d, Rootfs: d, BootArgs: "quiet"}}}, nil)
	r.ok(err)
	_, err = r.svc.Register(ctx, control.RegisterInput{NodeID: r.node, SessionID: r.ses, Name: "n1", Arch: domain.ArchAMD64,
		Capabilities: []string{domain.CapFirecracker}, FCVersion: "v1.19.0",
		Capacity: control.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192}})
	r.ok(err)
	return r
}

func (r *rig) ok(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) submit() domain.JobID {
	r.t.Helper()
	id := domain.NewJobID()
	_, err := r.svc.Submit(r.ctx, id, domain.JobRequest{Image: domain.ImageName{Name: "img", Tag: "v1"}, Command: []string{"true"}})
	r.ok(err)
	return id
}

// claimOne grants exactly the oldest pending job.
func (r *rig) claimOne() control.GrantAnswer {
	r.t.Helper()
	g, err := r.svc.Claim(r.ctx, r.ses, domain.NewClaimID(), control.Capacity{VCPUs: 1, MemMiB: 4096, DiskMiB: 8192})
	r.ok(err)
	if len(g) != 1 {
		r.t.Fatalf("%d grants", len(g))
	}
	return g[0]
}

func (r *rig) complete(g control.GrantAnswer, state domain.AttemptState, reason string) {
	r.t.Helper()
	o := domain.Outcome{Version: 1, JobID: g.Spec.JobID, AttemptID: g.AttemptID, NodeID: r.node, SessionID: r.ses,
		State: state, Reason: reason, CommandStarted: true, StartedAt: r.clock.Now(), EndedAt: r.clock.Now()}
	if state == domain.AttemptSucceeded {
		out := []byte("output")
		d, zero := domain.DigestOf(out), int32(0)
		o.OutputDigest, o.OutputLen, o.ExitCode = &d, int64(len(out)), &zero
		r.ok(r.obj.Put(r.ctx, domain.OutputKey(g.Spec.JobID, g.AttemptID).String(), out))
	}
	r.ok(r.obj.Put(r.ctx, domain.OutcomeKey(g.Spec.JobID, g.AttemptID).String(), domain.Encode(o)))
	for range 2 { // Complete is idempotent
		_, err := r.svc.Complete(r.ctx, g.AttemptID)
		r.ok(err)
	}
}

func (r *rig) events(id domain.JobID) []control.Event {
	r.t.Helper()
	es, err := r.svc.Events(r.ctx, id)
	r.ok(err)
	return es
}

func (r *rig) snapshot() control.Snapshot {
	r.t.Helper()
	s, err := r.svc.Snapshot(r.ctx)
	r.ok(err)
	return s
}

func TestSnapshotStatusAndRetention(t *testing.T) {
	r := newRig(t, control.DefaultConfig())
	a := r.submit()
	r.clock.add(time.Second)
	b := r.submit()
	r.clock.add(time.Second)
	c := r.submit()
	r.clock.add(time.Second)
	g := r.claimOne()
	r.clock.add(2 * time.Second)

	s := r.snapshot()
	if s.QueueDepth != 2 || s.QueueAge != 4*time.Second { // b was accepted 4 s ago
		t.Fatalf("queue: depth %d age %v", s.QueueDepth, s.QueueAge)
	}
	if s.Jobs[domain.JobPending] != 2 || s.Jobs[domain.JobRunning] != 1 || s.Jobs[domain.JobSucceeded] != 0 {
		t.Fatalf("jobs: %v", s.Jobs)
	}
	if s.Running != 1 || len(s.Attempts) != 1 || s.Attempts[0].JobID != a || s.Attempts[0].AttemptID != g.AttemptID {
		t.Fatalf("running: %d %+v", s.Running, s.Attempts)
	}
	need := control.Capacity{VCPUs: 1, MemMiB: 256, DiskMiB: 208}
	if len(s.Usage) != 1 || s.Usage[0].NodeID != r.node || s.Usage[0].Used != need {
		t.Fatalf("usage: %+v", s.Usage)
	}
	if s.NodeStates()[control.NodeActive] != 1 || s.Nodes[control.NodeClass{State: control.NodeActive, Arch: domain.ArchAMD64}] != 1 {
		t.Fatalf("nodes: %v", s.Nodes)
	}

	srv := httptest.NewServer(httpapi.NewServer(r.svc, httpapi.ServerConfig{APIToken: "tok"}, slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer srv.Close()
	if _, err := httpapi.NewClient(srv.URL, "wrong").Status(r.ctx); err == nil {
		t.Fatal("status without the API token")
	}
	st, err := httpapi.NewClient(srv.URL, "tok").Status(r.ctx)
	r.ok(err)
	if st.QueueDepth != 2 || st.QueueAgeMS != 4000 || st.Running != 1 || len(st.Attempts) != 1 || st.Attempts[0].AgeMS != 2000 {
		t.Fatalf("status: %+v", st)
	}
	if len(st.Nodes) != 1 || st.Nodes[0].Name != "n1" || st.Nodes[0].Attempts != 1 || st.Nodes[0].Used.MemMiB != 256 {
		t.Fatalf("status nodes: %+v", st.Nodes)
	}

	r.complete(g, domain.AttemptFailed, domain.ReasonExitNonzero) // a returns to the queue
	r.complete(r.claimOne(), domain.AttemptFailed, "made-up-by-the-agent")
	r.complete(r.claimOne(), domain.AttemptSucceeded, domain.ReasonOK)
	_, err = r.svc.Cancel(r.ctx, b)
	r.ok(err)
	dropped := domain.NewJobID() // an admission whose spec never landed
	_, err = r.store.AdmitIntent(r.ctx, control.JobRow{JobID: dropped, RequestSHA256: domain.DigestOf(nil).Hex(), AcceptedAt: r.clock.Now(),
		Spec: []byte("{}"), Archs: []string{}, Requires: []string{}}, r.clock.Now().Add(time.Minute), r.clock.Now())
	r.ok(err)
	r.ok(r.store.DropAdmitting(r.ctx, dropped, r.clock.Now()))

	r.ok(r.svc.ReaperTick(r.ctx))
	s = r.snapshot()
	want := map[string]uint64{domain.ReasonOK: 1, domain.ReasonExitNonzero: 1, "other": 1}
	for k, n := range s.Completions {
		if n != want[k] {
			t.Fatalf("completions[%s] = %d, want %d (%v)", k, n, want[k], s.Completions)
		}
	}
	if s.ReaperTicks != 1 || s.ReaperErrors != 0 {
		t.Fatalf("reaper: %d ticks, %d errors", s.ReaperTicks, s.ReaperErrors)
	}
	if s.Jobs[domain.JobSucceeded] != 1 || s.Jobs[domain.JobCancelled] != 1 || s.QueueDepth != 1 || s.Running != 0 {
		t.Fatalf("after: %v depth %d running %d", s.Jobs, s.QueueDepth, s.Running)
	}

	// Retention: nothing goes before the age, only finished histories after it.
	kept := len(r.events(c))
	r.clock.add(6 * 24 * time.Hour)
	r.ok(r.svc.ReaperTick(r.ctx))
	for _, id := range []domain.JobID{a, b, dropped} {
		if len(r.events(id)) == 0 {
			t.Fatalf("events of %s pruned before the retention passed", id)
		}
	}
	r.clock.add(2 * 24 * time.Hour)
	r.ok(r.svc.ReaperTick(r.ctx))
	for _, id := range []domain.JobID{a, b, dropped} {
		if es := r.events(id); len(es) != 0 {
			t.Fatalf("events of %s not pruned: %+v", id, es)
		}
	}
	if got := len(r.events(c)); got != kept || got == 0 {
		t.Fatalf("unfinished job's events: %d, want %d", got, kept)
	}
}

func TestEventsPerJobCap(t *testing.T) {
	cfg := control.DefaultConfig()
	cfg.EventsKeep = 3
	r := newRig(t, cfg)
	id := r.submit()
	for range 5 {
		g := r.claimOne()
		r.ok(r.svc.Release(r.ctx, r.ses, g.AttemptID))
	}
	before := r.events(id)
	if len(before) <= 6 {
		t.Fatalf("only %d events to cap", len(before))
	}
	r.ok(r.svc.ReaperTick(r.ctx))
	after := r.events(id)
	want := append(append([]control.Event(nil), before[:3]...), before[len(before)-3:]...)
	if len(after) != len(want) {
		t.Fatalf("%d events left, want %d", len(after), len(want))
	}
	for i := range want {
		if after[i] != want[i] {
			t.Fatalf("event %d: %+v, want %+v", i, after[i], want[i])
		}
	}
}
