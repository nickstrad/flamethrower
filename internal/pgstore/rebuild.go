package pgstore

import (
	"context"
	"fmt"
	"hash/fnv"
	"sync"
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

// Lock is a held maintenance lock. The lock lives on one Postgres session; if that
// session ends (Postgres restarts, the connection drops, an operator terminates the
// backend) the lock is gone with it and nothing else notices, so a holder must call
// Check periodically and stop when it fails (Fable review finding 4).
type Lock struct {
	s    *Store
	conn *pgxpool.Conn
	pid  int32
	mode string // "ShareLock" or "ExclusiveLock" in pg_locks
	once sync.Once
}

// PID is the Postgres backend holding the lock (for tests and logs).
func (l *Lock) PID() int32 { return l.pid }

// Check proves the lock is still held: the same backend answers and pg_locks shows the
// advisory lock granted to it in the mode taken. Any error means the lock may be lost.
func (l *Lock) Check(ctx context.Context) error {
	key := l.s.lockKey()
	var pid int32
	var held bool
	err := l.conn.QueryRow(ctx, `SELECT pg_backend_pid(), EXISTS (SELECT 1 FROM pg_locks
		WHERE locktype = 'advisory' AND pid = pg_backend_pid() AND granted AND mode = $3
		  AND classid = $1::oid AND objid = $2::oid AND objsubid = 1)`,
		uint32(uint64(key)>>32), uint32(uint64(key)), l.mode).Scan(&pid, &held)
	switch {
	case err != nil:
		return fmt.Errorf("pgstore: maintenance lock lost: %w: %v", domain.ErrInfrastructure, err)
	case pid != l.pid:
		return fmt.Errorf("pgstore: maintenance lock lost: %w: backend %d replaced by %d", domain.ErrInfrastructure, l.pid, pid)
	case !held:
		return fmt.Errorf("pgstore: maintenance lock lost: %w: backend %d no longer holds it", domain.ErrInfrastructure, pid)
	}
	return nil
}

// Watch checks the lock every interval until ctx ends (returning nil) or a check fails
// (returning its error).
func (l *Lock) Watch(ctx context.Context, every time.Duration) error {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := l.Check(cctx)
		cancel()
		if err != nil && ctx.Err() == nil {
			return err
		}
	}
}

// Release gives the lock up. Safe to call twice.
func (l *Lock) Release() {
	l.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := l.conn.Exec(ctx, "SELECT pg_advisory_unlock_all()"); err != nil {
			// Closing the session releases every advisory lock it holds.
			_ = l.conn.Conn().Close(ctx)
		}
		l.conn.Release()
	})
}

func (s *Store) holdLock(ctx context.Context, fn, mode string) (*Lock, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("pgstore: lock: %w: %v", domain.ErrInfrastructure, err)
	}
	var ok bool
	var pid int32
	if err := conn.QueryRow(ctx, "SELECT "+fn+"($1), pg_backend_pid()", s.lockKey()).Scan(&ok, &pid); err != nil {
		conn.Release()
		return nil, fmt.Errorf("pgstore: lock: %w: %v", domain.ErrInfrastructure, err)
	}
	if !ok {
		conn.Release()
		return nil, nil
	}
	return &Lock{s: s, conn: conn, pid: pid, mode: mode}, nil
}

// ErrLocked means the maintenance lock is held in the other mode.
var ErrLocked = fmt.Errorf("%w: maintenance lock held", domain.ErrConflict)

// HoldServeLock takes the maintenance lock shared for a serving flamed's life.
func (s *Store) HoldServeLock(ctx context.Context) (*Lock, error) {
	l, err := s.holdLock(ctx, "pg_try_advisory_lock_shared", "ShareLock")
	if err == nil && l == nil {
		return nil, fmt.Errorf("%w: flamed gc --delete is running", ErrLocked)
	}
	return l, err
}

// HoldMaintenanceLock takes the maintenance lock exclusively; it fails while any flamed
// serves.
func (s *Store) HoldMaintenanceLock(ctx context.Context) (*Lock, error) {
	l, err := s.holdLock(ctx, "pg_try_advisory_lock", "ExclusiveLock")
	if err == nil && l == nil {
		return nil, fmt.Errorf("%w: a flamed is serving this database; stop it first", ErrLocked)
	}
	return l, err
}
