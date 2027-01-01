// Package sidecar is the thin main of the quota block, as a library so that it can be tested: the command line of cmd/quota-sidecar, the
// guard of its socket, the probe, and the one mux that serves the block's services (docs/decisions/0008).
//
// The sidecar serves on one UNIX socket, behind atoom's socket guard (atoom.id/socket), one http.ServeMux at "/". The mux
// holds the path of each service that --services names, and the probe's path. A service is a path and an http.Handler; services.go has
// the one registration point. Built: the quota service (quotablock over a counter store and the Plans), the emit service (audit's
// emitterblock over audit's emitter, from emitter/v0.26.0), the probe and the guard.
//
// The log is on stderr, one line of key=value pairs for each event: the start and the stop, a store that gives no answer and that it
// answers again, a refusal at the ceiling, an audit message that was not handed on, and atoom's lines about refused callers. The lines
// about one thing come at most once a minute, with the count since the last one. A line names the product, the meter and the call, and
// never a customer.
package sidecar
