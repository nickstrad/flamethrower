// Story: a heartbeat and a call that decides or charges the same job arrive together, and
// neither may deadlock the other; they simply queue behind the job row.
//
// What these tests prove (D29, PLAN.md sections 2.4 and 13.1; I8: an execution is counted
// once whichever call records it): Heartbeat takes the job lock before any attempt lock,
// like every other path. With the job row held by a third transaction (the barrier), a
// cancel, a Complete of a failure outcome or a Complete of a success outcome queues on the
// job first and a heartbeat naming the same attempt as started and held queues second (and
// the other way round); when the barrier lets go, both calls return without error, the
// heartbeat is accepted, the job ends where the counterpart call puts it and the command's
// execution is counted exactly once. Before D29 the heartbeat locked the attempt first:
// in the order "counterpart first" it then held the attempt while waiting for the job,
// the counterpart held the job while waiting for the attempt, and Postgres broke the
// deadlock by aborting one (hidden by a retry, which is gone: pgstore's tx retries
// nothing). The mutation `heartbeat-locks-attempt-first` in
// agent_work/scripts/model-mutations.sh removes the job lock from Heartbeat and this test
// catches it with a 40P01 from one of the two calls.
// The store's transactions name their isolation level, READ COMMITTED, the level every
// query here was written for: the same interleavings are run against a store whose
// connections default to REPEATABLE READ (as a database or a role may be set to), where
// a transaction left on the default would fail the call queued second with a
// serialization failure (40001) instead of letting it see the first one's work. Nothing
// retries either error.
// How they probe: real Service and real Postgres; a pgx connection of the test's own
// holds `SELECT ... FOR UPDATE` on the job row, and pg_locks is polled until the expected
// number of transactions wait on that row, so the interleaving is forced, not raced.
// What they do not prove: orders with more than two parties (the concurrent families run
// them, and since D29 a deadlock there fails the family instead of being retried), or
// Release against Heartbeat (both start with the same node's row lock, so they never
// overlap).
// Skips unless FLAME_TEST_PG_URL is set.
package control_test

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

// jobBarrier holds the row lock of one job from a transaction of its own.
type jobBarrier struct {
	t      *testing.T
	conn   *pgx.Conn
	tx     pgx.Tx
	xid    int64
	schema string
}

func holdJob(t *testing.T, ctx context.Context, url string, e *env, job domain.JobID) *jobBarrier {
	t.Helper()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	b := &jobBarrier{t: t, conn: conn, tx: tx, schema: pgx.Identifier{e.pg.Schema()}.Sanitize()}
	if err := tx.QueryRow(ctx, "SELECT txid_current() FROM "+b.schema+".jobs WHERE job_id = $1 FOR UPDATE", job.String()).Scan(&b.xid); err != nil {
		t.Fatalf("lock the job row: %v", err)
	}
	return b
}

// waiters counts the transactions waiting for the held job row: the first waits on the
// holder's transaction, later ones on the row's tuple lock.
func (b *jobBarrier) waiters(ctx context.Context, admin *pgx.Conn) int {
	b.t.Helper()
	var n int
	err := admin.QueryRow(ctx, `SELECT count(DISTINCT pid) FROM pg_locks WHERE NOT granted AND (
		(locktype = 'transactionid' AND transactionid::text = $1::text)
		OR (locktype = 'tuple' AND relation = to_regclass($2)))`, fmt.Sprint(b.xid), b.schema+".jobs").Scan(&n)
	if err != nil {
		b.t.Fatalf("pg_locks: %v", err)
	}
	return n
}

