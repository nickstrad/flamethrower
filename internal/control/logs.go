package control

import (
	"context"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// LogSegment is one uploaded console segment of an attempt with a signed GET.
type LogSegment struct {
	Seq int
	Get Signed
}

// LogSegments lists an attempt's uploaded log segments numbered above `after`, in order,
// for live following (PLAN.md slice 6). The attempt must belong to the job.
func (s *Service) LogSegments(ctx context.Context, id domain.JobID, aid domain.AttemptID, after int) ([]LogSegment, error) {
	a, err := s.store.GetAttempt(ctx, aid)
	if err != nil {
		return nil, err
	}
	if a.JobID != id {
		return nil, errf(domain.ErrNotFound, "attempt %s is not an attempt of job %s", aid, id)
	}
	prefix := domain.AttemptPrefix(id, aid) + "log/"
	start := ""
	if after > 0 {
		k, err := domain.LogSegmentKey(id, aid, after)
		if err != nil {
			return nil, err
		}
		start = k.String()
	}
	var out []LogSegment
	for len(out) < 500 {
		items, next, err := s.obj.List(ctx, prefix, start, 200)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			k, err := domain.ParseKey(it.Key)
			if err != nil || k.Kind != domain.KeyLogSegment {
				continue
			}
			sg, err := s.obj.PresignGet(ctx, it.Key, s.cfg.SignedTTL)
			if err != nil {
				return nil, err
			}
			out = append(out, LogSegment{Seq: k.LogSeq, Get: sg})
		}
		if next == "" || len(items) == 0 {
			break
		}
		start = next
	}
	return out, nil
}
