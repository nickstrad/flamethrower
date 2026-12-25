// Story: a cancel meets a late success while flamed dies at the result write, and a CLI
// whose first cancel reply was lost resends it.
//
// What these tests prove (I4, I8, I12; PLAN.md slice 4, "cancel against late success …
// with flamed killed on both sides of the result write"; section 2.3, Decide and late
// success): with the real flamed and flame binaries as processes on the compose Postgres
// and SeaweedFS, and a fake agent speaking the agent HTTP API:
//
//   - TestCancelCrashAtResultWrite: a running job whose attempt has already uploaded a
//     successful output.tar and outcome.json, Complete not yet answered. The first
//     proposal to reach flamed (the CLI's cancel, or the agent's Complete) is the one
//     whose Decide is killed by FLAME_CRASH_AT, once at decide.after_intent (decision in
//     Postgres, no result.json) and once at decide.after_result (result.json written,
//     row still FINALIZING); flamed exits 86 and the crash state is checked in the store.
//     flamed is restarted unarmed; the agent resends Complete until answered (in one
//     variant its first try lands while flamed is down), and the one CLI cancel process,
//     which met flamed down, resends by itself until the restarted flamed answers it
//     (N6, PLAN.md section 13.1); the user's later cancel is answered the same.
//     Then: exactly one result.json, whose bytes equal the row's decision and never
//     change; one decision event and one terminal transition in job_events; every answer
//     that carries a result (the CLI's printed --json result, Complete's) is the
//     published result byte for byte; the agent is told to stop; `flame debug audit`
//     passes; and the whole projection (result fields, the job row's counters, the
//     attempt rows, the job_events sequence) equals that of an uncrashed baseline run of
//     the same scenario, whose own counters are checked against hand-derived values.
//   - TestCancelCLIReplayAgainstLateSuccess (Sol's cancel_cli, ported): an old attempt
//     is LOST (its node took over its own identity) or ABANDONED (released), a
//     replacement is granted, and then the old attempt's success lands; the CLI's cancel
//     and the old attempt's Complete arrive cancel-first, success-first or at once, and a
//     proxy drops the reply to the first cancel after flamed answered it. The CLI
//     resends it by itself (N6) and prints the immutable published decision, as does a
//     second cancel; a LOST attempt's success wins when
//     it comes first, an ABANDONED one never; the replacement is told to stop; Complete
//     replays answer the same result.
//
// How they probe: one fresh schema and bucket prefix per run (internal/clustertest);
// waits are polls with deadlines; flamed is killed only by its own crash point and
// stopped only through its recorded process handle.
// What they do not prove: the real agent's Complete loop (the fake one resends the same
// way), crashes at the other crash points, or a race inside one flamed between two
// proposals (internal/control's decide family does that); in the "race" order either
// proposal may win, and the test checks only what holds for both.
package clustertest_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/clustertest"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
)

var (
	binOnce sync.Once
	binDir  string
	bins    clustertest.Binaries
	binErr  error
)

func TestMain(m *testing.M) {
	if v := os.Getenv(hogEnv); v != "" {
		hog(v) // this binary as the left-down case's stand-in VMM (leftdown_int_test.go)
		return
	}
	code := m.Run()
	if binDir != "" {
		os.RemoveAll(binDir)
	}
	os.Exit(code)
}

// binaries builds flamed and flame once for the package's tests.
func binaries(t *testing.T) clustertest.Binaries {
	t.Helper()
	binOnce.Do(func() {
		binDir, binErr = os.MkdirTemp("", "flamethrower-clustertest-bin-")
		if binErr == nil {
			bins, binErr = clustertest.BuildDir(binDir, "flamed", "flame", "flame-agent")
		}
	})
	if binErr != nil {
		t.Fatalf("build: %v", binErr)
	}
	return bins
}

const (
	pointAfterIntent = "decide.after_intent"
	pointAfterResult = "decide.after_result"
)

func ctx30() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 30*time.Second)
}

