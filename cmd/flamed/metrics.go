package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/telemetry"
)

// startMetrics serves GET /metrics on its own listener. Telemetry is optional
// (CODING-APPROACH.md section 5): any failure is logged and flamed serves on without it.
// The returned function stops the listener and flushes the exporter.
func startMetrics(addr string, svc *control.Service, log *slog.Logger) (stop func()) {
	none := func() {}
	if addr == "" {
		return none
	}
	exp, err := telemetry.New(svc.Snapshot, log)
	if err != nil {
		log.Warn("metrics disabled", "err", err)
		return none
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Warn("metrics disabled: cannot listen", "listen", addr, "err", err)
		return none
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", exp.Handler())
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Warn("metrics server stopped", "err", err)
		}
	}()
	log.Info("metrics serving", "listen", ln.Addr().String())
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Warn("metrics shutdown", "err", err)
		}
		<-done
		if err := exp.Shutdown(ctx); err != nil {
			log.Warn("metrics flush", "err", err)
		}
	}
}
