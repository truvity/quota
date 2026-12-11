// Package postgrescontract holds quota's adapter to atoom's PostgreSQL driver (github.com/truvity/atoom/store/postgres) to the contract
// of quota.Counter: its one test runs countertest.Run against the driver, mounted in process over a real local PostgreSQL.
//
// It is a module of its own, so that the driver and pgx stay out of the dependencies of every user of github.com/truvity/quota. Nothing
// imports it. The test needs a database: QUOTA_POSTGRES_DSN names one, and without it the test skips and says so, unless
// QUOTA_REQUIRE_POSTGRES is set, which makes a missing database a failure (CI sets it). Every counter the contract asks for gets a
// schema of its own, made by EnsureSchema as the test owner, and a role of its own that holds exactly the grants docs/integrating.md
// gives the service (USAGE on the schema, SELECT, INSERT, UPDATE and DELETE on the tables, and nothing on the sequences). The driver runs as
// that role, so a missing grant fails the test. The owner must be allowed to create schemas and roles (CI: the superuser of the service
// container). The schema and the role are dropped at the end.
package postgrescontract