// ---- observations ----

// projection is what a run leaves behind, with IDs and times replaced by ordinals, so a
// crashed run can be compared with its baseline.
type projection struct {
	Result   resultProj
	Row      rowProj
	Attempts []attemptProj
	Events   []eventProj
}

type resultProj struct {
	State, Reason                   string
	Winner                          int // attempt ordinal, 0 if none
	ExitCode, OutputDigest          string
	Charged, Executions, Dispatches int
}

type rowProj struct {
	State, Reason                   string
	Winner                          int
	ExitCode                        string
	Charged, Dispatched, Executions int
}

type attemptProj struct {
	Ordinal                                int
	State, Reason                          string
	StopRequested, CommandStarted, Settled bool
}

type eventProj struct {
	Actor, From, To, Reason string
	Attempt                 int
}

func i32(p *int32) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprint(*p)
}

// settled is the state of one job after a run, read from the store and the bucket, with
// the checks every run must pass whatever the scenario.
type settled struct {
	row       []byte // the row's decision
	published domain.Result
	proj      projection
}

// observe reads the job's final state and checks the commit rule for it: one
// result.json, equal to the row's decision byte for byte, the row terminal in the same
// state; one decision event and one terminal transition in job_events; the audit passes.
func observe(t *testing.T, c *clustertest.Cluster, job domain.JobID) settled {
	t.Helper()
	ctx, cancel := ctx30()
	defer cancel()
	st := c.Store()
	row, err := st.GetJob(ctx, job)
	if err != nil {
		t.Fatalf("GetJob: %v", err)
	}
	if !row.State.Terminal() {
		t.Fatalf("job is %s after repair, want terminal", row.State)
	}
	key := domain.ResultKey(job).String()
	rb, _, err := c.Objects().Get(ctx, key, domain.MaxResultBytes)
	if err != nil {
		t.Fatalf("read result.json: %v (a terminal row without its result is a lost result)", err)
	}
	if !bytes.Equal(rb, row.Decision) {
		t.Fatalf("result.json differs from the row's decision:\nbucket %s\nrow    %s", rb, row.Decision)
	}
	res, err := domain.DecodeResult(rb)
	if err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if res.State != row.State || res.JobID != job {
		t.Fatalf("result says %s for %s, row is %s", res.State, res.JobID, row.State)
	}
	items, _, err := c.Objects().List(ctx, path.Dir(key)+"/", "", 1000)
	if err != nil {
		t.Fatalf("list job prefix: %v", err)
	}
	nres := 0
	for _, it := range items {
		if path.Base(it.Key) == "result.json" {
			nres++
		}
	}
	if nres != 1 {
		t.Fatalf("%d result.json objects under %s, want 1", nres, path.Dir(key))
	}
	// One decision recorded, one terminal transition (no double settlement).
	q := fmt.Sprintf("SELECT count(*) FILTER (WHERE to_state = 'FINALIZING'), count(*) FILTER (WHERE from_state = 'FINALIZING') FROM job_events WHERE job_id = '%s'", job)
	if got := c.SQL(q); got != "1|1" {
		t.Fatalf("job_events: decisions|terminal transitions = %s, want 1|1", got)
	}
	if au := c.CLI(nil, "debug", "audit"); au.Code != 0 || !strings.Contains(au.Stdout, "AUDIT: PASS") {
		t.Fatalf("flame debug audit: %s", au)
	}

	atts, err := st.JobAttempts(ctx, job)
	if err != nil {
		t.Fatalf("JobAttempts: %v", err)
	}
	ord := map[string]int{}
	p := projection{}
	for _, a := range atts {
		ord[a.AttemptID.String()] = a.Ordinal
		p.Attempts = append(p.Attempts, attemptProj{Ordinal: a.Ordinal, State: string(a.State), Reason: a.Reason,
			StopRequested: a.StopRequested, CommandStarted: a.CommandStarted, Settled: a.Settled})
	}
	p.Result = resultProj{State: string(res.State), Reason: res.Reason, ExitCode: i32(res.ExitCode),
		Charged: res.ChargedAttempts, Executions: res.Executions, Dispatches: res.Dispatches, OutputDigest: "-"}
	if res.WinningAttempt != nil {
		p.Result.Winner = ord[res.WinningAttempt.String()]
	}
	if res.OutputDigest != nil {
		p.Result.OutputDigest = res.OutputDigest.String()
	}
	p.Row = rowProj{State: string(row.State), Reason: row.Reason, Winner: ord[row.Winner], ExitCode: i32(row.ExitCode),
		Charged: row.Charged, Dispatched: row.Dispatched, Executions: row.Executions}
	evs := c.SQL(fmt.Sprintf("SELECT actor, coalesce(from_state, ''), to_state, reason, coalesce(attempt_id, '') FROM job_events WHERE job_id = '%s' ORDER BY id", job))
	for _, line := range strings.Split(evs, "\n") {
		f := strings.Split(line, "|")
		if len(f) != 5 {
			t.Fatalf("job_events line %q", line)
		}
		p.Events = append(p.Events, eventProj{Actor: f[0], From: f[1], To: f[2], Reason: f[3], Attempt: ord[f[4]]})
	}
	return settled{row: row.Decision, published: res, proj: p}
}

