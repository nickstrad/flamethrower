// Package pgstoretest opens a real Postgres store for integration tests: one fresh schema
// per call, migrated, and dropped when the test ends, so tests (and worktrees) sharing one
// database never see each other's rows. It is imported by *_test.go files only.
package pgstoretest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"time"

	"github.com/nickstrad/flamethrower/internal/pgstore"
)

// EnvURL names the variable holding the Postgres URL for integration tests.
const EnvURL = "FLAME_TEST_PG_URL"

// T is what Open needs from a test: *testing.T and *rapid.T both satisfy it.
type T interface {
	Helper()
	Fatalf(format string, args ...any)
	Logf(format string, args ...any)
	Cleanup(func())
}

// Skipper is what URL needs: *testing.T satisfies it.
type Skipper interface {
	Helper()
	Skip(args ...any)
}

// URL returns the test database URL, skipping the test when FLAME_TEST_PG_URL is unset.
// Call it from the *testing.T, not from inside a rapid property.
func URL(t Skipper) string {
	t.Helper()
	u := os.Getenv(EnvURL)
	if u == "" {
		t.Skip(EnvURL + " unset: skipping Postgres integration test (docker compose up -d --wait, then " +
			"FLAME_TEST_PG_URL='postgres://flame:flame-dev@127.0.0.1:25432/flame?sslmode=disable', or make test-int)")
	}
	return u
}

// Open connects to url with a new schema named t_<random>, migrates it, and registers a
// cleanup that drops the schema and closes the pool.
func Open(t T, url string) *pgstore.Store {
	t.Helper()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("pgstoretest: rand: %v", err)
	}
	schema := "t_" + hex.EncodeToString(b)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	st, err := pgstore.Open(ctx, pgstore.Config{URL: url, Schema: schema, MaxConns: 8})
	if err != nil {
		t.Fatalf("pgstoretest: open: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if err := st.DropSchema(ctx); err != nil {
			t.Logf("pgstoretest: drop schema %s: %v", schema, err)
		}
		st.Close()
	})
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("pgstoretest: migrate %s: %v", schema, err)
	}
	return st
}
