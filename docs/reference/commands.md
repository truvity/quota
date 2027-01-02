# The `quota-service` command line

The commands and flags of the program `quota-service`, which the service's image runs. It has five commands. The chart runs `serve` in the pods and `init-limits` in its Job; you need the others for checks and for moving a product. A flag is written `--name value`; `-name` works too.

| Command | Purpose |
| --- | --- |
| [`serve`](#serve) | The service |
| [`check`](#check) | Checks the flags and the Plan before you deploy |
| [`init-limits`](#init-limits) | Writes the marker into a new limits' table, once |
| [`copy-limits`](#copy-limits) | Copies limits from one store to another, and compares them |
| [`version`](#version) | Prints the version |

The exit status is 0 on success, 1 on a failure and 2 on a wrong command line.

## serve

Runs until it gets SIGINT or SIGTERM. It needs `--listen`, `--tls-cert`, `--tls-key`, `--token-issuer`, `--token-audience` (`quota-service.<project>`), at least one `--caller`, `--plan`, `--store-socket`, `--limits-store-socket` and `--health-listen`. The two store sockets must lead to different tables.

A caller with the right `spend` may call `Admit`, `Usage` and `GetLimit`; with `limits`, `SetLimit`, `DeleteLimit`, `GetLimit` and `Usage`. Time limits and their bounds: [Settings](settings.md).

```text
Usage of quota-service serve:
  -caller value
            a caller and its rights, sa:<namespace>/<name>=spend|limits|spend,limits (repeatable, at least one)
  -default-deadline duration
            the deadline of a call that carries none (default 1s)
  -health-listen string
            the TCP address of the health port: GET /livez and /readyz (required by serve)
  -limits-store-socket string
            the socket of another driver, over the limits' own table (required by serve)
  -listen string
            the TCP address of the network listener, host:port
  -metrics value
            give the metrics to be read, on a listener of its own: host:port or unix:/path (default: no listener)
  -otel-allow-plain-http
            send telemetry over http without TLS to a collector that is not loopback
  -plan value
            the Plan document of the one product (at least one)
  -store-socket string
            the socket of an atoom item-port driver that holds the counters (required by serve)
  -store-timeout duration
            the limit of all store calls of one question (default 150ms)
  -store-write-timeout duration
            the limit of all store calls of SetLimit and DeleteLimit (default 1s)
  -tls-cert string
            the PEM file of the server certificate, with its chain; reloaded when it changes
  -tls-key string
            the PEM file of the server certificate's key
  -token-audience string
            the audience of this service, which a token must hold
  -token-issuer string
            the issuer of the projected ServiceAccount tokens (iss), as an exact string
  -token-jwks-bearer-file string
            a file whose token is sent as a bearer token with the fetch of the key set
  -token-jwks-ca string
            the PEM file of the CAs of the key set's server (default: the system's roots)
  -token-jwks-url string
            the https URL of the issuer's key set (default: the issuer's discovery document)
  -token-max-lifetime value
            the longest life (exp - iat) of a token accepted (default and most: 10m)
```

## check

Holds the flags, the Plan and the `OTEL_` variables to the rules that `serve` holds them to, for a pipeline. It takes the flags of `serve`, listed above. It opens no port, reads no certificate and fetches no key. It needs `--token-audience`, `--caller` and `--plan`. With `--store-socket` it also looks there for the limits' marker, which must not be in the counters' table, and passes with a message when nothing answers.

## init-limits

For a new, empty table only. The chart runs it when `limits.writeMarker` is on: see [the install page](../guides/install.md#4-install-and-write-the-marker).

```text
usage: quota-service init-limits --limits-store-socket <path> --plan <file>
       quota-service init-limits --remove --store-socket <path> --plan <file>

Writes the marker of the Plan's product into the limits' table, once. Only for a new, empty table. After a
restore the marker comes back with the data; if it does not, the restore is not complete. It refuses when a
marker is there already.

Give it the limits' socket, never the counters'. A marker in the counters' table makes quota-service refuse to
start ("both sockets lead to one table"). The way back is --remove with --store-socket, the counters' socket: it
deletes the one item quota-service/limits-marker there, and only when that is this product's. --remove does not
take --limits-store-socket: a limits' table in use keeps its marker.

  -limits-store-socket string
            the socket of the driver of the limits' table (to write the marker)
  -plan value
            the Plan document of the product whose table this is (required)
  -remove
            remove the marker of the Plan's product from the counters' table instead
  -store-socket string
            the socket of the driver of the counters' table (with --remove)
```

## copy-limits

Moves limits that a product keeps somewhere else into the service's table. The chart does not run it. The customer's id is left out of messages unless you give `--show-ids`.

```text
usage: quota-service copy-limits --from <path> --to <path> --list <file> --plan <file>

Copies the limit of each listed customer and meter from one store to the other, and then compares them.
Nobody may write limits in either store while it runs: it reads a limit and then writes it, so a limit
written in between is lost, and the comparison may not show it.

  -from string
            the socket of the driver that holds the limits now (required)
  -list string
            a file of "<product> <scope> <scope-id> <meter>" lines (required)
  -overwrite
            replace a limit of the target that differs from the source's
  -plan value
            the product's Plan document, which the list is held to (required)
  -show-ids
            name the customer's id in a line about a difference
  -to string
            the socket of the driver of the service's limits' table, which has the marker (required)
```

## version

Prints the version. It takes no flags.