// sameResult requires r to be the published result byte for byte.
func sameResult(t *testing.T, what string, r domain.Result, published []byte) {
	t.Helper()
	if got := domain.Encode(r); !bytes.Equal(got, published) {
		t.Fatalf("%s is not the published result:\ngot       %s\npublished %s", what, got, published)
	}
}

// backgroundCLI runs a CLI call in a goroutine; resentCLI collects it.
func backgroundCLI(run func() clustertest.Result) chan clustertest.Result {
	ch := make(chan clustertest.Result, 1)
	go func() { ch <- run() }()
	return ch
}

// resentCLI waits for a background `flame --json job cancel` that met flamed down: it
// must have resent (a "resending" line on stderr) and then printed a result.
func resentCLI(t *testing.T, ch chan clustertest.Result) domain.Result {
	t.Helper()
	select {
	case r := <-ch:
		if !strings.Contains(r.Stderr, "; resending") {
			t.Fatalf("the CLI's cancel was answered without resending, although flamed was down: %s", r)
		}
		return cliResult(t, r)
	case <-time.After(150 * time.Second):
		t.Fatalf("the CLI's cancel never returned")
	}
	return domain.Result{}
}

// cliResult decodes `flame --json job cancel` output.
func cliResult(t *testing.T, r clustertest.Result) domain.Result {
	t.Helper()
	if r.Code != 0 {
		t.Fatalf("flame job cancel: %s", r)
	}
	var res domain.Result
	if err := json.Unmarshal([]byte(r.Stdout), &res); err != nil {
		t.Fatalf("decode CLI result %q: %v", r.Stdout, err)
	}
	return res
}

func hasAttempt(ids []domain.AttemptID, a domain.AttemptID) bool {
	for _, x := range ids {
		if x == a {
			return true
		}
	}
	return false
}

// checkCrashState requires the store to be exactly where the crash point says flamed
// died: decision stored and the row FINALIZING; result.json absent (after_intent) or
// holding the decision's bytes (after_result).
func checkCrashState(t *testing.T, c *clustertest.Cluster, job domain.JobID, point string, want domain.JobState) {
	t.Helper()
	ctx, cancel := ctx30()
	defer cancel()
	row, err := c.Store().GetJob(ctx, job)
	if err != nil {
		t.Fatalf("GetJob after crash: %v", err)
	}
	if row.State != domain.JobFinalizing || row.Decision == nil {
		t.Fatalf("after the crash at %s the row is %s (decision %d bytes), want FINALIZING with a decision", point, row.State, len(row.Decision))
	}
	dec, err := domain.DecodeResult(row.Decision)
	if err != nil || dec.State != want {
		t.Fatalf("stored decision %s (%v), want %s", row.Decision, err, want)
	}
	rb, _, err := c.Objects().Get(ctx, domain.ResultKey(job).String(), domain.MaxResultBytes)
	switch point {
	case pointAfterIntent:
		if !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("after %s result.json must not exist yet: err %v, %d bytes", point, err, len(rb))
		}
	case pointAfterResult:
		if err != nil || !bytes.Equal(rb, row.Decision) {
			t.Fatalf("after %s result.json must hold the decision: err %v\nbucket %s\nrow    %s", point, err, rb, row.Decision)
		}
	}
}

