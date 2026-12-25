// Story: a script drives the flame CLI and trusts its exit codes and its words (N6, D41).
//
// What these tests prove, with the real flamed and flame binaries as processes on the
// compose Postgres and SeaweedFS and a fake agent speaking the agent HTTP API (the
// scripted node of internal/clustertest; nothing boots a VM):
//
//   - TestCLIExitCodesByJobState: a table over (job state, command) → exit code. job
//     wait, job result and job submit --wait exit 0 only for SUCCEEDED, 5 for FAILED, 3
//     for CANCELLED and 4 when the job is not terminal yet (a wait's --timeout or
//     --wait-timeout ran out, or a result or log asked of a running job); a failed job's
//     words name its final attempt, that attempt's reason and exit code, and never say
//     "exit=0" (edges 5, 9, 24; D41). GET /v1/jobs/{id}/result for a job that exists and
//     is not terminal is 409 not_terminal (kind conflict), and 404 for an unknown job
//     (edge 8). submit --wait waits past its own upload bound until the job is
//     terminal, and --wait-timeout bounds it (edge 10).
//   - TestCLIAttemptFilesAndStateFilter: job logs --attempt and job result --attempt
//     (an ordinal, a full ID from job history, or a prefix) reach a failed earlier
//     attempt's log, outcome and verified output, and a failed job's final attempt is
//     what job logs shows (edges 6, 25); job ls --state keeps only that state, paged
//     (edge 17).
//
// How they probe: one fresh schema and bucket prefix per test; the CLI is run as a
// process and its exit code, stdout and stderr are read; waits are polls with deadlines.
// What they do not prove: the codes on real VMs (agent_work/scripts/ux-walkthrough.sh
// exercises them on a real cluster), or the cancel resend (cancel_crash_int_test.go).
package clustertest_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/clustertest"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/guestio"
	"github.com/nickstrad/flamethrower/internal/httpapi"
)

// Exit codes the CLI promises (internal/cli/root.go, ExitCodesHelp).
const (
	exitOK          = 0
	exitError       = 1
	exitUsage       = 2
	exitCancelled   = 3
	exitNotTerminal = 4
	exitFailed      = 5
)

func i32p(v int32) *int32 { return &v }

// tarOf packs one regular file the way the guest commits /work/out.
func tarOf(t *testing.T, name, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	if _, err := guestio.PackEntries(&b, []guestio.Entry{{Name: name, Mode: 0o644, Data: []byte(body)}}, guestio.DefaultLimits()); err != nil {
		t.Fatalf("pack: %v", err)
	}
	return b.Bytes()
}

// cliWorld is a cluster with flamed, an image and one fake node.
type cliWorld struct {
	c *clustertest.Cluster
	n *clustertest.Node
}

func newCLIWorld(t *testing.T) cliWorld {
	cfg := clustertest.Require(t)
	c := clustertest.New(t, cfg, binaries(t))
	c.StartFlamed("flamed", "")
	c.PublishImage("ct", "v1")
	return cliWorld{c: c, n: c.NewNode("a")}
}

func (w cliWorld) submit(maxAttempts int) domain.JobID {
	return w.c.Submit(httpapi.SubmitRequest{Image: "ct:v1", Command: []string{"/bin/true"}, MaxAttempts: maxAttempts})
}

// claim claims the job's attempt and reports it started.
func (w cliWorld) claim(t *testing.T, job domain.JobID) clustertest.Attempt {
	t.Helper()
	a := w.n.ClaimOne()
	if a.Job != job {
		t.Fatalf("granted job %s, want %s", a.Job, job)
	}
	w.n.MustHeartbeat(clustertest.Beat{Holding: []domain.AttemptID{a.ID}, Started: []domain.AttemptID{a.ID}})
	return a
}

// fail uploads a failed outcome for a and completes it.
func (w cliWorld) fail(t *testing.T, a clustertest.Attempt, reason string, exit *int32, payload []byte, logs ...[]byte) {
	t.Helper()
	w.n.UploadOutcome(a, clustertest.FailureOutcome(a, reason, exit, payload, len(logs)), payload, logs...)
	if ans := w.n.CompleteUntilAnswered(a, 30*time.Second); ans.Err != nil {
		t.Fatalf("Complete %s: %v", a.ID, ans.Err)
	}
}

