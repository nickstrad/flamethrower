package pgstore

import (
	"context"
	"fmt"
	"hash/fnv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/pgstore/db"
)

// RebuildJob writes one job of the projection rebuilt from the bucket (PLAN.md 3.2, I10):
// the spec-derived row as PENDING, then, if the job has a result, the result's terminal
// state. Existing rows are left alone, so a second rebuild changes nothing.
func (s *Store) RebuildJob(ctx context.Context, row control.JobRow, res *domain.Result, resBytes []byte) (inserted, decided bool, err error) {
	err = s.tx(ctx, func(q *db.Queries) error {
		inserted, decided = false, false
		n, err := q.InsertJob(ctx, insertParams(row, domain.JobPending, nil))
		if err != nil {
			return err
		}
		inserted = n == 1
		if res == nil {
			return nil
		}
		var winner *string
		if res.WinningAttempt != nil {
			w := res.WinningAttempt.String()
			winner = &w
		}
		reason := res.Reason
		k, err := q.RebuildTerminal(ctx, db.RebuildTerminalParams{JobID: row.JobID.String(), ToState: string(res.State),
			Decision: resBytes, Reason: &reason, Winner: winner, ExitCode: res.ExitCode, DecidedAt: ts(res.DecidedAt)})
		decided = k == 1
		return err
	})
	return inserted, decided, err
}

// The maintenance lock (PLAN.md slice 7, B7): a serving flamed holds it shared; a
// destructive `flamed gc --delete` holds it exclusively, so neither runs beside the other.
// The key is derived from the schema, so test schemas in one database do not collide.
func (s *Store) lockKey() int64 {
	h := fnv.New64a()
	h.Write([]byte("flamethrower-maintenance:" + s.cfg.Schema))
	return int64(h.Sum64() >> 1)
}

func (s *Store) holdLock(ctx context.Context, fn string) (func(), error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("pgstore: lock: %w: %v", domain.ErrInfrastructure, err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT "+fn+"($1)", s.lockKey()).Scan(&ok); err != nil {
		conn.Release()
		return nil, fmt.Errorf("pgstore: lock: %w: %v", domain.ErrInfrastructure, err)
	}
	if !ok {
		conn.Release()
		return nil, nil
	}
	return releaser(conn), nil
}

func releaser(conn *pgxpool.Conn) func() {
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(ctx, "SELECT pg_advisory_unlock_all()"); err != nil {
			// Closing the session releases every advisory lock it holds.
			_ = conn.Conn().Close(ctx)
		}
		conn.Release()
	}
}

// ErrLocked means the maintenance lock is held in the other mode.
var ErrLocked = fmt.Errorf("%w: maintenance lock held", domain.ErrConflict)

// HoldServeLock takes the maintenance lock shared for a serving flamed's life.
func (s *Store) HoldServeLock(ctx context.Context) (func(), error) {
	rel, err := s.holdLock(ctx, "pg_try_advisory_lock_shared")
	if err == nil && rel == nil {
		return nil, fmt.Errorf("%w: flamed gc --delete is running", ErrLocked)
	}
	return rel, err
}

// HoldMaintenanceLock takes the maintenance lock exclusively; it fails while any flamed
// serves.
func (s *Store) HoldMaintenanceLock(ctx context.Context) (func(), error) {
	rel, err := s.holdLock(ctx, "pg_try_advisory_lock")
	if err == nil && rel == nil {
		return nil, fmt.Errorf("%w: a flamed is serving this database; stop it first", ErrLocked)
	}
	return rel, err
}
