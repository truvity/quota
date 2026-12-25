module github.com/truvity/quota

go 1.27.0

toolchain go1.27.5

require (
	atoom.id/common v0.27.1
	atoom.id/socket v0.27.1
	atoom.id/store v0.27.1
	atoom.id/transport v0.27.1
	connectrpc.com/connect v1.21.1
	github.com/truvity/audit/emitter v0.30.0
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/gowebpki/jcs v1.0.2 // indirect
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3 // indirect
	golang.org/x/sys v0.43.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

tool connectrpc.com/connect/cmd/protoc-gen-connect-go
