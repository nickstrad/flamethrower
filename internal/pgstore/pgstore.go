// Package pgstore is the Postgres adapter: it implements control.Store with pgx, sqlc
// queries and goose migrations. Only this package imports pgx. Every method is one short
// transaction with no network call other than Postgres; locks are taken in the order
// node, job, attempt (CODING-APPROACH.md section 7).
package pgstore

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/pgstore/db"
)

//go:embed migrations/*.sql
var migrations embed.FS

// SchemaVersion is the newest migration this binary knows.
const SchemaVersion = 3

// Config configures the pool.
type Config struct {
	URL              string
	Schema           string // optional search_path (tests use one schema each)
	MaxConns         int32
	AcquireTimeout   time.Duration
	StatementTimeout time.Duration
}

// Store implements control.Store.
type Store struct {
	pool *pgxpool.Pool
	cfg  Config
}

var _ control.Store = (*Store)(nil)

// Open connects. It does not migrate.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	pc, err := pgxpool.ParseConfig(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("pgstore: parse url: %w", domain.ErrValidation)
	}
	if cfg.MaxConns == 0 {
		cfg.MaxConns = 16
	}
	if cfg.StatementTimeout == 0 {
		cfg.StatementTimeout = 10 * time.Second
	}
	if cfg.AcquireTimeout == 0 {
		cfg.AcquireTimeout = 5 * time.Second
	}
	pc.MaxConns = cfg.MaxConns
	pc.ConnConfig.RuntimeParams["statement_timeout"] = fmt.Sprint(cfg.StatementTimeout.Milliseconds())
	if cfg.Schema != "" {
		pc.ConnConfig.RuntimeParams["search_path"] = cfg.Schema
	}
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, fmt.Errorf("pgstore: connect: %w: %v", domain.ErrInfrastructure, err)
	}
	return &Store{pool: pool, cfg: cfg}, nil
}

// Schema is the schema this store's connections use ("" for the default search_path). A
// test that holds a row lock from a connection of its own needs it to name the table.
func (s *Store) Schema() string { return s.cfg.Schema }

// Close closes the pool.
func (s *Store) Close() { s.pool.Close() }

// Ping checks the connection.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.pool.Ping(ctx); err != nil {
		return fmt.Errorf("pgstore: ping: %w: %v", domain.ErrInfrastructure, err)
	}
	return nil
}

func (s *Store) sqlDB() *sql.DB { return stdlib.OpenDBFromPool(s.pool) }

// Migrate applies the embedded migrations (flamed migrate).
func (s *Store) Migrate(ctx context.Context) error {
	if s.cfg.Schema != "" {
		if _, err := s.pool.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+pgx.Identifier{s.cfg.Schema}.Sanitize()); err != nil {
			return fmt.Errorf("pgstore: create schema: %w", err)
		}
	}
	d := s.sqlDB()
	defer d.Close()
	goose.SetBaseFS(migrations)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	if err := goose.UpContext(ctx, d, "migrations"); err != nil {
		return fmt.Errorf("pgstore: migrate: %w", err)
	}
	return nil
}

// CheckSchema refuses a schema this binary does not know (flamed start).
func (s *Store) CheckSchema(ctx context.Context) error {
	d := s.sqlDB()
	defer d.Close()
	goose.SetBaseFS(migrations)
	goose.SetLogger(goose.NopLogger())
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	v, err := goose.GetDBVersionContext(ctx, d)
	if err != nil {
		return fmt.Errorf("pgstore: schema version: %w", err)
	}
	if v != SchemaVersion {
		return fmt.Errorf("pgstore: schema version %d, this binary knows %d (run flamed migrate)", v, SchemaVersion)
	}
	return nil
}

// DropSchema removes a test schema.
func (s *Store) DropSchema(ctx context.Context) error {
	if s.cfg.Schema == "" {
		return errors.New("pgstore: no schema configured")
	}
	_, err := s.pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{s.cfg.Schema}.Sanitize()+" CASCADE")
	return err
}

