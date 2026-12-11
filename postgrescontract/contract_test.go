package postgrescontract_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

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
	// dsnEnv names the database: a libpq connection string of a role that may create schemas and roles in it (the test owner).
	dsnEnv = "QUOTA_POSTGRES_DSN"
	// requireEnv, when set to anything, makes a missing database a failure and not a skip. CI sets it.
	requireEnv = "QUOTA_REQUIRE_POSTGRES"
)

var seq atomic.Int64

// owner is the connection of the test owner: it makes the schema, the service's role and its grants, and drops them at the end.
type owner struct {
	dsn  string
	pool *pgxpool.Pool
}

// openOwner returns the test owner's pool, or skips (or fails, when the run requires PostgreSQL).
func openOwner(t *testing.T) *owner {
	t.Helper()
	dsn := os.Getenv(dsnEnv)
	if dsn == "" {
		if os.Getenv(requireEnv) != "" {
			t.Fatalf("%s is not set and %s requires a PostgreSQL", dsnEnv, requireEnv)
		}
		t.Skipf("SKIP: %s is not set: no PostgreSQL to run the adapter's contract against (CI provides one; set %s to a libpq connection string of a role that may create schemas and roles to run it here)", dsnEnv, dsnEnv)
	}
	pool, err := postgres.Open(context.Background(), postgres.Settings{DSN: dsn})
	if err != nil {
		t.Fatalf("open the pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return &owner{dsn: dsn, pool: pool}
}

// served is a counter over the driver, and the driver.
type served struct {
	counter quota.Counter
	svc     *postgres.Service
}

// newServed makes an empty counter as a product would have it. The owner makes the schema with EnsureSchema (the product's migration)
// and a role with LOGIN that holds exactly the grants the documentation gives the service: USAGE on the schema, SELECT, INSERT, UPDATE and
// DELETE on the tables, and nothing else (no grant on the sequences: the implicit nextval of an identity column is not permission-checked). The pool the driver uses is opened as that role, so a missing grant
// fails the test. The schema and the role are dropped with the test.
func (o *owner) newServed(t *testing.T) served {
	t.Helper()
	ctx := context.Background()
	n := fmt.Sprintf("%d_%d", os.Getpid(), seq.Add(1))
	schema, role := "quota_contract_"+n, "quota_contract_svc_"+n
	qs, qr := pgx.Identifier{schema}.Sanitize(), pgx.Identifier{role}.Sanitize()

	if err := postgres.EnsureSchema(ctx, o.pool, schema); err != nil {
		t.Fatalf("make the tables in schema %s: %v", schema, err)
	}
	var pw [16]byte
	if _, err := rand.Read(pw[:]); err != nil {
		t.Fatal(err)
	}
	password := hex.EncodeToString(pw[:]) // hex only: safe as a SQL literal
	t.Cleanup(func() {
		// Dropping the schema takes its grants with it; the role owns nothing.
		for _, q := range []string{"DROP SCHEMA IF EXISTS " + qs + " CASCADE", "DROP ROLE IF EXISTS " + qr} {
			if _, err := o.pool.Exec(context.Background(), q); err != nil {
				t.Errorf("%s: %v", q, err)
			}
		}
	})
	for _, q := range []string{
		"CREATE ROLE " + qr + " LOGIN PASSWORD '" + password + "'",
		"GRANT USAGE ON SCHEMA " + qs + " TO " + qr,
		"GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA " + qs + " TO " + qr,
	} {
		if _, err := o.pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	pwFile := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(pwFile, []byte(password), 0o600); err != nil {
		t.Fatal(err)
	}
	pool, err := postgres.Open(ctx, postgres.Settings{DSN: o.dsn, User: role, PasswordFile: pwFile})
	if err != nil {
		t.Fatalf("open the pool as %s: %v", role, err)
	}
	t.Cleanup(pool.Close)

	// What the service does at start, as the service's role: check the tables, never make them.
	if err := postgres.CheckSchema(ctx, pool, schema); err != nil {
		t.Fatalf("CheckSchema as %s: %v", role, err)
	}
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
	return served{counter: counter, svc: svc}
}

// TestContract runs the contract that quota.Memory and the adapter over the in-process fake pass, against the PostgreSQL driver running
// as a role with exactly the documented grants.
func TestContract(t *testing.T) {
	o := openOwner(t)
	countertest.Run(t, func(t *testing.T) quota.Counter { return o.newServed(t).counter })
}

// TestSweepOnce runs the sweeper's step as the same role: it frees an expired counter, which needs the role's DELETE and its writes to
// the change log.
func TestSweepOnce(t *testing.T) {
	o := openOwner(t)
	s := o.newServed(t)
	ctx := context.Background()
	if _, err := s.counter.Add(ctx, "sweep/k", 1, 10, time.Now().Add(time.Second), "op-1"); err != nil {
		t.Fatalf("add: %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	freed, err := s.svc.SweepOnce(ctx, postgres.DefaultRetention)
	if err != nil {
		t.Fatalf("SweepOnce: %v", err)
	}
	if freed != 1 {
		t.Fatalf("SweepOnce freed %d items, want 1 (the expired counter)", freed)
	}
}
