// Package postgrescontract holds quota's adapter to atoom's PostgreSQL driver (github.com/truvity/atoom/store/postgres) to the contract
// of quota.Counter: its one test runs countertest.Run against the driver, mounted in process over a real local PostgreSQL.
//
// It is a module of its own, so that the driver and pgx stay out of the dependencies of every user of github.com/truvity/quota. Nothing
// imports it. The test needs a database: QUOTA_POSTGRES_DSN names one, and without it the test skips and says so, unless
// QUOTA_REQUIRE_POSTGRES is set, which makes a missing database a failure (CI sets it). Every counter the contract asks for gets a
// schema of its own, made by EnsureSchema and dropped at the end.
package postgrescontract