// expectCrash waits for flamed to exit at point with the crash-point status.
func expectCrash(t *testing.T, p *clustertest.Proc, point string) {
	t.Helper()
	code, ok := p.WaitExit(20 * time.Second)
	if !ok {
		t.Fatalf("flamed armed with %s did not exit", point)
	}
	if code != clustertest.CrashExitCode || !strings.Contains(p.LogText(), "crashpoint: exiting at "+point) {
		t.Fatalf("flamed exited %d, want %d at %s; log:\n%s", code, clustertest.CrashExitCode, point, p.LogText())
	}
}

// ---- cancel against a late success, flamed killed at the result write ----

type crashCase struct {
	first string // "cancel" (the CLI's cancel reaches flamed first) or "complete" (the agent's)
	point string // crash point; "" is the uncrashed baseline
	// completeWhileDown: the agent's first Complete is sent while flamed is down, and
	// resent from a goroutine while flamed restarts (first == "cancel" only).
	completeWhileDown bool
}

func (cc crashCase) name() string {
	n := cc.first + "-first/"
	if cc.point == "" {
		return n + "baseline"
	}
	n += cc.point
	if cc.completeWhileDown {
		n += "/complete-while-down"
	}
	return n
}

var lateOutput = []byte("clustertest output: the late success\n")

