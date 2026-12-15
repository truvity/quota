// Package sidecar is the thin main of the quota block, as a library so that it can be tested: the command line of cmd/quota-sidecar, the
// guard of its socket, the probe, and the one mux that serves the block's services (docs/decisions/0008).
//
// The sidecar serves on one UNIX socket, behind atoom's socket guard (github.com/truvity/atoom/socket), one http.ServeMux at "/". The mux
// holds the path of each service that --services names, and the probe's path. A service is a path and an http.Handler; services.go has
// the one registration point. Built: the quota service (quotablock over a counter store and the Plans), the emit service (audit's
// emitterblock over audit's emitter, from emitter/v0.26.0), the probe and the guard.
package sidecar
