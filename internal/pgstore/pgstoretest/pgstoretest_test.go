// Story: each integration test gets a Postgres schema nobody else can see.
//
// What these tests prove: two stores opened by pgstoretest.Open on one database are
// isolated (an epoch started in one is absent from the other) and each is migrated to
// the version this binary knows.
// How they probe: real Postgres from FLAME_TEST_PG_URL; Epoch, EnsureEpoch and
// CheckSchema on each store.
// What they do not prove: anything about the control.Store methods (the control
// package's integration tests exercise those), or that the schema is dropped at cleanup
// (Open logs if the drop fails). Skips unless FLAME_TEST_PG_URL is set.
package pgstoretest_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/pgstore"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

func TestOpenIsolatesSchemas(t *testing.T) {
	url := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	a := pgstoretest.Open(t, url)
	b := pgstoretest.Open(t, url)
	for name, st := range map[string]*pgstore.Store{"a": a, "b": b} {
		if err := st.CheckSchema(ctx); err != nil {
			t.Fatalf("store %s: CheckSchema: %v", name, err)
		}
	}
	e, created, err := a.EnsureEpoch(ctx, time.Now(), "test")
	if err != nil || !created || e.IsZero() {
		t.Fatalf("EnsureEpoch on a = %v, %v, %v; want a new epoch", e, created, err)
	}
	if _, err := b.Epoch(ctx); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Epoch on b = %v; want not found (b must not see a's rows)", err)
	}
}
