// Command quota-sidecar is the thin main of the quota block for a product that is not in Go: it serves the Connect services of the block on a
// UNIX socket behind atoom's socket guard (docs/decisions/0008), in the product's pod, as a native sidecar.
//
//	quota-sidecar serve --socket PATH --services LIST
//	                    [--plan FILE]... [--limit-cache-ttl D] [--store-socket PATH]
//	                    [--audit-table FILE --audit-product P --audit-release R --audit-scope S --audit-component C --audit-socket PATH]
//	                    [--allow-uid UID]... [--allow-any-uid] [--socket-gid GID] [--socket-mode MODE]
//	                    [--metrics HOST:PORT|unix:PATH] [--otel-allow-plain-http]
//	quota-sidecar probe --socket PATH [--timeout 2s]
//	quota-sidecar check --services LIST [the flags of the services and the guard]
//	quota-sidecar version  (also --version)
//
// --services is a comma list of quota (the quota calls: --plan and --store-socket) and emit (audit's emit calls: the action table and the
// audit flags). emit alone is count-only mode: no Plan and no store, and the quota calls are not served. The exit status is 0 on success, 1 on a failure and 2 on a usage error. The documentation is in package internal/sidecar.
package main

import (
	"os"

	"github.com/truvity/quota/internal/sidecar"
)

// version is stamped at build time (-ldflags "-X main.version=..."); a build without it reports the module version.
var version = ""

func main() {
	os.Exit(sidecar.Main(version, os.Args[1:], os.Stdout, os.Stderr))
}
