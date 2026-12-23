// Package preflight checks that a host can run Flamethrower (PLAN.md slice 0): KVM, the
// pinned Firecracker pair and guest images by digest, cgroup v2 with cgroup.kill, the
// host-wide slot locks, the launcher qualification on the job path, and (optionally)
// Postgres and the object store. Each row is PASS, FAIL or PENDING with its evidence.
package preflight

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Status of one row.
const (
	Pass    = "PASS"
	Fail    = "FAIL"
	Pending = "PENDING"
	Info    = "INFO"
)

// Row is one check.
type Row struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Evidence string `json:"evidence"`
	Leg      string `json:"leg,omitempty"` // for PENDING rows: what did not run
}

// Report is the whole preflight.
type Report struct {
	Host    string `json:"host"`
	Arch    string `json:"arch"`
	Rows    []Row  `json:"rows"`
	Verdict string `json:"verdict"`
	Elapsed string `json:"elapsed"`
}

// Finish computes the verdict: PASS only if every row passed (INFO rows are ignored);
// FAIL if any failed; otherwise PENDING naming the legs that did not run.
func (r *Report) Finish(start time.Time) {
	var pend []string
	fail := false
	for _, row := range r.Rows {
		switch row.Status {
		case Fail:
			fail = true
		case Pending:
			pend = append(pend, row.Leg)
		}
	}
	switch {
	case fail:
		r.Verdict = "FAIL"
	case len(pend) > 0:
		r.Verdict = "PENDING (" + strings.Join(pend, ", ") + ")"
	default:
		r.Verdict = "PASS"
	}
	r.Elapsed = time.Since(start).Round(time.Millisecond).String()
}

func (r *Report) add(name, status, evidence string) {
	r.Rows = append(r.Rows, Row{Name: name, Status: status, Evidence: evidence})
}

func (r *Report) pending(name, leg, evidence string) {
	r.Rows = append(r.Rows, Row{Name: name, Status: Pending, Evidence: evidence, Leg: leg})
}

// FileSHA256 hashes a file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ReadPins reads KEY=VALUE lines (images/pins.env), no shell expansion.
func ReadPins(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	m := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			m[k] = v
		}
	}
	return m, sc.Err()
}

// DigestRow checks a file against a pinned digest.
func (r *Report) DigestRow(name, path, want string) {
	if path == "" {
		r.pending(name, name, "no path given")
		return
	}
	got, err := FileSHA256(path)
	switch {
	case err != nil:
		r.add(name, Fail, fmt.Sprintf("%s: %v", path, err))
	case want == "":
		r.add(name, Pending, fmt.Sprintf("%s sha256:%s, no pin to compare with", path, got))
		r.Rows[len(r.Rows)-1].Leg = name + " pin"
	case got != want:
		r.add(name, Fail, fmt.Sprintf("%s sha256:%s, pinned sha256:%s", path, got, want))
	default:
		r.add(name, Pass, fmt.Sprintf("%s sha256:%s matches the pin", path, got))
	}
}

// Ctx is a helper alias for timeouts.
func withTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), d)
}
