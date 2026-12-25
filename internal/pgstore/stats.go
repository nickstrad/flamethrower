package pgstore

import (
	"context"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/pgstore/db"
)

// Stats counts what a control.Snapshot reports.
func (s *Store) Stats(ctx context.Context, maxLive int) (control.StoreStats, error) {
	var out control.StoreStats
	err := s.tx(ctx, func(q *db.Queries) error {
		out = control.StoreStats{Jobs: map[domain.JobState]int{}, Nodes: map[control.NodeClass]int{}}
		counts, err := q.StateCounts(ctx)
		if err != nil {
			return err
		}
		for _, c := range counts {
			if c.Kind == "node" {
				out.Nodes[control.NodeClass{State: control.NodeState(c.State), Arch: c.Arch}] = int(c.N)
				continue
			}
			out.Jobs[domain.JobState(c.State)] = int(c.N)
			if c.State == string(domain.JobPending) {
				out.OldestPending = tsp(c.Oldest)
			}
		}
		usage, err := q.NodeUsage(ctx)
		if err != nil {
			return err
		}
		for _, u := range usage {
			out.Usage = append(out.Usage, control.NodeUsage{NodeID: mustNode(u.NodeID), Attempts: int(u.Attempts),
				Used: control.Capacity{VCPUs: int(u.Vcpus), MemMiB: int(u.MemMib), DiskMiB: int(u.DiskMib)}})
		}
		live, err := q.LiveAttempts(ctx, int32(maxLive))
		if err != nil {
			return err
		}
		out.Live = attemptRows(live)
		return nil
	})
	return out, err
}

// PruneEvents deletes up to limit old events of jobs that are gone or long terminal.
func (s *Store) PruneEvents(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	var n int64
	err := s.tx(ctx, func(q *db.Queries) (err error) {
		n, err = q.PruneEvents(ctx, db.PruneEventsParams{Cutoff: ts(cutoff), Lim: int32(limit)})
		return err
	})
	return int(n), err
}

// CapEvents deletes up to limit events from the middle of over-long job histories.
func (s *Store) CapEvents(ctx context.Context, keep, limit int) (int, error) {
	var n int64
	err := s.tx(ctx, func(q *db.Queries) (err error) {
		n, err = q.CapEvents(ctx, db.CapEventsParams{Keep: int64(keep), Lim: int32(limit)})
		return err
	})
	return int(n), err
}
