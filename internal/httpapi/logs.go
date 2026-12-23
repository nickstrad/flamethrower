package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// LogSegmentDTO is one uploaded console segment.
type LogSegmentDTO struct {
	Seq int       `json:"seq"`
	Get SignedDTO `json:"get"`
}

// LogSegmentsResponse answers GET /v1/jobs/{job_id}/attempts/{attempt_id}/logs?after=N.
type LogSegmentsResponse struct {
	Segments []LogSegmentDTO `json:"segments"`
}

func (s *Server) logSegments(ctx context.Context, r *http.Request) (any, error) {
	id, err := pathJob(r)
	if err != nil {
		return nil, err
	}
	aid, err := pathAttempt(r)
	if err != nil {
		return nil, err
	}
	after := 0
	if v := r.URL.Query().Get("after"); v != "" {
		if after, err = strconv.Atoi(v); err != nil || after < 0 {
			return nil, domain.ErrValidation
		}
	}
	segs, err := s.svc.LogSegments(ctx, id, aid, after)
	if err != nil {
		return nil, err
	}
	out := LogSegmentsResponse{Segments: []LogSegmentDTO{}}
	for _, sg := range segs {
		out.Segments = append(out.Segments, LogSegmentDTO{Seq: sg.Seq, Get: signedDTO(sg.Get)})
	}
	return out, nil
}

// LogSegments lists an attempt's uploaded segments above `after`.
func (c *Client) LogSegments(ctx context.Context, id domain.JobID, aid domain.AttemptID, after int) ([]LogSegmentDTO, error) {
	var out LogSegmentsResponse
	err := c.do(ctx, "GET", "/v1/jobs/"+id.String()+"/attempts/"+aid.String()+"/logs?after="+strconv.Itoa(after), nil, &out)
	return out.Segments, err
}