func runCrashCase(t *testing.T, cc crashCase) settled {
	cfg := clustertest.Require(t)
	c := clustertest.New(t, cfg, binaries(t))
	fl := c.StartFlamed("flamed-1", cc.point)
	c.PublishImage("ct", "v1")
	job := c.Submit(httpapi.SubmitRequest{Image: "ct:v1", Command: []string{"/bin/sh", "-c", "echo late > /work/out/x"}, MaxAttempts: 2})
	n := c.NewNode("a")
	a := n.ClaimOne()
	if a.Job != job {
		t.Fatalf("granted job %s, want %s", a.Job, job)
	}
	n.MustHeartbeat(clustertest.Beat{Holding: []domain.AttemptID{a.ID}, Started: []domain.AttemptID{a.ID}})
	n.UploadSuccess(a, lateOutput)
	// The late success is durable; nothing has taken it into account yet.
	if got := c.SQL(fmt.Sprintf("SELECT j.state || ' ' || a.state FROM jobs j JOIN attempts a USING (job_id) WHERE a.attempt_id = '%s'", a.ID)); got != "RUNNING RUNNING" {
		t.Fatalf("before the race job and attempt are %q, want RUNNING RUNNING", got)
	}

	cancelCLI := func() clustertest.Result { return c.CLI(nil, "--json", "job", "cancel", job.String()) }
	var answers []struct {
		what string
		r    domain.Result
	}
	answer := func(what string, r domain.Result) {
		answers = append(answers, struct {
			what string
			r    domain.Result
		}{what, r})
	}
	var ca clustertest.CompleteAnswer
	want := domain.JobCancelled
	switch cc.first {
	case "cancel":
		if cc.point == "" {
			answer("first CLI cancel", cliResult(t, cancelCLI()))
			ca = n.CompleteUntilAnswered(a, 30*time.Second)
			break
		}
		// The CLI resends a cancel that met an infrastructure error, as submit does
		// (PLAN.md section 13.1, N6): the one CLI process outlives flamed's crash and is
		// answered by the restarted flamed.
		bgCLI := backgroundCLI(cancelCLI)
		expectCrash(t, fl, cc.point)
		checkCrashState(t, c, job, cc.point, domain.JobCancelled)
		var bg chan clustertest.CompleteAnswer
		if cc.completeWhileDown {
			if _, err := n.Complete(a); !errors.Is(err, domain.ErrInfrastructure) {
				t.Fatalf("Complete while flamed is down: err %v, want an infrastructure error", err)
			}
			bg = make(chan clustertest.CompleteAnswer, 1)
			go func() { bg <- n.CompleteUntilAnswered(a, 60*time.Second) }()
		}
		c.StartFlamed("flamed-2", "")
		if bg != nil {
			select {
			case ca = <-bg:
			case <-time.After(90 * time.Second):
				t.Fatalf("the resent Complete was never answered")
			}
		} else {
			ca = n.CompleteUntilAnswered(a, 30*time.Second)
		}
		answer("CLI cancel resent across the crash", resentCLI(t, bgCLI))
	case "complete":
		want = domain.JobSucceeded
		r, err := n.Complete(a)
		if cc.point == "" {
			if err != nil || r.Result == nil {
				t.Fatalf("Complete: %v (result %v)", err, r.Result)
			}
			ca = clustertest.CompleteAnswer{Resp: r, Tries: 1}
			answer("first CLI cancel", cliResult(t, cancelCLI()))
			break
		}
		if !errors.Is(err, domain.ErrInfrastructure) {
			t.Fatalf("Complete answered by a flamed that should have died at %s: %v %+v", cc.point, err, r)
		}
		expectCrash(t, fl, cc.point)
		checkCrashState(t, c, job, cc.point, domain.JobSucceeded)
		// A cancel sent while flamed is down is resent until the restarted flamed
		// answers it with the published decision (N6).
		bgCLI := backgroundCLI(cancelCLI)
		c.StartFlamed("flamed-2", "")
		ca = n.CompleteUntilAnswered(a, 30*time.Second)
		answer("CLI cancel sent while flamed was down", resentCLI(t, bgCLI))
	}
	if ca.Err != nil || ca.Resp.Result == nil {
		t.Fatalf("Complete: no definite answer with a result: %v (%+v)", ca.Err, ca.Resp)
	}
	answer("Complete", *ca.Resp.Result)
	answer("resent CLI cancel", cliResult(t, cancelCLI()))
	t.Logf("%s: Complete answered after %d tries (%d without an answer)", cc.name(), ca.Tries, ca.Failed)

	// The agent names the attempt once more: it is told to stop (a cancelled attempt has
	// a stop request; a winner is no longer live). If the job was cancelled, the agent
	// confirms the stop, as it does after killing the VM.
	hb := n.MustHeartbeat(clustertest.Beat{Holding: []domain.AttemptID{a.ID}})
	if !hasAttempt(hb.Stop, a.ID) {
		t.Fatalf("heartbeat reply does not tell the agent to stop %s: %v", a.ID, hb.Stop)
	}

	s := observe(t, c, job)
	if s.published.State != want {
		t.Fatalf("published %s, want %s", s.published.State, want)
	}
	if want == domain.JobCancelled {
		n.MustHeartbeat(clustertest.Beat{Stopped: []agent.StoppedAttempt{{AttemptID: a.ID, Reason: domain.ReasonStopped}}})
		s = observe(t, c, job)
	} else {
		ctx, cancel := ctx30()
		defer cancel()
		rr, err := c.APIClient().Result(ctx, job)
		if err != nil {
			t.Fatalf("result: %v", err)
		}
		if got := clustertest.Fetch(t, rr.Output); !bytes.Equal(got, lateOutput) {
			t.Fatalf("the winner's output is %q, want %q", got, lateOutput)
		}
	}
	for _, x := range answers {
		sameResult(t, x.what, x.r, s.row)
	}
	return s
}