func (b *jobBarrier) waitFor(ctx context.Context, admin *pgx.Conn, want int) {
	b.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for b.waiters(ctx, admin) < want {
		if time.Now().After(deadline) {
			b.t.Fatalf("%d transactions wait on the job row after 10 s; want %d", b.waiters(ctx, admin), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// withIsolationDefault is the test database's URL with default_transaction_isolation set
// for every connection made from it, as ALTER DATABASE or ALTER ROLE would set it.
func withIsolationDefault(t *testing.T, pgURL, level string) string {
	t.Helper()
	u, err := url.Parse(pgURL)
	if err != nil {
		t.Fatalf("parse the test database URL: %v", err)
	}
	q := u.Query()
	q.Set("default_transaction_isolation", level)
	// Postgres takes the value as written: a space must travel as %20, not as "+".
	u.RawQuery = strings.ReplaceAll(q.Encode(), "+", "%20")
	return u.String()
}

// Pins: D29, I8.
func TestHeartbeatQueuesBehindTheJobLock_D29(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	for _, iso := range []string{"read committed", "repeatable read"} {
		t.Run("connections default to "+iso, func(t *testing.T) {
			storeURL := withIsolationDefault(t, pgURL, iso)
			// The leg means something only if a connection made from this URL has that
			// default: ask one.
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			probe, err := pgx.Connect(ctx, storeURL)
			if err != nil {
				t.Fatalf("connect: %v", err)
			}
			var got string
			err = probe.QueryRow(ctx, "SHOW default_transaction_isolation").Scan(&got)
			_ = probe.Close(ctx)
			if err != nil || got != iso {
				t.Fatalf("a connection from the store's URL defaults to %q (%v); this leg needs %q", got, err, iso)
			}
			heartbeatQueuesBehindTheJobLock(t, pgURL, storeURL)
		})
	}
}

// heartbeatQueuesBehindTheJobLock runs the six interleavings with the store opened on
// storeURL; the barrier and the pg_locks reader use pgURL.
func heartbeatQueuesBehindTheJobLock(t *testing.T, pgURL, storeURL string) {
	type counterpart struct {
		name    string
		outcome string // "", "failure", "success": what the fake agent wrote first
		call    func(ctx context.Context, e *env, job domain.JobID, a domain.AttemptID) error
		want    domain.JobState
	}
	complete := func(ctx context.Context, e *env, _ domain.JobID, a domain.AttemptID) error {
		_, err := e.svc.Complete(ctx, a)
		return err
	}
	parts := []counterpart{
		{"cancel", "", func(ctx context.Context, e *env, job domain.JobID, _ domain.AttemptID) error {
			_, err := e.svc.Cancel(ctx, job)
			return err
		}, domain.JobCancelled},
		{"complete of a failure", "failure", complete, domain.JobPending},
		{"complete of a success", "success", complete, domain.JobSucceeded},
	}
	for _, p := range parts {
		for _, first := range []string{"counterpart", "heartbeat"} {
			t.Run(p.name+"/"+first+" first", func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				e := newEnv(t, storeURL, memoryBackend)
				job := domain.NewJobID()
				if _, err := e.svc.Submit(ctx, job, request(0, 3)); err != nil {
					t.Fatalf("Submit: %v", err)
				}
				n := e.register(t, ctx)
				gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
				if err != nil || len(gs) != 1 {
					t.Fatalf("Claim: %d grants, %v", len(gs), err)
				}
				a := gs[0].AttemptID
				if p.outcome != "" {
					e.writeOutcome(t, ctx, job, a, n, p.outcome == "success")
				}
				admin, err := pgx.Connect(ctx, pgURL)
				if err != nil {
					t.Fatalf("connect: %v", err)
				}
				defer admin.Close(ctx)
				barrier := holdJob(t, ctx, pgURL, e, job)

				var hb control.HeartbeatAnswer
				errs := map[string]chan error{"counterpart": make(chan error, 1), "heartbeat": make(chan error, 1)}
				run := map[string]func(){
					"counterpart": func() { errs["counterpart"] <- p.call(ctx, e, job, a) },
					"heartbeat": func() {
						var err error
						hb, err = e.svc.Heartbeat(ctx, hbReq(n, 1, a, true))
						errs["heartbeat"] <- err
					},
				}
				second := map[string]string{"counterpart": "heartbeat", "heartbeat": "counterpart"}[first]
				go run[first]()
				barrier.waitFor(ctx, admin, 1)
				go run[second]()
				barrier.waitFor(ctx, admin, 2)
				if err := barrier.tx.Commit(ctx); err != nil {
					t.Fatalf("release the barrier: %v", err)
				}
				for _, who := range []string{first, second} {
					select {
					case err := <-errs[who]:
						if err != nil {
							t.Fatalf("%s (queued %s) returned %v; with one lock order both calls just queue (D29)", who,
								map[bool]string{true: "first", false: "second"}[who == first], err)
						}
					case <-time.After(20 * time.Second):
						t.Fatalf("%s did not return within 20 s of the barrier lifting", who)
					}
				}
				if !hb.Accepted {
					t.Fatalf("heartbeat answer %+v; want accepted", hb)
				}
				row, err := e.pg.GetJob(ctx, job)
				if err != nil || row.State != p.want {
					t.Fatalf("job is %s (%v); want %s", row.State, err, p.want)
				}
				// The heartbeat reported the command started, and so did the outcome where
				// there is one; whichever call got the job first counted it, and the other did
				// not count it again (I8). After a cancel the attempt is still live (a stop is
				// requested), so the beat that follows marks it started: one execution too.
				if row.Executions != 1 {
					t.Fatalf("executions = %d; want 1 (I8)", row.Executions)
				}
			})
		}
	}
}
