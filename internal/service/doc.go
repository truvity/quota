// Package service is the thin main of cmd/quota-service, as a library so that it can be tested: quota.v1alpha1.QuotaService over the
// quota block, on atoom's network listener, for the services of one product (docs/decisions/0011).
//
//	quota-service serve --listen HOST:PORT --tls-cert FILE --tls-key FILE
//	                    --token-issuer URL --token-audience quota-service.PROJECT [--token-jwks-url URL] [--token-jwks-ca FILE]
//	                    [--token-jwks-bearer-file FILE] [--token-max-lifetime D]
//	                    --caller sa:NAMESPACE/NAME=spend|limits|spend,limits [--caller ...]
//	                    --plan FILE --store-socket PATH --limits-store-socket PATH --health-listen HOST:PORT
//	                    [--default-deadline D] [--store-timeout D] [--store-write-timeout D]
//	                    [--metrics HOST:PORT|unix:PATH] [--otel-allow-plain-http]
//	quota-service check the flags of serve; the listener, the certificate, the health port and the stores may be left out
//	quota-service init-limits --limits-store-socket PATH --plan FILE
//	quota-service init-limits --remove --store-socket PATH --plan FILE
//	quota-service copy-limits --from PATH --to PATH --plan FILE --list FILE [--show-ids] [--overwrite]
//	quota-service version  (also --version)
//
// The listener is atoom's socket.ServeTLS: TLS 1.3 only, and a projected ServiceAccount token on every call. Who may call is the list of
// --caller, by procedure, and it is decided before the message is read. Plain HTTP on --health-listen answers GET /livez (the process
// runs) and GET /readyz (the keys of the tokens are loaded and the service is not stopping; the Plans and the callers are loaded before
// the port is open). Neither asks the store.
//
// The store calls of one question share one limit (--store-timeout), which starts when the handler gets the call and does not follow
// the caller's deadline or cancel, so that a store that hangs is decided by the line's fail mode and a caller cannot make one up.
// SetLimit and DeleteLimit have their own (--store-write-timeout) and, unlike the others, end with the caller: nothing of a write
// starts after that. Usage gets a little more for each meter of the Plan, under the default deadline and a second at most. No call's
// deadline is longer than 4 seconds, which holds for reading its message too, and no message is larger than 64 KiB. At most 256
// calls are in the service at once, those whose store call outlives its caller included.
//
// Every unavailable and deadline_exceeded that quota-service sends carries an atoom Refusal whose reason is one of this closed list:
//
//	store     the store gave no answer, or the limits' table has no marker of the product (unavailable)
//	busy      the service has no place for another call (unavailable)
//	keys      the keys of the callers' tokens cannot be had (unavailable)
//	deadline  the call's time passed (deadline_exceeded)
//
// A store call that panics is answered internal, on every call and every meter: no fail mode decides it, and it is not counted as a
// store that gave no answer.
//
// The one answer without a reason is atom's listener's "not examined" (unavailable), which says that the call was not looked at and
// can be repeated on a new connection.
//
// The customers' limits are in a store of their own, which init-limits marks; without the marker they count as a store that does not
// answer; the marker names the product (marker.go says when it is read). copy-limits copies and compares the limits of the customers
// it is given, one at a time, and never scans.
//
// The log is on stderr, each kind of line at most once a minute: the store gives no answer, answers again, an admission flagged, a
// refusal at the ceiling, a refused caller, the marker missing. Telemetry is atoom.id/otel: the counters quota.decisions,
// quota.store.failures, quota.store.panics and quota.refusals (reason), and atoom's counters of the ports.
//
// On SIGINT or SIGTERM /readyz answers 503, the listener stops, and the running calls finish in atoom's grace of 5 seconds. The pause
// between the two, in which a cluster takes the pod out of its Service, is the installation's (a preStop sleep). The exit status is 0 on
// success, 1 on a failure and 2 on a usage error.
package service
