// Package clustertest runs the real binaries (flamed, the flame CLI) as processes against
// the compose Postgres and SeaweedFS that `make test-int` uses, for kill-point and
// replay tests (PLAN.md section 7, layer 4). It is a test-helper package: only *_test.go
// files import it, and its name ends in "test" so agent_work/scripts/check-imports.sh
// lets it use the testing package.
//
// What it gives a test:
//
//   - Require: the integration settings, or a skip unless FLAME_TEST_INT=1 and the
//     FLAME_TEST_PG_URL / FLAME_TEST_S3_* variables are set (make test-int sets them).
//   - BuildDir / BuildDirWith / Build: `go build` of the named ./cmd/ commands into a
//     directory, BuildDirWith with -ldflags (BuildDir needs no test, so a package can build
//     once behind a sync.Once and share it).
//   - Cluster: one run's isolated world: a fresh Postgres schema and bucket prefix (both
//     deleted when the test ends unless FLAME_TEST_KEEP=1), a free listen port, its own
//     API and join tokens, and a work directory that is the working directory of every
//     process it starts.
//   - Proc: a started process, recorded by PID. It is signalled only through its own
//     os.Process handle (a pidfd on Linux, so a reaped PID is never hit) and only after
//     /proc/<pid>/cwd is checked to be the cluster's work directory (AGENTS.md kill rule).
//     Every start, signal and exit is logged to <work dir>/procs.log.
//   - CLI: runs `flame` with the cluster's environment and returns stdout, stderr and the
//     exit code.
//   - SQL (psql against the run's schema), Store (typed reads through internal/pgstore)
//     and Objects (the run's bucket prefix through internal/objstore).
//   - Node (agent.go): a fake agent that speaks the agent HTTP API with internal/httpapi's
//     Client and Transfer: register, take over, claim, heartbeat, upload an outcome
//     through signed URLs, Complete (once, or resent until a definite answer), Release.
//   - DropProxy (proxy.go): a reverse proxy that lets one request reach flamed and then
//     drops its reply, to test a resend after a lost answer; its Gate holds named
//     requests until all have arrived, so a slow client (a CLI process) and a fast one
//     (an in-process call) really race.
//
// Processes are never killed by pattern, and nothing here boots a VM, so the host-wide
// slot locks are not taken. Leases and session TTLs default to 60 s (New), so nothing
// expires during a test unless the test shortens them.
//
// Nothing here sleeps to synchronise: waits are polls with deadlines.
package clustertest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore"
)

// CrashExitCode is the status a process armed with FLAME_CRASH_AT exits with
// (internal/crashpoint.ExitCode; repeated here so the harness does not link product
// internals it does not need).
const CrashExitCode = 86

// Config is the integration settings make test-int provides.
type Config struct {
	PGURL       string
	S3Endpoint  string
	S3Bucket    string
	S3AccessKey string
	S3SecretKey string
}

// Require returns the integration settings, or skips the test with the reason unless
// FLAME_TEST_INT=1 and the Postgres and S3 variables are set.
func Require(t testing.TB) Config {
	t.Helper()
	if os.Getenv("FLAME_TEST_INT") != "1" {
		t.Skip("FLAME_TEST_INT!=1: skipping a real-process integration test (make test-int sets it)")
	}
	c := Config{PGURL: os.Getenv("FLAME_TEST_PG_URL"), S3Endpoint: os.Getenv("FLAME_TEST_S3_ENDPOINT"),
		S3Bucket: os.Getenv("FLAME_TEST_S3_BUCKET"), S3AccessKey: os.Getenv("FLAME_TEST_S3_ACCESS_KEY"),
		S3SecretKey: os.Getenv("FLAME_TEST_S3_SECRET_KEY")}
	if c.S3Bucket == "" {
		c.S3Bucket = "flamethrower-test"
	}
	if c.PGURL == "" || c.S3Endpoint == "" || c.S3AccessKey == "" || c.S3SecretKey == "" {
		t.Skip("FLAME_TEST_PG_URL and FLAME_TEST_S3_ENDPOINT/ACCESS_KEY/SECRET_KEY are required (make test-int sets them)")
	}
	return c
}

