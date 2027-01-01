module github.com/truvity/quota/clientcontract

go 1.27.0

toolchain go1.27.5

require (
	connectrpc.com/connect v1.21.1
	github.com/truvity/quota v0.0.0
	github.com/truvity/quota/client v0.0.0
	google.golang.org/protobuf v1.36.12
)

require (
	atoom.id/common v0.45.0 // indirect
	atoom.id/socket v0.45.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
)

replace (
	github.com/truvity/quota => ../
	github.com/truvity/quota/client => ../client
)
