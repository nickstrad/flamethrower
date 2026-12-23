// Command flamed is the control plane (PLAN.md section 2): the HTTP API, the reaper and
// the epoch, over Postgres (live and cached data) and the object store (the durable record).
//
//	flamed serve    [--listen ADDR] [--metrics-listen ADDR] [--reaper-every D]   (default subcommand)
//	flamed migrate
//
// Configuration comes from the environment; secrets from the environment or a 0600 file
// named by NAME_FILE (internal/secret):
//
//	FLAME_PG_URL                  Postgres URL (secret)
//	FLAME_S3_ENDPOINT             object store URL flamed dials
//	FLAME_S3_ADVERTISED_ENDPOINT  URL signed URLs carry (what nodes reach); default ENDPOINT
//	FLAME_S3_BUCKET, FLAME_S3_PREFIX, FLAME_S3_REGION
//	FLAME_S3_ACCESS_KEY, FLAME_S3_SECRET_KEY   (secrets)
//	FLAME_JOIN_TOKEN              agents present it (secret; empty disables, dev only)
//	FLAME_API_TOKEN               the CLI presents it (secret; empty disables, dev only)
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
	"syscall"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/crashpoint"
	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore"
	"github.com/nickstrad/flamethrower/internal/secret"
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

func openStore(ctx context.Context) (*pgstore.Store, error) {
	u, err := mustSecret("FLAME_PG_URL", true)
	if err != nil {
		return nil, err
	}
	return pgstore.Open(ctx, pgstore.Config{URL: u, Schema: os.Getenv("FLAME_PG_SCHEMA")})
}

func run(args []string) error {
	sub := "serve"
	if len(args) > 0 && (args[0] == "serve" || args[0] == "migrate") {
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
	if err := fs.Parse(args); err != nil {
		return err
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
	join, err := mustSecret("FLAME_JOIN_TOKEN", false)
	if err != nil {
		return err
	}
	api, err := mustSecret("FLAME_API_TOKEN", false)
	if err != nil {
		return err
	}
	if join == "" || api == "" {
		log.Warn("a token is empty: that API surface is unauthenticated (development only)",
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
	svc := control.New(st, objstore.ForControl{S: s3}, sysClock{}, cfg, log, crashpoint.Hit)
	if err := svc.Start(ctx); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	srv := &http.Server{Handler: httpapi.NewServer(svc, httpapi.ServerConfig{JoinToken: join, APIToken: api}, log),
		ReadHeaderTimeout: 10 * time.Second}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	log.Info("flamed serving", "listen", ln.Addr().String(), "epoch", svc.Epoch().String(), "pid", os.Getpid())
	defer startMetrics(*metricsListen, svc, log)()
	go svc.RunReaper(ctx, *reaperEvery)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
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
		return err
	}
}