// failedJob makes a job that fails after two attempts: the first exits 7 with an output
// and a log, the second's command exits 0 and the attempt fails output_too_large (the
// edge-24 case). It returns the job and both attempts.
func (w cliWorld) failedJob(t *testing.T) (domain.JobID, clustertest.Attempt, clustertest.Attempt) {
	t.Helper()
	job := w.submit(2)
	a1 := w.claim(t, job)
	w.fail(t, a1, "exit_nonzero", i32p(7), tarOf(t, "partial.txt", "half done\n"), []byte("first attempt log\n"))
	a2 := w.claim(t, job)
	w.fail(t, a2, "output_too_large", i32p(0), nil, []byte("second attempt log\n"))
	return job, a1, a2
}

func want(t *testing.T, what string, r clustertest.Result, code int, inStdout ...string) {
	t.Helper()
	if r.Code != code {
		t.Fatalf("%s: exit %d, want %d\n%s", what, r.Code, code, r)
	}
	for _, s := range inStdout {
		if !strings.Contains(r.Stdout, s) {
			t.Fatalf("%s: stdout lacks %q\n%s", what, s, r)
		}
	}
}

func TestCLIExitCodesByJobState(t *testing.T) {
	w := newCLIWorld(t)
	c := w.c

	// SUCCEEDED.
	ok := w.submit(1)
	a := w.claim(t, ok)
	w.n.UploadSuccess(a, tarOf(t, "x", "ok\n"))
	if ans := w.n.CompleteUntilAnswered(a, 30*time.Second); ans.Err != nil {
		t.Fatalf("Complete: %v", ans.Err)
	}
	// FAILED: the final attempt's command exited 0 but the attempt failed.
	failed, _, a2 := w.failedJob(t)
	// CANCELLED (pending, no attempt).
	cancelled := w.submit(1)
	if r := c.CLI(nil, "job", "cancel", cancelled.String()); r.Code != 0 {
		t.Fatalf("cancel: %s", r)
	}
	// Not terminal: claimed and running, never finished.
	running := w.submit(1)
	w.claim(t, running)

	failWords := "final_attempt=" + a2.ID.String() + " attempt_reason=output_too_large attempt_exit_code=0"
	for _, tc := range []struct {
		state string
		job   domain.JobID
		args  []string
		code  int
		words []string
	}{
		{"SUCCEEDED", ok, []string{"job", "wait"}, exitOK, []string{"SUCCEEDED reason=succeeded exit=0"}},
		{"SUCCEEDED", ok, []string{"job", "result"}, exitOK, []string{"SUCCEEDED reason=succeeded exit=0"}},
		{"SUCCEEDED", ok, []string{"--json", "job", "wait"}, exitOK, []string{`"state": "SUCCEEDED"`}},
		{"FAILED", failed, []string{"job", "wait"}, exitFailed, []string{"FAILED reason=attempts_exhausted", failWords}},
		{"FAILED", failed, []string{"job", "result"}, exitFailed, []string{"FAILED reason=attempts_exhausted", failWords}},
		{"FAILED", failed, []string{"--json", "job", "result"}, exitFailed, []string{`"final_attempt_id": "` + a2.ID.String() + `"`, `"final_attempt_reason": "output_too_large"`, `"final_attempt_exit_code": 0`}},
		{"FAILED", failed, []string{"job", "get"}, exitOK, []string{"result: attempts_exhausted " + failWords}},
		{"CANCELLED", cancelled, []string{"job", "wait"}, exitCancelled, []string{"CANCELLED reason=cancelled"}},
		{"CANCELLED", cancelled, []string{"job", "result"}, exitCancelled, []string{"CANCELLED"}},
		{"RUNNING", running, []string{"job", "wait", "--timeout", "1s"}, exitNotTerminal, nil},
		{"RUNNING", running, []string{"job", "result"}, exitNotTerminal, nil},
		{"RUNNING", running, []string{"job", "logs"}, exitNotTerminal, nil},
	} {
		r := c.CLI(nil, append(tc.args, tc.job.String())...)
		what := fmt.Sprintf("%s: flame %s", tc.state, strings.Join(tc.args, " "))
		want(t, what, r, tc.code, tc.words...)
		// Edge 24: a failed job's words never claim an exit status for the job.
		if tc.state == "FAILED" && (strings.Contains(r.Stdout, "exit=0") || strings.Contains(r.Stdout, " exit=")) {
			t.Fatalf("%s prints an exit status for a failed job:\n%s", what, r)
		}
		if tc.code == exitNotTerminal && !strings.Contains(r.Stderr, "still") {
			t.Fatalf("%s does not say the job is still running:\n%s", what, r)
		}
		if tc.code == exitNotTerminal && strings.Contains(r.Stderr, "not_found") {
			t.Fatalf("%s says not found for a job that exists:\n%s", what, r)
		}
	}

	// Edge 8 on the wire: 409 not_terminal (conflict) for a job that exists, 404 for one
	// that does not.
	for _, tc := range []struct {
		job              domain.JobID
		status           int
		kind, code, what string
	}{
		{running, http.StatusConflict, "conflict", "not_terminal", "running job"},
		{domain.NewJobID(), http.StatusNotFound, "not_found", "not_found", "unknown job"},
	} {
		st, body := rawGet(t, c, "/v1/jobs/"+tc.job.String()+"/result")
		if st != tc.status || !strings.Contains(body, `"kind":"`+tc.kind+`"`) || !strings.Contains(body, `"code":"`+tc.code+`"`) {
			t.Fatalf("GET result of a %s: %d %s, want %d kind %s code %s", tc.what, st, body, tc.status, tc.kind, tc.code)
		}
	}
	r := c.CLI(nil, "job", "result", domain.NewJobID().String())
	want(t, "unknown job: flame job result", r, exitError)

	// submit --wait: the wait lasts until the job is terminal (here the node fails it
	// while the CLI waits) and exits with the state's code; --wait-timeout bounds it.
	id := domain.NewJobID()
	done := make(chan clustertest.Result, 1)
	go func() {
		done <- c.CLI(nil, "job", "submit", "--id", id.String(), "--image", "ct:v1", "--max-attempts", "1", "--wait", "--", "/bin/false")
	}()
	clustertest.Poll(t, 30*time.Second, "the submitted job to be accepted", func() bool {
		return c.SQL(fmt.Sprintf("SELECT count(*) FROM jobs WHERE job_id = '%s' AND state = 'PENDING'", id)) == "1"
	})
	aw := w.claim(t, id)
	w.fail(t, aw, "exit_nonzero", i32p(1), nil)
	select {
	case r := <-done:
		want(t, "submit --wait of a job that fails", r, exitFailed, "FAILED reason=attempts_exhausted", "attempt_reason=exit_nonzero attempt_exit_code=1")
	case <-time.After(60 * time.Second):
		t.Fatalf("submit --wait did not return after the job failed")
	}
	r = c.CLI(nil, "job", "submit", "--image", "ct:v1", "--wait", "--wait-timeout", "1s", "--", "/bin/true")
	want(t, "submit --wait --wait-timeout 1s with no free node", r, exitNotTerminal)
	r = c.CLI(nil, "job", "submit", "--image", "ct:v1", "--wait-timeout", "1s", "--", "/bin/true")
	want(t, "--wait-timeout without --wait", r, exitUsage)
}

