// Command flamed is the control plane (PLAN.md section 2): the HTTP API, the reaper and
// the epoch, over Postgres (live and cached data) and the object store (the durable record).
//
//	flamed serve    [--listen ADDR] [--metrics-listen ADDR] [--reaper-every D] [--dev-no-auth]   (default subcommand)
//	flamed migrate
//	flamed --version               version, commit and agent protocol number (PLAN.md D38)
//	flamed rebuild                 recreate the job rows from the bucket (new epoch on an empty database)
//	flamed gc [--delete] [--wait D]   report, or (offline, under the maintenance lock) delete, garbage
//
// Configuration comes from the environment; secrets from the environment or a 0600 file
// named by NAME_FILE (internal/secret):
//
//	FLAME_PG_URL                  Postgres URL (secret)
//	FLAME_S3_ENDPOINT             object store URL flamed dials
//	FLAME_S3_ADVERTISED_ENDPOINT  URL signed URLs carry (what nodes reach); default ENDPOINT
//	FLAME_S3_BUCKET, FLAME_S3_PREFIX, FLAME_S3_REGION
//	FLAME_S3_ACCESS_KEY, FLAME_S3_SECRET_KEY   (secrets)
//	FLAME_JOIN_TOKEN              agents present it (secret; required by serve unless --dev-no-auth, D37)
//	FLAME_API_TOKEN               the CLI presents it (secret; required by serve unless --dev-no-auth, D37)
//	FLAME_LEASE, FLAME_SESSION_TTL, FLAME_HEARTBEAT, FLAME_ADMIT_TIMEOUT   durations (harnesses shorten them)
//	FLAME_METRICS_LISTEN          GET /metrics address (default 127.0.0.1:27790; set empty to disable)
//	FLAME_EVENTS_RETENTION        how long a terminal job keeps its job_events (default 168h; 0 drops the age bound)
//	FLAME_CRASH_AT                crash points (internal/crashpoint)
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/crashpoint"
	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore"
	"github.com/nickstrad/flamethrower/internal/secret"
	"github.com/nickstrad/flamethrower/internal/version"
)

type sysClock struct{}

func (sysClock) Now() time.Time { return time.Now() }

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "flamed: %v\n", err)
		os.Exit(1)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envDur(k string, def time.Duration) (time.Duration, error) {
	v := os.Getenv(k)
	if v == "" {
		return def, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", k, err)
	}
	return d, nil
}

