// Package service is the thin main of cmd/quota-service, as a library so that it can be tested: quota.v1alpha1.QuotaService over the
// quota block, on atoom's network listener, for the services of one product (docs/decisions/0011, a draft: this is a trial of it).
//
//	quota-service serve --listen HOST:PORT --tls-cert FILE --tls-key FILE
//	                    --token-issuer URL --token-audience quota-service.PROJECT [--token-jwks-url URL] [--token-jwks-ca FILE]
//	                    [--token-jwks-bearer-file FILE] [--token-max-lifetime D]
//	                    --caller sa:NAMESPACE/NAME=spend|limits|spend,limits [--caller ...]
//	                    --plan FILE [--plan FILE]... --store-socket PATH --health-listen HOST:PORT
//	                    [--default-deadline D] [--store-timeout D]
//	quota-service version  (also --version)
//
// The listener is atoom's socket.ServeTLS: TLS 1.3 only, and a projected ServiceAccount token on every call. Who may call is the list of
// --caller, by procedure, and it is decided before the message is read. Plain HTTP on --health-listen answers GET /livez (the process
// runs) and GET /readyz (the keys of the tokens are loaded and the service is not stopping; the Plans and the callers are loaded before
// the port is open). Neither asks the store.
//
// Each call to the store has a time limit of its own (--store-timeout), so that a store that hangs is decided by the line's fail mode.
//
// On SIGINT or SIGTERM /readyz answers 503, the listener stops, and the running calls finish in atoom's grace of 5 seconds. The pause
// between the two, in which a cluster takes the pod out of its Service, is the installation's (a preStop sleep). The exit status is 0 on
// success, 1 on a failure and 2 on a usage error.
package service