// rawGet sends one GET to flamed with the API token and returns status and body.
func rawGet(t *testing.T, c *clustertest.Cluster, path string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cl := c.APIClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cl.Base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+cl.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestCLIAttemptFilesAndStateFilter(t *testing.T) {
	w := newCLIWorld(t)
	c := w.c
	failed, a1, a2 := w.failedJob(t)

	// The failed job's own log is its final attempt's (D41 keeps it).
	want(t, "job logs of a failed job", c.CLI(nil, "job", "logs", failed.String()), exitOK, "second attempt log")
	// Any attempt, by ordinal, by the full ID job history prints, or by a prefix.
	hist := c.CLI(nil, "job", "history", failed.String())
	want(t, "job history", hist, exitOK, a1.ID.String(), a2.ID.String())
	for _, sel := range []string{"1", "#1", a1.ID.String()} {
		want(t, "job logs --attempt "+sel, c.CLI(nil, "job", "logs", failed.String(), "--attempt", sel), exitOK, "first attempt log")
		want(t, "job result --attempt "+sel, c.CLI(nil, "job", "result", failed.String(), "--attempt", sel), exitOK,
			"attempt "+a1.ID.String()+" FAILED reason=exit_nonzero exit_code=7")
	}
	// A prefix shared by both attempts (UUIDv7: same millisecond prefix) is ambiguous.
	common := 0
	for common < len(a1.ID.String()) && a1.ID.String()[common] == a2.ID.String()[common] {
		common++
	}
	if common > 0 {
		r := c.CLI(nil, "job", "logs", failed.String(), "--attempt", a1.ID.String()[:common])
		want(t, "an ambiguous attempt prefix", r, exitUsage)
		if !strings.Contains(r.Stderr, a1.ID.String()) || !strings.Contains(r.Stderr, a2.ID.String()) {
			t.Fatalf("an ambiguous attempt prefix does not list both attempts:\n%s", r)
		}
	}
	want(t, "an unique attempt prefix", c.CLI(nil, "job", "logs", failed.String(), "--attempt", a1.ID.String()[:common+1]), exitOK, "first attempt log")
	// A failed attempt's out/ (edge 6): extracted and checked against its own outcome.
	dir := filepath.Join(t.TempDir(), "out")
	want(t, "job result --attempt 1 --extract", c.CLI(nil, "job", "result", failed.String(), "--attempt", "1", "--extract", dir),
		exitOK, "extracted 1 entries")
	if b, err := os.ReadFile(filepath.Join(dir, "partial.txt")); err != nil || string(b) != "half done\n" {
		t.Fatalf("extracted partial.txt: %q, %v", b, err)
	}
	// The job's own --extract points at the final attempt instead of failing blind.
	r := c.CLI(nil, "job", "result", failed.String(), "--extract", filepath.Join(t.TempDir(), "x"))
	want(t, "job result --extract of a failed job", r, exitFailed)
	if !strings.Contains(r.Stderr, "--attempt "+a2.ID.String()) {
		t.Fatalf("job result --extract of a failed job does not name its final attempt:\n%s", r)
	}
	want(t, "--attempt 9", c.CLI(nil, "job", "logs", failed.String(), "--attempt", "9"), exitError)

	// job ls --state, filtered by flamed and paged.
	pending := []domain.JobID{w.submit(1), w.submit(1), w.submit(1)}
	r = c.CLI(nil, "job", "ls", "--state", "failed")
	want(t, "job ls --state failed", r, exitOK, failed.String())
	for _, p := range pending {
		if strings.Contains(r.Stdout, p.String()) {
			t.Fatalf("job ls --state failed lists the pending job %s:\n%s", p, r)
		}
	}
	r = c.CLI(nil, "--json", "job", "ls", "--state", "PENDING", "--limit", "2")
	want(t, "job ls --state PENDING --limit 2", r, exitOK, pending[0].String(), pending[1].String(), `"next": "`+pending[1].String()+`"`)
	if strings.Contains(r.Stdout, failed.String()) || strings.Contains(r.Stdout, pending[2].String()) {
		t.Fatalf("page 1 of PENDING holds a job it should not:\n%s", r)
	}
	r = c.CLI(nil, "job", "ls", "--state", "PENDING", "--after", pending[1].String())
	want(t, "job ls --state PENDING page 2", r, exitOK, pending[2].String())
	want(t, "job ls --state bogus", c.CLI(nil, "job", "ls", "--state", "bogus"), exitError)
}