// baselineWant holds the counters an uncrashed run must produce, derived by hand from
// PLAN.md sections 2.2-2.3 and the scenario:
//   - one grant (dispatches 1); its heartbeat named it started, so the command ran once
//     (executions 1; a winning Complete does not count it again); nothing was charged
//     (charged 0): neither a cancel nor a success charges.
//   - cancel first: CANCELLED/cancelled, no winner, no exit code; the attempt keeps
//     running with a stop request until the agent confirms the stop: CANCELLED.
//   - complete first: SUCCEEDED/succeeded, winner attempt 1, exit code 0, the output's
//     digest.
func baselineWant(first string) resultProj {
	if first == "cancel" {
		return resultProj{State: "CANCELLED", Reason: domain.ReasonCancelled, ExitCode: "-", OutputDigest: "-",
			Charged: 0, Executions: 1, Dispatches: 1}
	}
	return resultProj{State: "SUCCEEDED", Reason: domain.ReasonSucceeded, Winner: 1, ExitCode: "0",
		OutputDigest: domain.DigestOf(lateOutput).String(), Charged: 0, Executions: 1, Dispatches: 1}
}

func TestCancelCrashAtResultWrite(t *testing.T) {
	clustertest.Require(t)
	for _, first := range []string{"cancel", "complete"} {
		var base *settled
		t.Run(crashCase{first: first}.name(), func(t *testing.T) {
			s := runCrashCase(t, crashCase{first: first})
			if s.proj.Result != baselineWant(first) {
				t.Fatalf("baseline result %+v, want %+v", s.proj.Result, baselineWant(first))
			}
			r := s.proj.Row
			if r.Charged != 0 || r.Dispatched != 1 || r.Executions != 1 {
				t.Fatalf("baseline row counters %+v, want charged 0, dispatched 1, executions 1", r)
			}
			base = &s
		})
		for _, point := range []string{pointAfterIntent, pointAfterResult} {
			downs := []bool{false}
			if first == "cancel" {
				downs = append(downs, true)
			}
			for _, down := range downs {
				cc := crashCase{first: first, point: point, completeWhileDown: down}
				t.Run(cc.name(), func(t *testing.T) {
					if base == nil {
						t.Fatalf("no baseline: the uncrashed %s-first run failed", first)
					}
					s := runCrashCase(t, cc)
					if !equalJSON(s.proj, base.proj) {
						t.Fatalf("the crashed run settled differently from the uncrashed baseline:\ncrashed  %s\nbaseline %s",
							js(s.proj), js(base.proj))
					}
				})
			}
		}
	}
}

