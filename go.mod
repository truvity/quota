module github.com/truvity/quota

go 1.27.0

toolchain go1.27.5

require (
	connectrpc.com/connect v1.21.1
	github.com/truvity/atoom/common v0.21.0
	github.com/truvity/atoom/socket v0.21.0
	github.com/truvity/atoom/store v0.21.0
	github.com/truvity/atoom/transport v0.21.0
	github.com/truvity/audit/emitter v0.26.0
	google.golang.org/protobuf v1.36.12
)

require (
	github.com/gowebpki/jcs v1.0.2 // indirect
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3 // indirect
	golang.org/x/sys v0.43.0 // indirect
	golang.org/x/text v0.44.0 // indirect
)

tool connectrpc.com/connect/cmd/protoc-gen-connect-go
