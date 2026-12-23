// Package telemetry is the telemetry adapter (CODING-APPROACH.md section 6): it reads the
// control plane's plain snapshots and exports them through the OpenTelemetry Go SDK and
// its Prometheus exporter. Only this package and cmd/ import either. It is optional: it
// reads, never blocks a request, and a failed read costs one scrape its values.
//
// Labels are bounded sets only (state, reason, arch). Job, attempt and node IDs never
// become labels.
package telemetry

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/attribute"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/nickstrad/flamethrower/internal/control"
)

// Source reads a snapshot. On error the snapshot holds the in-process counters only.
type Source func(context.Context) (control.Snapshot, error)

// readTimeout bounds the snapshot read behind one scrape.
const readTimeout = 2 * time.Second

// Exporter serves the control plane's metrics in the Prometheus text format.
type Exporter struct {
	provider *sdkmetric.MeterProvider
	handler  http.Handler
}

// New builds an exporter over its own registry. Each scrape reads source once.
func New(source Source, log *slog.Logger) (*Exporter, error) {
	reg := prometheus.NewRegistry()
	reader, err := otelprom.New(otelprom.WithRegisterer(reg), otelprom.WithoutScopeInfo(), otelprom.WithoutTargetInfo())
	if err != nil {
		return nil, fmt.Errorf("telemetry: prometheus exporter: %w", err)
	}
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	if err := register(provider.Meter("github.com/nickstrad/flamethrower"), source, log); err != nil {
		return nil, fmt.Errorf("telemetry: instruments: %w", err)
	}
	h := promhttp.HandlerFor(reg, promhttp.HandlerOpts{MaxRequestsInFlight: 4})
	return &Exporter{provider: provider, handler: h}, nil
}

// Handler serves GET /metrics.
func (e *Exporter) Handler() http.Handler { return e.handler }

// Shutdown flushes and stops the SDK.
func (e *Exporter) Shutdown(ctx context.Context) error { return e.provider.Shutdown(ctx) }

func register(m metric.Meter, source Source, log *slog.Logger) error {
	var errs []error
	gauge := func(name, help string, opts ...metric.Int64ObservableGaugeOption) metric.Int64ObservableGauge {
		g, err := m.Int64ObservableGauge(name, append(opts, metric.WithDescription(help))...)
		errs = append(errs, err)
		return g
	}
	counter := func(name, help string) metric.Int64ObservableCounter {
		c, err := m.Int64ObservableCounter(name, metric.WithDescription(help))
		errs = append(errs, err)
		return c
	}
	up := gauge("flame.snapshot.up", "1 when the last read of the control plane's state succeeded")
	jobs := gauge("flame.jobs", "Jobs by state")
	depth := gauge("flame.queue.depth", "PENDING jobs")
	age, err := m.Float64ObservableGauge("flame.queue.age", metric.WithUnit("s"),
		metric.WithDescription("Seconds since the oldest PENDING job was accepted"))
	errs = append(errs, err)
	running := gauge("flame.attempts.running", "Live (leased or running) attempts")
	nodes := gauge("flame.nodes", "Nodes by state and architecture")
	completions := counter("flame.completions", "Attempt ends by outcome reason since flamed started")
	ticks := counter("flame.reaper.ticks", "Reaper passes since flamed started")
	failed := counter("flame.reaper.errors", "Reaper passes that returned an error")
	for _, err := range errs {
		if err != nil {
			return err
		}
	}

	_, err = m.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		rctx, cancel := context.WithTimeout(ctx, readTimeout)
		defer cancel()
		s, err := source(rctx)
		for reason, n := range s.Completions {
			o.ObserveInt64(completions, int64(n), metric.WithAttributes(attribute.String("reason", reason)))
		}
		o.ObserveInt64(ticks, int64(s.ReaperTicks))
		o.ObserveInt64(failed, int64(s.ReaperErrors))
		if err != nil {
			// No stale or invented values: the state gauges are left out of this scrape.
			log.Warn("metrics snapshot", "err", err)
			o.ObserveInt64(up, 0)
			return nil
		}
		o.ObserveInt64(up, 1)
		for state, n := range s.Jobs {
			o.ObserveInt64(jobs, int64(n), metric.WithAttributes(attribute.String("state", string(state))))
		}
		o.ObserveInt64(depth, int64(s.QueueDepth))
		o.ObserveFloat64(age, s.QueueAge.Seconds())
		o.ObserveInt64(running, int64(s.Running))
		for class, n := range s.Nodes {
			o.ObserveInt64(nodes, int64(n), metric.WithAttributes(
				attribute.String("state", string(class.State)), attribute.String("arch", class.Arch)))
		}
		return nil
	}, up, jobs, depth, age, running, nodes, completions, ticks, failed)
	return err
}
