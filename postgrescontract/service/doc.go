// Package service runs quota-service as it is installed, against a real PostgreSQL: two copies of the service, a driver process of
// atom's store/postgres for the counters and another for the limits, each over a schema of its own and as a role that may not create
// tables. The thin client (module client/) is run against them too, with its default times. The tables are made by the driver's create-schema as the owner. It holds tests only: `just test-service-postgres`.
//
// The database is the one of the module's other test: QUOTA_POSTGRES_DSN, a URL of a role that may create schemas and roles. Without it
// the tests skip and say so, unless QUOTA_REQUIRE_POSTGRES is set, which makes a missing database a failure (CI sets it).
package service
