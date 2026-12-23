// Story: GET /metrics shows the snapshot's numbers, and a store that cannot be read
// costs a scrape its state gauges, never the scrape.
//
// What these tests prove: each gauge and counter appears under its Prometheus name with
// the snapshot's value; the only labels are state, reason and arch; on a failed read the
// endpoint still answers 200 with the in-process counters and flame_snapshot_up 0.
// How they probe: an httptest server over the exporter's handler, fed by a fake source.
// What they do not prove: that the source is right (control's tests do), or anything
// about a Prometheus server scraping it.
package telemetry

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
)

func scrape(t *testing.T, source Source) string {
	t.Helper()
	e, err := New(source, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := e.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	srv := httptest.NewServer(e.Handler())
	t.Cleanup(srv.Close)
	resp, err := http.Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, err %v", resp.StatusCode, err)
	}
	return string(b)
}

func wantLines(t *testing.T, body string, lines ...string) {
	t.Helper()
	have := strings.Split(body, "\n")
	for _, l := range lines {
		if !slices.Contains(have, l) {
			t.Errorf("missing %q in:\n%s", l, body)
		}
	}
}

var sample = control.Snapshot{
	Jobs:       map[domain.JobState]int{domain.JobPending: 3, domain.JobRunning: 2},
	QueueDepth: 3, QueueAge: 1500 * time.Millisecond, Running: 2,
	Nodes:       map[control.NodeClass]int{{State: control.NodeActive, Arch: "arm64"}: 4},
	Completions: map[string]uint64{"ok": 7, "lost": 1}, ReaperTicks: 9, ReaperErrors: 2,
}

func TestMetricsExposeTheSnapshot(t *testing.T) {
	body := scrape(t, func(context.Context) (control.Snapshot, error) { return sample, nil })
	wantLines(t, body,
		`flame_snapshot_up 1`,
		`flame_jobs{state="PENDING"} 3`,
		`flame_jobs{state="RUNNING"} 2`,
		`flame_queue_depth 3`,
		`flame_queue_age_seconds 1.5`,
		`flame_attempts_running 2`,
		`flame_nodes{arch="arm64",state="ACTIVE"} 4`,
		`flame_completions_total{reason="ok"} 7`,
		`flame_completions_total{reason="lost"} 1`,
		`flame_reaper_ticks_total 9`,
		`flame_reaper_errors_total 2`,
	)
	for _, m := range regexp.MustCompile(`(\w+)="`).FindAllStringSubmatch(body, -1) {
		if !slices.Contains([]string{"state", "reason", "arch"}, m[1]) {
			t.Errorf("label %q", m[1])
		}
	}
}

func TestMetricsWhenTheStoreIsDown(t *testing.T) {
	body := scrape(t, func(context.Context) (control.Snapshot, error) {
		return control.Snapshot{Completions: map[string]uint64{"ok": 7}, ReaperTicks: 9}, errors.New("down")
	})
	wantLines(t, body, `flame_snapshot_up 0`, `flame_completions_total{reason="ok"} 7`, `flame_reaper_ticks_total 9`)
	if strings.Contains(body, "flame_queue_depth ") {
		t.Errorf("state gauges invented after a failed read:\n%s", body)
	}
}
