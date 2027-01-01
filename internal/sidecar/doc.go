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
// of the services about one thing come at most once a minute, with the count since the last one. atoom's lines about refused callers
// are not limited: one for each refused call. Where logs are sent (OTEL_), all of them are sent too. A line names the product, the
// meter and the call, and never a customer. With the emit service the starting line also names <component>@<scope>, the name the
// transport driver must be given.
//
// The lines of the services are written by one goroutine behind a short queue, so that a stderr that cannot be written does not stop
// the calls: a call waits at most a tenth of a second for its own line, and a line that finds the queue full is dropped and counted in
// the next one. atoom's guard and audit's emitter write their own lines in the goroutine of the call.
//
// A message that the transport does not take is told and counted whatever code the transport answers with, unless the call was
// cancelled (watched); the emitter's refusals of a caller's bad request are not.
//
// Telemetry is atoom.id/otel (otel.Run): nothing is sent and no port is opened without an OTEL_ address or --metrics. The calls that
// the sidecar serves and makes are counted by the hook of the ports, and telemetry.go holds three counters of its own, fed by the
// reporter with every event: quota.decisions (product, meter, outcome), quota.store.failures (call) and quota.emit.failures (reason).
// An event with an outcome and an error is one decision and one store failure; a call refused as malformed is no store failure. A caller
// cannot make a new series: a product or meter that is not in the Plans is "other". A collector that is away or hangs makes no call
// wait. check judges the OTEL_ settings as serve does (checkTelemetry).
//
// The end takes up to 11 seconds: 5 for the calls that run, 1 for a scrape of the metrics and 5 for the collector.
package sidecar