func envNum(k string, def float64) (float64, error) {
	v := os.Getenv(k)
	if v == "" {
		return def, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 {
		return 0, fmt.Errorf("%s: want a number >= 0, got %q", k, v)
	}
	return f, nil
}

// admitConfig reads the API admission bounds (slice 8). Zero disables a bound.
func admitConfig() (httpapi.AdmitConfig, error) {
	var a httpapi.AdmitConfig
	vals := []struct {
		k   string
		def float64
		dst func(float64)
	}{
		{"FLAME_MAX_SUBMITS", 16, func(f float64) { a.MaxSubmits = int(f) }},
		{"FLAME_MAX_CLIENT", 64, func(f float64) { a.MaxClient = int(f) }},
		{"FLAME_SUBMIT_RATE", 50, func(f float64) { a.SubmitRate = f }},
		{"FLAME_SUBMIT_BURST", 100, func(f float64) { a.SubmitBurst = int(f) }},
	}
	for _, v := range vals {
		f, err := envNum(v.k, v.def)
		if err != nil {
			return a, err
		}
		v.dst(f)
	}
	return a, nil
}

func mustSecret(name string, required bool) (string, error) {
	v, err := secret.Get(name)
	if err != nil {
		return "", err
	}
	if v == "" && required {
		return "", fmt.Errorf("%s (or %s_FILE) is required", name, name)
	}
	return v, nil
}

// serveTokens reads the join and API tokens for `flamed serve`. Both are required unless
// devNoAuth (PLAN.md D37): an unauthenticated control plane is asked for, not defaulted to.
func serveTokens(devNoAuth bool) (join, api string, err error) {
	if join, err = mustSecret("FLAME_JOIN_TOKEN", false); err != nil {
		return "", "", err
	}
	if api, err = mustSecret("FLAME_API_TOKEN", false); err != nil {
		return "", "", err
	}
	var missing []string
	if join == "" {
		missing = append(missing, "FLAME_JOIN_TOKEN (agents present it)")
	}
	if api == "" {
		missing = append(missing, "FLAME_API_TOKEN (the flame CLI presents it)")
	}
	if len(missing) > 0 && !devNoAuth {
		return "", "", fmt.Errorf("refusing to serve without tokens: set %s, or the same name with _FILE pointing at a 0600 file; "+
			"--dev-no-auth serves without them, for development only", strings.Join(missing, " and "))
	}
	return join, api, nil
}

func openStore(ctx context.Context) (*pgstore.Store, error) {
	u, err := mustSecret("FLAME_PG_URL", true)
	if err != nil {
		return nil, err
	}
	return pgstore.Open(ctx, pgstore.Config{URL: u, Schema: os.Getenv("FLAME_PG_SCHEMA")})
}

func run(args []string) error {
	sub := "serve"
	if len(args) > 0 && (args[0] == "serve" || args[0] == "migrate" || args[0] == "rebuild" || args[0] == "gc") {
		sub, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("flamed "+sub, flag.ContinueOnError)
	listen := fs.String("listen", envOr("FLAME_LISTEN", "127.0.0.1:7700"), "listen address")
	metricsDef, set := os.LookupEnv("FLAME_METRICS_LISTEN") // set and empty disables
	if !set {
		metricsDef = "127.0.0.1:27790"
	}
	metricsListen := fs.String("metrics-listen", metricsDef, "address of GET /metrics; empty disables")
	reaperEvery := fs.Duration("reaper-every", time.Second, "reaper tick")
	gcDelete := fs.Bool("delete", false, "gc: delete (offline only: takes the maintenance lock, then waits out the signed-URL lifetime)")
	gcWait := fs.Duration("wait", -1, "gc --delete: how long to wait before marking (default: the signed-URL lifetime)")
	devNoAuth := fs.Bool("dev-no-auth", false, "serve: development only; start with an empty FLAME_API_TOKEN or FLAME_JOIN_TOKEN, leaving that API surface unauthenticated (PLAN.md D37)")
	showVersion := fs.Bool("version", false, "print the version, commit and agent protocol number, and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println(version.Line("flamed"))
		return nil
	}
	// D37: no tokens, no service. Checked before anything is opened, so a misconfigured
	// flamed fails at once and says what to set.
	var join, api string
	if sub == "serve" {
		var err error
		if join, api, err = serveTokens(*devNoAuth); err != nil {
			return err
		}
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()
	if sub == "migrate" {
		if err := st.Migrate(ctx); err != nil {
			return err
		}
		fmt.Println("flamed: schema migrated")
		return nil
	}
	if err := st.CheckSchema(ctx); err != nil {
		return fmt.Errorf("%w (run `flamed migrate` first)", err)
	}

	ak, err := mustSecret("FLAME_S3_ACCESS_KEY", true)
	if err != nil {
		return err
	}
	sk, err := mustSecret("FLAME_S3_SECRET_KEY", true)
	if err != nil {
		return err
	}
	s3, err := objstore.NewS3(ctx, objstore.S3Config{
		Endpoint:           envOr("FLAME_S3_ENDPOINT", "http://127.0.0.1:28333"),
		AdvertisedEndpoint: os.Getenv("FLAME_S3_ADVERTISED_ENDPOINT"),
		Region:             envOr("FLAME_S3_REGION", "us-east-1"),
		Bucket:             envOr("FLAME_S3_BUCKET", "flamethrower"),
		Prefix:             os.Getenv("FLAME_S3_PREFIX"),
		AccessKey:          ak, SecretKey: sk,
	})
	if err != nil {
		return err
	}
	if err := s3.EnsureBucket(ctx); err != nil {
		return err
	}
	if join == "" || api == "" {
		log.Warn("--dev-no-auth: a token is empty, so that API surface is unauthenticated (development only)",
			"join_token_set", join != "", "api_token_set", api != "")
	}

	cfg := control.DefaultConfig()
	if cfg.Limits.Lease, err = envDur("FLAME_LEASE", cfg.Limits.Lease); err != nil {
		return err
	}
	if cfg.Limits.SessionTTL, err = envDur("FLAME_SESSION_TTL", cfg.Limits.SessionTTL); err != nil {
		return err
	}
	if cfg.Heartbeat, err = envDur("FLAME_HEARTBEAT", cfg.Heartbeat); err != nil {
		return err
	}
	if cfg.Limits.AdmitTimeout, err = envDur("FLAME_ADMIT_TIMEOUT", cfg.Limits.AdmitTimeout); err != nil {
		return err
	}
	if cfg.EventsRetention, err = envDur("FLAME_EVENTS_RETENTION", cfg.EventsRetention); err != nil {
		return err
	}
	if cfg.SignedTTL, err = envDur("FLAME_SIGNED_TTL", cfg.SignedTTL); err != nil {
		return err
	}
	svc := control.New(st, objstore.ForControl{S: s3}, sysClock{}, cfg, log, crashpoint.Hit)
	switch sub {
	case "rebuild":
		return rebuild(ctx, svc)
	case "gc":
		return gc(ctx, st, s3, svc, *gcDelete, *gcWait, cfg.SignedTTL)
	}
	lock, err := st.HoldServeLock(ctx)
	if err != nil {
		return err
	}
	defer lock.Release()
	if err := svc.Start(ctx); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	admit, err := admitConfig()
	if err != nil {
		return err
	}
	srv := httpapi.NewHTTPServer(httpapi.NewServer(svc, httpapi.ServerConfig{JoinToken: join, APIToken: api, Admit: admit}, log),
		httpapi.DefaultTimeouts)
	log.Info("admission", "max_submits", admit.MaxSubmits, "max_client", admit.MaxClient,
		"submit_rate", admit.SubmitRate, "submit_burst", admit.SubmitBurst)
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	vi := version.Get()
	log.Info("flamed serving", "listen", ln.Addr().String(), "epoch", svc.Epoch().String(), "pid", os.Getpid(),
		"serve_lock_backend", lock.PID(), "version", vi.Version, "commit", vi.Commit, "protocol", vi.Protocol)
	defer startMetrics(*metricsListen, svc, log)()
	// The reaper is joined before flamed returns (and before the serve lock is released):
	// no tick runs against a closing pool.
	rctx, stopReaper := context.WithCancel(ctx)
	reaperDone := make(chan struct{})
	go func() { defer close(reaperDone); svc.RunReaper(rctx, *reaperEvery) }()
	defer func() { stopReaper(); <-reaperDone }()
	errc := make(chan error, 2)
	go func() { errc <- srv.Serve(ln) }()
	// The serve lock lives on one Postgres session. If that session ends, a
	// `flamed gc --delete` could take the lock beside this process: stop serving and
	// exit non-zero (the supervisor restarts flamed, which takes the lock again or is
	// refused while GC runs). Checked at the reaper's period.
	go func() {
		if err := lock.Watch(ctx, *reaperEvery); err != nil {
			log.Error("serve lock lost; exiting", "err", err)
			errc <- fmt.Errorf("serve lock lost: %w", err)
		}
	}()
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		return nil
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
		return err
	}
}

func rebuild(ctx context.Context, svc *control.Service) error {
	rep, err := svc.Rebuild(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("flamed rebuild: epoch %s (new: %v); specs %d, rows inserted %d, decided %d, unchanged %d, unreadable %d\n",
		rep.Epoch, rep.NewEpoch, rep.Specs, rep.Inserted, rep.Decided, rep.Unchanged, len(rep.Unreadable))
	for _, k := range rep.Unreadable {
		fmt.Printf("  unreadable: %s\n", k)
	}
	return nil
}

func gc(ctx context.Context, st *pgstore.Store, s3 *objstore.S3, svc *control.Service, del bool, wait, signedTTL time.Duration) error {
	var lock *pgstore.Lock
	if del {
		var err error
		lock, err = st.HoldMaintenanceLock(ctx)
		if err != nil {
			return err
		}
		defer lock.Release()
		if wait < 0 {
			wait = signedTTL
		}
		// Every bucket write is flamed's or made through a URL flamed signed; with no
		// flamed serving, waiting out the URL lifetime means nothing can still land.
		fmt.Printf("flamed gc: maintenance lock held; waiting %s for signed URLs to expire\n", wait)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	p, err := svc.PlanGC(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("flamed gc: kept specs %d, results %d, manifests %d, winners %d, blobs %d\n",
		p.KeptSpecs, p.KeptResults, p.KeptManifests, p.KeptWinners, p.KeptBlobs)
	fmt.Printf("flamed gc: deletable: %d losing-attempt files, %d old-epoch attempt files, %d unreachable blobs (%d bytes)\n",
		len(p.LosingAttempts), len(p.OldAttempts), len(p.Blobs), p.Bytes)
	if !del {
		for _, k := range p.Keys() {
			fmt.Printf("  would delete %s\n", k)
		}
		return nil
	}
	// The exclusive lock must still be held when deletion starts and all through it: if
	// its session ended, a flamed may be serving now. RunGC checks it before the first
	// delete and between batches, and stops on a loss.
	n, err := control.RunGC(ctx, s3, p, lock.Check)
	fmt.Printf("flamed gc: deleted %d objects\n", n)
	return err
}
