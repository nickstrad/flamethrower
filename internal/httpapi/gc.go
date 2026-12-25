package httpapi

import (
	"context"
	"net/http"
)

// GCReport answers GET /v1/gc: what offline GC would delete (PLAN.md slice 7). Deleting
// is `flamed gc --delete`, offline only.
type GCReport struct {
	LosingAttempts []string `json:"losing_attempt_files"`
	OldAttempts    []string `json:"old_epoch_attempt_files"`
	Blobs          []string `json:"unreachable_blobs"`
	Bytes          int64    `json:"bytes"`
	KeptSpecs      int      `json:"kept_specs"`
	KeptResults    int      `json:"kept_results"`
	KeptManifests  int      `json:"kept_manifests"`
	KeptWinners    int      `json:"kept_winners"`
	KeptFinal      int      `json:"kept_final_attempts"`
	KeptBlobs      int      `json:"kept_blobs"`
}

func (s *Server) gcReport(ctx context.Context, _ *http.Request) (any, error) {
	p, err := s.svc.PlanGC(ctx)
	if err != nil {
		return nil, err
	}
	return GCReport{LosingAttempts: nonNil(p.LosingAttempts), OldAttempts: nonNil(p.OldAttempts), Blobs: nonNil(p.Blobs),
		Bytes: p.Bytes, KeptSpecs: p.KeptSpecs, KeptResults: p.KeptResults, KeptManifests: p.KeptManifests,
		KeptWinners: p.KeptWinners, KeptFinal: p.KeptFinal, KeptBlobs: p.KeptBlobs}, nil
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
