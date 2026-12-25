package httpapi

import (
	"context"
	"net/http"

	"github.com/nickstrad/flamethrower/internal/control"
)

// GCReport answers GET /v1/gc: what offline GC would delete (PLAN.md slice 7). Deleting
// is `flamed gc --delete`, offline only. The three listings together name at most
// control.MaxListed (500) keys, filled in the order below; Truncated says keys were left
// out. The counts and Bytes are of the whole plan, listed or not.
type GCReport struct {
	LosingAttempts []string `json:"losing_attempt_files"`
	OldAttempts    []string `json:"old_epoch_attempt_files"`
	Blobs          []string `json:"unreachable_blobs"`
	LosingCount    int      `json:"losing_attempt_file_count"`
	OldCount       int      `json:"old_epoch_attempt_file_count"`
	BlobCount      int      `json:"unreachable_blob_count"`
	Truncated      bool     `json:"truncated"`
	Bytes          int64    `json:"bytes"`
	KeptSpecs      int      `json:"kept_specs"`
	KeptResults    int      `json:"kept_results"`
	KeptManifests  int      `json:"kept_manifests"`
	KeptWinners    int      `json:"kept_winners"`
	KeptBlobs      int      `json:"kept_blobs"`
}

func (s *Server) gcReport(ctx context.Context, _ *http.Request) (any, error) {
	p, err := s.svc.PlanGC(ctx)
	if err != nil {
		return nil, err
	}
	return gcReport(p, control.MaxListed), nil
}

// gcReport is the plan as the API shows it, naming at most max keys.
func gcReport(p control.GCPlan, max int) GCReport {
	out := GCReport{LosingCount: len(p.LosingAttempts), OldCount: len(p.OldAttempts), BlobCount: len(p.Blobs),
		Bytes: p.Bytes, KeptSpecs: p.KeptSpecs, KeptResults: p.KeptResults, KeptManifests: p.KeptManifests,
		KeptWinners: p.KeptWinners, KeptBlobs: p.KeptBlobs}
	left := max
	take := func(keys []string) []string {
		n := min(len(keys), left)
		left -= n
		out.Truncated = out.Truncated || n < len(keys)
		return nonNil(keys[:n:n])
	}
	out.LosingAttempts, out.OldAttempts, out.Blobs = take(p.LosingAttempts), take(p.OldAttempts), take(p.Blobs)
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// GC fetches the GC report.
func (c *Client) GC(ctx context.Context) (GCReport, error) {
	var out GCReport
	err := c.do(ctx, "GET", "/v1/gc", nil, &out)
	return out, err
}