func js(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func equalJSON(a, b any) bool { return js(a) == js(b) }

// ---- the CLI replay race (Sol's cancel_cli) ----

func TestCancelCLIReplayAgainstLateSuccess(t *testing.T) {
	clustertest.Require(t)
	for _, abandoned := range []bool{false, true} {
		for _, order := range []string{"cancel-first", "success-first", "race"} {
			old := "lost"
			if abandoned {
				old = "abandoned"
			}
			t.Run(old+"/"+order, func(t *testing.T) { runReplayCase(t, abandoned, order) })
		}
	}
}

func runReplayCase(t *testing.T, abandoned bool, order string) {
	cfg := clustertest.Require(t)
	c := clustertest.New(t, cfg, binaries(t))
	c.StartFlamed("flamed", "")
	c.PublishImage("ct", "v1")
	job := c.Submit(httpapi.SubmitRequest{Image: "ct:v1", Command: []string{"/bin/sh", "-c", "echo fixture > /work/out/x"}, MaxAttempts: 3})
	n1 := c.NewNode("old")
	old := n1.ClaimOne()
	wantOld := "LOST"
	if abandoned {
		n1.Release(old)
		wantOld = "ABANDONED"
	} else {
		// The node's agent restarts and takes its identity over: the old session's attempt
		// goes through the loss path at once (LOST, no outcome yet, charged).
		n1.Takeover()
	}
	if got := c.SQL(fmt.Sprintf("SELECT state FROM attempts WHERE attempt_id = '%s'", old.ID)); got != wantOld {
		t.Fatalf("old attempt is %s, want %s", got, wantOld)
	}
	n2 := c.NewNode("new")
	repl := n2.ClaimOne()
	if repl.Job != job {
		t.Fatalf("replacement granted job %s, want %s", repl.Job, job)
	}
	// The old attempt's success lands now (the replacement's never does, so nothing but
	// the calls below can decide the job).
	n1.UploadSuccess(old, lateOutput)

	proxy := clustertest.NewDropProxy(t, c.URL)
	cancelPath := "/v1/jobs/" + job.String() + "/cancel"
	proxy.DropReplyOnce("POST", cancelPath)
	viaProxy := map[string]string{"FLAME_URL": proxy.URL}
	cancel := func() clustertest.Result { return c.CLI(viaProxy, "--json", "job", "cancel", job.String()) }
	type completed struct {
		r   agent.CompleteResp
		err error
	}
	complete := func() completed { r, err := n1.Complete(old); return completed{r, err} }
	var cx clustertest.Result
	var co completed
	switch order {
	case "cancel-first":
		cx = cancel()
		co = complete()
	case "success-first":
		co = complete()
		cx = cancel()
	case "race":
		// Both calls go through the proxy, which holds each until the other has arrived
		// and then forwards them together; either may win.
		n1.CP.Base = proxy.URL
		proxy.Gate(cancelPath, "/v1/attempts/"+old.ID.String()+"/complete")
		gate := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); <-gate; cx = cancel() }()
		go func() { defer wg.Done(); <-gate; co = complete() }()
		close(gate)
		wg.Wait()
		n1.CP.Base = c.URL
		if !proxy.GateOpened() {
			t.Fatalf("the race gate never opened: the cancel and the Complete did not both reach the proxy")
		}
	}
	dropped, upStatus, upBody := proxy.Dropped()
	if !dropped || upStatus != 200 {
		t.Fatalf("the first cancel did not reach flamed through the proxy: dropped %v, flamed status %d", dropped, upStatus)
	}
	// The CLI met a lost reply and resent the cancel itself (N6, PLAN.md section 13.1):
	// the one invocation succeeds and prints the published decision.
	if cx.Code != 0 || !strings.Contains(cx.Stderr, "; resending") {
		t.Fatalf("the CLI cancel whose first reply was dropped did not resend to an answer: %s", cx)
	}
	first := cliResult(t, cx)
	if co.err != nil {
		t.Fatalf("old attempt's Complete: %v", co.err)
	}
	// The user runs the cancel again; it must print the same published decision.
	replay := cliResult(t, cancel())

	s := observe(t, c, job)
	res := s.published
	sameResult(t, "the CLI cancel that resent after a lost reply", first, s.row)
	sameResult(t, "resent CLI cancel", replay, s.row)
	// What flamed answered to the cancel whose reply was dropped (the wire form is
	// compacted JSON, so it is compared decoded).
	var lost httpapi.CancelResponse
	if err := json.Unmarshal(upBody, &lost); err != nil {
		t.Fatalf("the dropped reply is not a cancel response: %v\n%s", err, upBody)
	}
	lostRes, err := domain.DecodeResult(lost.Result)
	if err != nil {
		t.Fatalf("the dropped reply's result: %v\n%s", err, upBody)
	}
	sameResult(t, "the dropped cancel reply", lostRes, s.row)
	switch {
	case abandoned:
		// An ABANDONED attempt can never win (section 2.3). When its Complete reaches an
		// undecided job, the success is refused (not recorded). After a decision the answer
		// is the published result, and Recorded is true whatever the attempt's state
		// (control.Complete: Decide found a decision), so it is not checked then.
		if res.State != domain.JobCancelled {
			t.Fatalf("abandoned %s: published %s, want CANCELLED", order, res.State)
		}
		if order == "success-first" && co.r.Recorded {
			t.Fatalf("abandoned success-first: an ABANDONED attempt's success was recorded on an undecided job")
		}
	case order == "cancel-first":
		if res.State != domain.JobCancelled {
			t.Fatalf("cancel first: published %s, want CANCELLED", res.State)
		}
	case order == "success-first":
		if res.State != domain.JobSucceeded {
			t.Fatalf("success first: published %s, want SUCCEEDED", res.State)
		}
	}
	if co.r.Result != nil {
		sameResult(t, "old attempt's Complete", *co.r.Result, s.row)
	} else if !abandoned {
		t.Fatalf("a LOST attempt's Complete got no result although the job was decided by then (order %s)", order)
	}
	// Hand-derived counters: two grants (dispatches 2); a LOST old attempt was charged
	// when its node took over, before its outcome existed (charged 1), an ABANDONED one
	// is never charged (0); no heartbeat ever named an attempt started, so the command
	// counts as run only if the old attempt's success won (its outcome says
	// command_started): executions 1 then, else 0.
	wantCharged, wantExec := 1, 0
	if abandoned {
		wantCharged = 0
	}
	if res.State == domain.JobSucceeded {
		wantExec = 1
		if res.WinningAttempt == nil || *res.WinningAttempt != old.ID {
			t.Fatalf("success won by %v, want the old attempt %s", res.WinningAttempt, old.ID)
		}
		ctx, cancelCtx := ctx30()
		defer cancelCtx()
		rr, err := c.APIClient().Result(ctx, job)
		if err != nil {
			t.Fatalf("result: %v", err)
		}
		if got := clustertest.Fetch(t, rr.Output); !bytes.Equal(got, lateOutput) {
			t.Fatalf("the winner's output is %q, want %q", got, lateOutput)
		}
	}
	if res.ChargedAttempts != wantCharged || res.Dispatches != 2 || res.Executions != wantExec {
		t.Fatalf("result counters charged %d dispatches %d executions %d, want %d 2 %d",
			res.ChargedAttempts, res.Dispatches, res.Executions, wantCharged, wantExec)
	}
	// The replacement is told to stop, whoever won.
	if got := c.SQL(fmt.Sprintf("SELECT state || ' ' || stop_requested FROM attempts WHERE attempt_id = '%s'", repl.ID)); got != "LEASED true" {
		t.Fatalf("replacement attempt is %q, want LEASED with a stop request", got)
	}
	hb := n2.MustHeartbeat(clustertest.Beat{Holding: []domain.AttemptID{repl.ID}})
	if !hasAttempt(hb.Stop, repl.ID) {
		t.Fatalf("the replacement was not told to stop: %v", hb.Stop)
	}
	// A replayed Complete answers the same result.
	co2 := complete()
	if co2.err != nil {
		t.Fatalf("replayed Complete: %v", co2.err)
	}
	if co2.r.Result != nil {
		sameResult(t, "replayed Complete", *co2.r.Result, s.row)
	}
	// The replacement's agent confirms the stop.
	n2.MustHeartbeat(clustertest.Beat{Stopped: []agent.StoppedAttempt{{AttemptID: repl.ID, Reason: domain.ReasonStopped}}})
	if got := c.SQL(fmt.Sprintf("SELECT state FROM attempts WHERE attempt_id = '%s'", repl.ID)); got != "CANCELLED" {
		t.Fatalf("replacement after its stop is %s, want CANCELLED", got)
	}
	final := observe(t, c, job)
	if !bytes.Equal(final.row, s.row) {
		t.Fatalf("the published result changed:\nbefore %s\nafter  %s", s.row, final.row)
	}
	t.Logf("%s/%s: published %s; first CLI exit %d (reply dropped); Complete recorded %v",
		map[bool]string{false: "lost", true: "abandoned"}[abandoned], order, res.State, cx.Code, co.r.Recorded)
}
