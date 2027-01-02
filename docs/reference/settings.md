# Settings of the service

The time limits, fixed limits, ports and telemetry variables of `quota-service`. The chart's values are in [Chart values](chart-values.md), the flags in [Commands](commands.md).

## Time limits

An empty chart value leaves the program's default.

| Chart value | Flag | Default | Bound | What it limits |
|---|---|---|---|---|
| `timeouts.defaultDeadline` | `--default-deadline` | 1s | above 0, at most 4s | a call that carries no deadline of its own |
| `timeouts.store` | `--store-timeout` | 150ms | above 0, below the default deadline | all store calls of one question |
| `timeouts.storeWrite` | `--store-write-timeout` | 1s | above 0, at most 3.5s | all store calls of `SetLimit` and `DeleteLimit` |
| `tokens.maxLifetime` | `--token-max-lifetime` | 10m | above 0, at most 10m | the longest life of a caller's token |

- A caller's deadline longer than 4 seconds is cut to 4 seconds.
- `SetLimit` and `DeleteLimit` that carry no deadline get the longer of the default deadline and the write limit plus 500 ms.
- `Usage` reads every meter, so its store limit grows by 20 ms for each meter of the Plan, up to 1 second and to four fifths of the default deadline. A `--store-timeout` above that stands as it is.
- `timeouts.store` is below a client's first try of 200 ms. Raise it together with what your clients wait.

## Fixed limits

Not settable.

| Limit | Value |
|---|---|
| Largest message of a call, on the wire and unpacked | 64 KiB |
| Calls in one copy at once; more are refused as `busy` | 256 |
| TLS | 1.3 |
| Time to finish running calls at a stop | 5s |
| Log lines of one kind | one a minute, with the count |

## Ports

| Port | Default | Chart value |
|---|---|---|
| Calls | 8443 | `service.port` |
| Health: `GET /livez`, `GET /readyz`, plain HTTP | 8081 | `health.port` |
| Metrics: `GET /metrics`, plain HTTP, no check of the caller | off; 9090 when on | `metrics.enabled`, `metrics.port` |

## Telemetry

Nothing is sent unless you set an address. The service uses the standard OpenTelemetry variables; set them with `extraEnv`, and take secrets with `valueFrom`, never as a value:

```yaml
extraEnv:
  - name: OTEL_EXPORTER_OTLP_ENDPOINT
    value: https://collector.example.com:4318
```

| Variable | What it does here |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT`, or `..._LOGS_`, `..._METRICS_`, `..._TRACES_ENDPOINT` | where to send |
| `OTEL_LOGS_EXPORTER`, `OTEL_METRICS_EXPORTER` | `otlp` (default) or `none` |
| `OTEL_TRACES_EXPORTER` | traces are off unless this is `otlp` |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | only `http/protobuf` |
| `OTEL_SDK_DISABLED` | `true` switches all of it off, the metrics page too |
| `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES` | what the service says about itself. The default name is `quota-service` |

Plain `http` is sent only to this machine. For a collector without TLS in the cluster, the program has the flag `--otel-allow-plain-http`; what is sent is then in clear on the network, and the chart 0.9.0 has no value for that flag. With a NetworkPolicy, name the collector in `networkPolicy.telemetryEgress`.

The timeout, certificate, header and compression variables of the OpenTelemetry standard apply too.