// tx runs fn in one transaction at READ COMMITTED, named explicitly: every query here is
// written for that level (a statement that waited for a row lock sees what the holder
// committed), and the level a connection would otherwise get is the database's or the
// role's default, which an operator can set. Under REPEATABLE READ the call queued second
// behind a row lock would fail with a serialization failure (40001) instead.
// Nothing is retried: every transaction takes its locks in one order (node, then job,
// then attempt; jobs in the queue's order; D29), so a deadlock (40P01) is a bug and is
// returned as an infrastructure error, not hidden.
func (s *Store) tx(ctx context.Context, fn func(q *db.Queries) error) error {
	return wrap(pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted},
		func(t pgx.Tx) error { return fn(db.New(t)) }))
}

func wrap(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%w: %v", domain.ErrNotFound, err)
	}
	for _, k := range []error{domain.ErrConflict, domain.ErrNotFound, domain.ErrValidation, domain.ErrOverload, domain.ErrInfrastructure} {
		if errors.Is(err, k) {
			return err
		}
	}
	return fmt.Errorf("pgstore: %w: %v", domain.ErrInfrastructure, err)
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func tsp(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time
	return &v
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func strp(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func mustJob(s string) domain.JobID         { v, _ := domain.ParseJobID(s); return v }
func mustAttempt(s string) domain.AttemptID { v, _ := domain.ParseAttemptID(s); return v }
func mustNode(s string) domain.NodeID       { v, _ := domain.ParseNodeID(s); return v }
func mustSession(s string) domain.SessionID { v, _ := domain.ParseSessionID(s); return v }
func mustClaim(s string) domain.ClaimID     { v, _ := domain.ParseClaimID(s); return v }

func jobRow(j db.Job) control.JobRow {
	return control.JobRow{
		JobID: mustJob(j.JobID), State: domain.JobState(j.State), RequestSHA256: j.RequestSha256,
		AcceptedAt: j.AcceptedAt.Time, Spec: j.Spec, Archs: j.Archs, Requires: j.Requires,
		VCPUs: int(j.Vcpus), MemMiB: int(j.MemMib), DiskMiB: int(j.DiskMib), TimeoutS: int(j.TimeoutS),
		MaxAttempts: int(j.MaxAttempts), MaxDispatches: int(j.MaxDispatches), Charged: int(j.Charged),
		Dispatched: int(j.Dispatched), Executions: int(j.Executions), Decision: j.Decision,
		Reason: str(j.Reason), Winner: str(j.Winner), ExitCode: j.ExitCode, DecidedAt: tsp(j.DecidedAt),
		WaitReason: str(j.WaitReason),
	}
}

func attemptRow(a db.Attempt) control.AttemptRow {
	return control.AttemptRow{
		AttemptID: mustAttempt(a.AttemptID), JobID: mustJob(a.JobID), Ordinal: int(a.Ordinal),
		NodeID: mustNode(a.NodeID), SessionID: mustSession(a.SessionID), ClaimID: mustClaim(a.ClaimID),
		State: domain.AttemptState(a.State), VCPUs: int(a.Vcpus), MemMiB: int(a.MemMib), DiskMiB: int(a.DiskMib),
		GrantedAt: a.GrantedAt.Time, LeaseExpiresAt: a.LeaseExpiresAt.Time, DeadlineAt: a.DeadlineAt.Time,
		StopRequested: a.StopRequested, CommandStarted: a.CommandStarted, Settled: a.Settled,
		ExitCode: a.ExitCode, Reason: str(a.Reason),
	}
}

func nodeRow(n db.Node) control.NodeRow {
	r := control.NodeRow{
		NodeID: mustNode(n.NodeID), Name: n.Name, Arch: n.Arch, Capabilities: n.Capabilities, FCVersion: n.FcVersion,
		Capacity: control.Capacity{VCPUs: int(n.CapVcpus), MemMiB: int(n.CapMemMib), DiskMiB: int(n.CapDiskMib)},
		State:    control.NodeState(n.State), LastSeq: n.LastSeq, LastHeartbeatAt: n.LastHeartbeatAt.Time,
		DrainDeadline: tsp(n.DrainDeadline), DrainRequested: n.DrainRequested, RegisteredAt: n.RegisteredAt.Time,
	}
	if n.SessionID != nil {
		sid := mustSession(*n.SessionID)
		r.SessionID = &sid
	}
	return r
}

func event(ctx context.Context, q *db.Queries, job, attempt, node string, at time.Time, actor, from, to, reason string) error {
	return q.InsertEvent(ctx, db.InsertEventParams{
		JobID: job, AttemptID: strp(attempt), NodeID: strp(node), At: ts(at), Actor: actor,
		FromState: strp(from), ToState: to, Reason: reason,
	})
}

// ---- epoch ----

func (s *Store) Epoch(ctx context.Context) (domain.EpochID, error) {
	m, err := db.New(s.pool).GetMeta(ctx)
	if err != nil {
		return domain.EpochID{}, wrap(err)
	}
	return domain.ParseEpochID(m.EpochID)
}

// EnsureEpoch creates the epoch record of a fresh database. created reports whether this
// call started the epoch (the caller then writes epochs/<id>.json).
func (s *Store) EnsureEpoch(ctx context.Context, now time.Time, reason string) (domain.EpochID, bool, error) {
	id := domain.NewEpochID()
	var n int64
	err := s.tx(ctx, func(q *db.Queries) (err error) {
		n, err = q.InsertMeta(ctx, db.InsertMetaParams{EpochID: id.String(), StartedAt: ts(now), Reason: reason})
		return err
	})
	if err != nil {
		return domain.EpochID{}, false, err
	}
	if n == 1 {
		return id, true, nil
	}
	e, err := s.Epoch(ctx)
	return e, false, err
}

// ---- submit ----

func (s *Store) AdmitIntent(ctx context.Context, row control.JobRow, deadline, now time.Time) (*control.JobRow, error) {
	var existing *control.JobRow
	err := s.tx(ctx, func(q *db.Queries) error {
		n, err := q.InsertJob(ctx, insertParams(row, domain.JobAdmitting, &deadline))
		if err != nil {
			return err
		}
		if n == 1 {
			return event(ctx, q, row.JobID.String(), "", "", now, "flamed", "", string(domain.JobAdmitting), "submit")
		}
		j, err := q.GetJob(ctx, row.JobID.String())
		if err != nil {
			return err
		}
		r := jobRow(j)
		existing = &r
		return nil
	})
	return existing, err
}

func insertParams(row control.JobRow, state domain.JobState, deadline *time.Time) db.InsertJobParams {
	p := db.InsertJobParams{
		JobID: row.JobID.String(), State: string(state), RequestSha256: row.RequestSHA256, AcceptedAt: ts(row.AcceptedAt),
		Spec: row.Spec, Archs: row.Archs, Requires: row.Requires, Vcpus: int32(row.VCPUs), MemMib: int32(row.MemMiB),
		DiskMib: int32(row.DiskMiB), TimeoutS: int32(row.TimeoutS), MaxAttempts: int32(row.MaxAttempts),
		MaxDispatches: int32(row.MaxDispatches),
	}
	if deadline != nil {
		p.AdmitDeadline = ts(*deadline)
	}
	return p
}

// ConfirmAdmitted moves the intent to PENDING with the bucket's spec. If the intent row is
// gone (the reaper removed it, or the database is new) it inserts the job as PENDING.
func (s *Store) ConfirmAdmitted(ctx context.Context, row control.JobRow, now time.Time) error {
	return s.tx(ctx, func(q *db.Queries) error {
		n, err := q.ConfirmJobPending(ctx, db.ConfirmJobPendingParams{
			JobID: row.JobID.String(), Spec: row.Spec, AcceptedAt: ts(row.AcceptedAt), RequestSha256: row.RequestSHA256,
		})
		if err != nil {
			return err
		}
		if n == 0 {
			if n, err = q.InsertJob(ctx, insertParams(row, domain.JobPending, nil)); err != nil || n == 0 {
				return err
			}
		}
		return event(ctx, q, row.JobID.String(), "", "", now, "flamed", string(domain.JobAdmitting), string(domain.JobPending), "spec_written")
	})
}

func (s *Store) DropAdmitting(ctx context.Context, id domain.JobID, now time.Time) error {
	return s.tx(ctx, func(q *db.Queries) error {
		n, err := q.DeleteAdmitting(ctx, id.String())
		if err != nil || n == 0 {
			return err
		}
		return event(ctx, q, id.String(), "", "", now, "flamed", string(domain.JobAdmitting), "DROPPED", "no_spec")
	})
}

func (s *Store) ExpiredAdmitting(ctx context.Context, now time.Time, limit int) ([]control.JobRow, error) {
	js, err := db.New(s.pool).ExpiredAdmitting(ctx, db.ExpiredAdmittingParams{AdmitDeadline: ts(now), Limit: int32(limit)})
	if err != nil {
		return nil, wrap(err)
	}
	out := make([]control.JobRow, 0, len(js))
	for _, j := range js {
		out = append(out, jobRow(j))
	}
	return out, nil
}

// ---- reads ----

func (s *Store) GetJob(ctx context.Context, id domain.JobID) (control.JobRow, error) {
	j, err := db.New(s.pool).GetJob(ctx, id.String())
	if err != nil {
		return control.JobRow{}, wrap(err)
	}
	return jobRow(j), nil
}

func (s *Store) ListJobs(ctx context.Context, after string, limit int) ([]control.JobRow, error) {
	js, err := db.New(s.pool).ListJobs(ctx, db.ListJobsParams{JobID: after, Limit: int32(limit)})
	if err != nil {
		return nil, wrap(err)
	}
	out := make([]control.JobRow, 0, len(js))
	for _, j := range js {
		out = append(out, jobRow(j))
	}
	return out, nil
}

func (s *Store) JobAttempts(ctx context.Context, id domain.JobID) ([]control.AttemptRow, error) {
	as, err := db.New(s.pool).JobAttempts(ctx, id.String())
	if err != nil {
		return nil, wrap(err)
	}
	return attemptRows(as), nil
}

func attemptRows(as []db.Attempt) []control.AttemptRow {
	out := make([]control.AttemptRow, 0, len(as))
	for _, a := range as {
		out = append(out, attemptRow(a))
	}
	return out
}

func (s *Store) GetAttempt(ctx context.Context, id domain.AttemptID) (control.AttemptRow, error) {
	a, err := db.New(s.pool).GetAttempt(ctx, id.String())
	if err != nil {
		return control.AttemptRow{}, wrap(err)
	}
	return attemptRow(a), nil
}

func (s *Store) Events(ctx context.Context, id domain.JobID, limit int) ([]control.Event, error) {
	es, err := db.New(s.pool).JobEvents(ctx, db.JobEventsParams{JobID: id.String(), Limit: int32(limit)})
	if err != nil {
		return nil, wrap(err)
	}
	out := make([]control.Event, 0, len(es))
	for _, e := range es {
		out = append(out, control.Event{JobID: mustJob(e.JobID), AttemptID: str(e.AttemptID), NodeID: str(e.NodeID),
			At: e.At.Time, Actor: e.Actor, From: str(e.FromState), To: e.ToState, Reason: e.Reason})
	}
	return out, nil
}

func (s *Store) ListNodes(ctx context.Context) ([]control.NodeRow, error) {
	ns, err := db.New(s.pool).ListNodes(ctx)
	if err != nil {
		return nil, wrap(err)
	}
	return nodeRows(ns), nil
}

// ListNodesPage returns up to limit nodes with an ID above after, by ID.
func (s *Store) ListNodesPage(ctx context.Context, after string, limit int) ([]control.NodeRow, error) {
	ns, err := db.New(s.pool).ListNodesPage(ctx, db.ListNodesPageParams{NodeID: after, Limit: int32(limit)})
	if err != nil {
		return nil, wrap(err)
	}
	return nodeRows(ns), nil
}

// StatusNodes returns up to limit nodes for a status view: nodes with a session first,
// then by name.
func (s *Store) StatusNodes(ctx context.Context, limit int) ([]control.NodeRow, error) {
	ns, err := db.New(s.pool).StatusNodes(ctx, int32(limit))
	if err != nil {
		return nil, wrap(err)
	}
	return nodeRows(ns), nil
}

func nodeRows(ns []db.Node) []control.NodeRow {
	out := make([]control.NodeRow, 0, len(ns))
	for _, n := range ns {
		out = append(out, nodeRow(n))
	}
	return out
}
