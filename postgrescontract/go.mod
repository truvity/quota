module github.com/truvity/quota/postgrescontract

go 1.27.0

toolchain go1.27.5

require (
	atoom.id/common v0.26.0
	atoom.id/socket v0.26.0
	atoom.id/store v0.26.0
	atoom.id/store/postgres v0.26.0
	github.com/jackc/pgx/v5 v5.12.0
	github.com/truvity/quota v0.0.0
)

require (
	atoom.id/driver v0.26.0 // indirect
	atoom.id/key v0.26.0 // indirect
	atoom.id/source v0.26.0 // indirect
	connectrpc.com/connect v1.21.1 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.43.0 // indirect
	golang.org/x/text v0.44.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)

replace github.com/truvity/quota => ../
