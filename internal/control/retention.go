package control

// Bounded job_events retention (PLAN.md section 3.2): job_events is a debugging aid, so
// the reaper keeps it from growing without limit.

import (
	"context"
	"sync"
	"time"
)

// pruneBatch bounds the events one delete statement removes.
const pruneBatch = 1000

type pruneState struct {
	mu   sync.Mutex
	next time.Time
}

// pruneEvents deletes the events of jobs terminal for longer than the retention, and
// the middle of any job's history past the per-job cap. It runs at most once per
// EventsSweep, except that a full batch runs again at the next tick.
func (s *Service) pruneEvents(ctx context.Context, now time.Time) error {
	if s.cfg.EventsRetention <= 0 && s.cfg.EventsKeep <= 0 {
		return nil
	}
	s.prune.mu.Lock()
	defer s.prune.mu.Unlock()
	if now.Before(s.prune.next) {
		return nil
	}
	more := false
	if s.cfg.EventsRetention > 0 {
		n, err := s.store.PruneEvents(ctx, now.Add(-s.cfg.EventsRetention), pruneBatch)
		if err != nil {
			return err
		}
		more = n >= pruneBatch
	}
	if s.cfg.EventsKeep > 0 {
		n, err := s.store.CapEvents(ctx, s.cfg.EventsKeep, pruneBatch)
		if err != nil {
			return err
		}
		more = more || n >= pruneBatch
	}
	if !more {
		s.prune.next = now.Add(s.cfg.EventsSweep)
	}
	return nil
}
