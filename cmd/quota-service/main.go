// Command quota-service is the network front of the quota block, one for each product (docs/decisions/0011): it serves
// quota.v1alpha1.QuotaService on atoom's network listener, TLS 1.3 with a projected ServiceAccount token on every call.
//
//	quota-service serve --listen HOST:PORT --tls-cert FILE --tls-key FILE
//	                    --token-issuer URL --token-audience quota-service.PROJECT
//	                    --caller sa:NAMESPACE/NAME=spend|limits|spend,limits [--caller ...]
//	                    --plan FILE --store-socket PATH --limits-store-socket PATH --health-listen HOST:PORT
//	quota-service check|init-limits|copy-limits|version
//
// The exit status is 0 on success, 1 on a failure and 2 on a usage error. The documentation is in package internal/service.
package main

import (
	"os"

	"github.com/truvity/quota/internal/service"
)

// version is stamped at build time (-ldflags "-X main.version=..."); a build without it reports the module version.
var version = ""

func main() {
	os.Exit(service.Main(version, os.Args[1:], os.Stdout, os.Stderr))
}