// Binaries are built command paths, keyed by command name (flamed, flame, flame-agent).
type Binaries struct {
	Dir   string
	paths map[string]string
}

// Path returns the built binary for cmd, failing the test if it was not built.
func (b Binaries) Path(t testing.TB, cmd string) string {
	t.Helper()
	p, ok := b.paths[cmd]
	if !ok {
		t.Fatalf("clustertest: %s was not built", cmd)
	}
	return p
}

// ModuleRoot is the directory holding go.mod, found from the working directory up.
func ModuleRoot() (string, error) {
	d, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return d, nil
		}
		up := filepath.Dir(d)
		if up == d {
			return "", errors.New("no go.mod above the working directory")
		}
		d = up
	}
}

// BuildDir compiles ./cmd/<name> for each name into dir. It does not need a test, so a
// TestMain or a sync.Once can share one build between tests. -buildvcs=false: a fresh
// worktree's VCS stamp can fail (agent_work/pain-points/2026-12-23-go-vcs-stamp-fails-in-scratch-worktree.md).
func BuildDir(dir string, cmds ...string) (Binaries, error) { return BuildDirWith(dir, "", cmds...) }

// BuildDirWith is BuildDir with -ldflags (e.g. "-X …/internal/version.protocol=2" for an
// agent that speaks another protocol number, PLAN.md D38).
func BuildDirWith(dir, ldflags string, cmds ...string) (Binaries, error) {
	root, err := ModuleRoot()
	if err != nil {
		return Binaries{}, err
	}
	args := []string{"build", "-buildvcs=false", "-ldflags", ldflags, "-o", dir + string(filepath.Separator)}
	b := Binaries{Dir: dir, paths: map[string]string{}}
	for _, c := range cmds {
		args = append(args, "./cmd/"+c)
		b.paths[c] = filepath.Join(dir, c)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return Binaries{}, fmt.Errorf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return b, nil
}

// Build is BuildDir into t.TempDir() (removed when t ends).
func Build(t testing.TB, cmds ...string) Binaries {
	t.Helper()
	b, err := BuildDir(t.TempDir(), cmds...)
	if err != nil {
		t.Fatalf("clustertest: %v", err)
	}
	return b
}

// Cluster is one run's isolated world. Create it with New.
type Cluster struct {
	t   testing.TB
	cfg Config
	Bin Binaries
	// ID names the Postgres schema and the bucket prefix.
	ID string
	// Dir is the working directory of every process the cluster starts, and holds logs.
	Dir       string
	Listen    string
	URL       string
	APIToken  string
	JoinToken string
	// Env is the environment flamed and the CLI get (on top of the parent's, with every
	// inherited FLAME_* variable removed). Edit it before starting processes.
	Env map[string]string

	mu       sync.Mutex
	procs    []*Proc
	migrated bool
	store    *pgstore.Store
	objects  *objstore.S3
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// FreePort returns a loopback address with a port that was free a moment ago.
func FreePort(t testing.TB) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("clustertest: free port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// New makes a cluster. Leases and session TTLs default to 60 s so nothing expires during
// a test unless the test asks for it (set FLAME_LEASE / FLAME_SESSION_TTL in Env).
func New(t testing.TB, cfg Config, bin Binaries) *Cluster {
	t.Helper()
	c := &Cluster{t: t, cfg: cfg, Bin: bin, ID: "ct_" + randHex(6), Dir: t.TempDir(), Listen: FreePort(t),
		APIToken: "api-" + randHex(8), JoinToken: "join-" + randHex(8)}
	c.URL = "http://" + c.Listen
	c.Env = map[string]string{
		"FLAME_PG_URL": cfg.PGURL, "FLAME_PG_SCHEMA": c.ID,
		"FLAME_S3_ENDPOINT": cfg.S3Endpoint, "FLAME_S3_BUCKET": cfg.S3Bucket, "FLAME_S3_PREFIX": c.ID,
		"FLAME_S3_ACCESS_KEY": cfg.S3AccessKey, "FLAME_S3_SECRET_KEY": cfg.S3SecretKey,
		"FLAME_LISTEN": c.Listen, "FLAME_URL": c.URL, "FLAME_METRICS_LISTEN": "",
		"FLAME_API_TOKEN": c.APIToken, "FLAME_JOIN_TOKEN": c.JoinToken,
		"FLAME_LEASE": "60s", "FLAME_SESSION_TTL": "60s",
	}
	t.Cleanup(c.cleanup)
	return c
}

func (c *Cluster) logf(format string, a ...any) {
	line := time.Now().UTC().Format("15:04:05.000") + " " + fmt.Sprintf(format, a...) + "\n"
	f, err := os.OpenFile(filepath.Join(c.Dir, "procs.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		_, _ = f.WriteString(line)
		_ = f.Close()
	}
}

// environ is the parent's environment without FLAME_* (a stray FLAME_CRASH_AT must not
// arm a process), plus the cluster's Env, plus extra.
func (c *Cluster) environ(extra map[string]string) []string {
	m := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(k, "FLAME_") {
			m[k] = v
		}
	}
	for k, v := range c.Env {
		m[k] = v
	}
	for k, v := range extra {
		m[k] = v
	}
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// Proc is a process the cluster started.
type Proc struct {
	Name string
	PID  int
	Log  string
	c    *Cluster
	cmd  *exec.Cmd
	done chan struct{}
	code int // exit code; -1 if killed by a signal
	sig  syscall.Signal
}

// Start runs bin with args in the background, its output appended to <Dir>/<name>.log.
func (c *Cluster) Start(name string, extra map[string]string, bin string, args ...string) *Proc {
	c.t.Helper()
	logPath := filepath.Join(c.Dir, name+".log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		c.t.Fatalf("clustertest: log %s: %v", logPath, err)
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = c.Dir
	cmd.Env = c.environ(extra)
	cmd.Stdout, cmd.Stderr = f, f
	// Its own process group, so a signal to the test's group does not reach it; it is
	// still stopped at cleanup.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		f.Close()
		c.t.Fatalf("clustertest: start %s: %v", name, err)
	}
	p := &Proc{Name: name, PID: cmd.Process.Pid, Log: logPath, c: c, cmd: cmd, done: make(chan struct{})}
	c.logf("start %s pid=%d FLAME_CRASH_AT=%s args=%q", name, p.PID, extra["FLAME_CRASH_AT"], args)
	go func() {
		err := cmd.Wait()
		f.Close()
		p.code = cmd.ProcessState.ExitCode()
		if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			p.sig = ws.Signal()
		}
		c.logf("exit %s pid=%d code=%d signal=%v err=%v", name, p.PID, p.code, p.sig, err)
		close(p.done)
	}()
	c.mu.Lock()
	c.procs = append(c.procs, p)
	c.mu.Unlock()
	return p
}

// Exited reports whether the process has ended.
func (p *Proc) Exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// WaitExit waits up to d for the process to end and returns its exit code (-1 if a
// signal ended it); ok is false if it was still running at the deadline.
func (p *Proc) WaitExit(d time.Duration) (code int, ok bool) {
	if p.Exited() {
		return p.code, true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-p.done:
		return p.code, true
	case <-t.C:
		return 0, false
	}
}

// LogText returns what the process has logged so far.
func (p *Proc) LogText() string {
	b, _ := os.ReadFile(p.Log)
	return string(b)
}

// Signal sends sig to this process only: never to a pattern, only while the process is
// unreaped (os.Process uses a pidfd), and only if its working directory is the cluster's.
func (p *Proc) Signal(sig syscall.Signal) error {
	if p.Exited() {
		return nil
	}
	cwd, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", p.PID))
	if err != nil {
		if p.Exited() {
			return nil
		}
		return fmt.Errorf("clustertest: refusing to signal %s pid %d: cannot read its cwd: %v", p.Name, p.PID, err)
	}
	want, _ := filepath.EvalSymlinks(p.c.Dir)
	if cwd != p.c.Dir && cwd != want {
		return fmt.Errorf("clustertest: refusing to signal %s pid %d: cwd %s is not %s", p.Name, p.PID, cwd, p.c.Dir)
	}
	p.c.logf("signal %s pid=%d %v", p.Name, p.PID, sig)
	if err := p.cmd.Process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

// Stop ends the process: SIGTERM, then SIGKILL after grace. It returns the exit code.
func (p *Proc) Stop(grace time.Duration) (int, error) {
	if code, ok := p.WaitExit(0); ok {
		return code, nil
	}
	if err := p.Signal(syscall.SIGTERM); err != nil {
		return 0, err
	}
	if code, ok := p.WaitExit(grace); ok {
		return code, nil
	}
	if err := p.Signal(syscall.SIGKILL); err != nil {
		return 0, err
	}
	if code, ok := p.WaitExit(10 * time.Second); ok {
		return code, nil
	}
	return 0, fmt.Errorf("clustertest: %s pid %d did not exit after SIGKILL", p.Name, p.PID)
}

// Run runs bin to completion with the cluster's environment and returns its output.
func (c *Cluster) Run(extra map[string]string, timeout time.Duration, bin string, args ...string) Result {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = c.Dir
	cmd.Env = c.environ(extra)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if cmd.ProcessState == nil {
		c.t.Fatalf("clustertest: run %s %q: %v", filepath.Base(bin), args, err)
	}
	r := Result{Stdout: out.String(), Stderr: errb.String(), Code: cmd.ProcessState.ExitCode()}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		c.t.Fatalf("clustertest: run %s %q: %v", filepath.Base(bin), args, err)
	}
	if ctx.Err() != nil {
		c.t.Fatalf("clustertest: %s %q timed out after %s", filepath.Base(bin), args, timeout)
	}
	c.logf("ran %s %q code=%d", filepath.Base(bin), args, r.Code)
	return r
}

// Result is a finished command.
type Result struct {
	Stdout, Stderr string
	Code           int
}

func (r Result) String() string {
	return fmt.Sprintf("exit %d; stdout %q; stderr %q", r.Code, r.Stdout, r.Stderr)
}

// CLI runs the flame CLI (built as "flame") with the cluster's environment plus extra
// (FLAME_URL may be pointed at a proxy).
func (c *Cluster) CLI(extra map[string]string, args ...string) Result {
	c.t.Helper()
	return c.Run(extra, 60*time.Second, c.Bin.Path(c.t, "flame"), args...)
}

// Migrate runs `flamed migrate` on the run's schema (StartFlamed does it once).
func (c *Cluster) Migrate() {
	c.t.Helper()
	r := c.Run(nil, 60*time.Second, c.Bin.Path(c.t, "flamed"), "migrate")
	if r.Code != 0 {
		c.t.Fatalf("clustertest: flamed migrate: %s", r)
	}
	c.migrated = true
}

// StartFlamed starts `flamed serve` (migrating first, once), armed with crashAt if it is
// not empty, and waits until /v1/healthz answers 200.
func (c *Cluster) StartFlamed(name, crashAt string) *Proc {
	c.t.Helper()
	if !c.migrated {
		c.Migrate()
	}
	extra := map[string]string{}
	if crashAt != "" {
		extra["FLAME_CRASH_AT"] = crashAt
	}
	p := c.Start(name, extra, c.Bin.Path(c.t, "flamed"), "serve")
	c.WaitHealthy(p, 30*time.Second)
	return p
}

// WaitHealthy polls /v1/healthz until it answers 200, failing if p exits first or the
// deadline passes.
func (c *Cluster) WaitHealthy(p *Proc, d time.Duration) {
	c.t.Helper()
	hc := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	deadline := time.Now().Add(d)
	for {
		if resp, err := hc.Get(c.URL + "/v1/healthz"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if p.Exited() {
			c.t.Fatalf("clustertest: %s exited (code %d) before it was healthy:\n%s", p.Name, p.code, tail(p.LogText(), 20))
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("clustertest: %s not healthy after %s:\n%s", p.Name, d, tail(p.LogText(), 20))
		}
		time.Sleep(50 * time.Millisecond) // poll interval, not synchronisation
	}
}

// Poll calls cond every 50 ms until it returns true or d passes (then the test fails
// naming what).
func Poll(t testing.TB, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("clustertest: deadline %s passed waiting for %s", d, what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// httpClient is a client with no connection reuse: a pooled connection to a flamed
// that has since crashed would turn a later call into a spurious failure.
func httpClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
}

// APIClient is a CLI-side client (API token).
func (c *Cluster) APIClient() *httpapi.Client {
	cl := httpapi.NewClient(c.URL, c.APIToken)
	cl.HTTP = httpClient()
	return cl
}

// AgentClient is an agent-side client (join token).
func (c *Cluster) AgentClient() *httpapi.Client {
	cl := httpapi.NewClient(c.URL, c.JoinToken)
	cl.HTTP = httpClient()
	return cl
}

// SQL runs query with psql against the run's schema and returns its unaligned,
// tuples-only output, trimmed. Fails the test on any error.
func (c *Cluster) SQL(query string) string {
	c.t.Helper()
	psql, err := exec.LookPath("psql")
	if err != nil {
		c.t.Fatalf("clustertest: psql is not installed: %v", err)
	}
	r := c.Run(nil, 30*time.Second, psql, c.cfg.PGURL, "-XqAt", "-v", "ON_ERROR_STOP=1",
		"-c", fmt.Sprintf("SET search_path = %q; %s", c.ID, query))
	if r.Code != 0 {
		c.t.Fatalf("clustertest: psql %q: %s", query, r)
	}
	return strings.TrimSpace(r.Stdout)
}

// Store is the run's schema through internal/pgstore (typed reads). Opened once.
func (c *Cluster) Store() *pgstore.Store {
	c.t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		st, err := pgstore.Open(ctx, pgstore.Config{URL: c.cfg.PGURL, Schema: c.ID, MaxConns: 4})
		if err != nil {
			c.t.Fatalf("clustertest: open store: %v", err)
		}
		c.store = st
	}
	return c.store
}

// Objects is the run's bucket prefix through internal/objstore.
func (c *Cluster) Objects() *objstore.S3 {
	c.t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.objects == nil {
		s3, err := objstore.NewS3(context.Background(), objstore.S3Config{Endpoint: c.cfg.S3Endpoint,
			Bucket: c.cfg.S3Bucket, Prefix: c.ID, AccessKey: c.cfg.S3AccessKey, SecretKey: c.cfg.S3SecretKey,
			Timeout: 30 * time.Second})
		if err != nil {
			c.t.Fatalf("clustertest: open objects: %v", err)
		}
		c.objects = s3
	}
	return c.objects
}

// cleanup stops every process still running, then deletes the run's prefix and schema
// (kept, with the work directory's logs copied out, when FLAME_TEST_KEEP=1).
func (c *Cluster) cleanup() {
	c.mu.Lock()
	procs := append([]*Proc(nil), c.procs...)
	c.mu.Unlock()
	for i := len(procs) - 1; i >= 0; i-- {
		if _, err := procs[i].Stop(10 * time.Second); err != nil {
			c.t.Errorf("clustertest: cleanup: %v", err)
		}
	}
	keep := os.Getenv("FLAME_TEST_KEEP") == "1"
	if keep || c.t.Failed() {
		c.t.Logf("clustertest: run %s: schema %s, bucket prefix %s/%s, logs in %s (FLAME_TEST_KEEP=1 keeps the data)",
			c.ID, c.ID, c.cfg.S3Bucket, c.ID, c.Dir)
		if c.t.Failed() {
			for _, p := range procs {
				c.t.Logf("---- %s log (tail) ----\n%s", p.Name, tail(p.LogText(), 30))
			}
		}
	}
	if keep {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	obj := c.Objects()
	after := ""
	for {
		items, next, err := obj.List(ctx, "", after, 1000)
		if err != nil {
			c.t.Logf("clustertest: cleanup list: %v", err)
			break
		}
		for _, it := range items {
			if err := obj.Delete(ctx, it.Key); err != nil {
				c.t.Logf("clustertest: cleanup delete %s: %v", it.Key, err)
			}
		}
		if next == "" {
			break
		}
		after = next
	}
	st := c.Store()
	if err := st.DropSchema(ctx); err != nil {
		c.t.Logf("clustertest: drop schema %s: %v", c.ID, err)
	}
	st.Close()
}
