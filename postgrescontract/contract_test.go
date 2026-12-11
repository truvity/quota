package postgrescontract_test

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/truvity/atoom/common/call"
	"github.com/truvity/atoom/socket"
	"github.com/truvity/atoom/store/gen/atoom/store/v1alpha1/storev1alpha1connect"
	"github.com/truvity/atoom/store/postgres"

	"github.com/truvity/quota"
	"github.com/truvity/quota/atoomstore"
	"github.com/truvity/quota/countertest"
)

const (
	// dsnEnv names the database: a libpq connection string of a role that may create schemas in it.
	dsnEnv = "QUOTA_POSTGRES_DSN"
	// requireEnv, when set to anything, makes a missing database a failure and not a skip. CI sets it.
	requireEnv = "QUOTA_REQUIRE_POSTGRES"
)

var schemaSeq atomic.Int64

// openPool returns a pool of the test database, or skips (or fails, when the run requires PostgreSQL).
func openPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv(dsnEnv)
	if dsn == "" {
		if os.Getenv(requireEnv) != "" {
			t.Fatalf("%s is not set and %s requires a PostgreSQL", dsnEnv, requireEnv)
		}
		t.Skipf("SKIP: %s is not set: no PostgreSQL to run the adapter's contract against (CI provides one; set %s to a libpq connection string to run it here)", dsnEnv, dsnEnv)
	}
	pool, err := postgres.Open(context.Background(), postgres.Settings{DSN: dsn})
	if err != nil {
		t.Fatalf("open the pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// newCounter makes an empty counter: a schema of its own, made by EnsureSchema as a product's migration would, the driver mounted in
// process over it, and the adapter over the driver's client. The schema is dropped with the test.
func newCounter(t *testing.T, pool *pgxpool.Pool) quota.Counter {
	t.Helper()
	ctx := context.Background()
	schema := fmt.Sprintf("quota_contract_%d_%d", os.Getpid(), schemaSeq.Add(1))
	if err := postgres.EnsureSchema(ctx, pool, schema); err != nil {
		t.Fatalf("make the tables in schema %s: %v", schema, err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
			t.Errorf("drop schema %s: %v", schema, err)
		}
	})
	svc, err := postgres.New(postgres.Options{Pool: pool, Schema: schema})
	if err != nil {
		t.Fatalf("the driver: %v", err)
	}
	hc, stop := socket.InProcess(svc.Handler())
	t.Cleanup(stop)
	client := storev1alpha1connect.NewItemServiceClient(hc, "http://store", call.ClientOptions()...)
	counter, err := atoomstore.New(client)
	if err != nil {
		t.Fatalf("the adapter: %v", err)
	}
	if err := counter.Check(ctx); err != nil {
		t.Fatalf("Check: %v", err)
	}
	return counter
}

// TestContract runs the contract that quota.Memory and the adapter over the in-process fake pass, against the PostgreSQL driver.
func TestContract(t *testing.T) {
	pool := openPool(t)
	countertest.Run(t, func(t *testing.T) quota.Counter { return newCounter(t, pool) })
}
