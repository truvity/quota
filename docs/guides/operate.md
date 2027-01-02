# Operate quota-service

How to keep `quota-service` running: update it, restart it, watch it and change it without harm. The names are those of [the install page](install.md): release `quota`, namespace `shop`, product `example-shop`.

**State: released, and early.** Version 0.9.0 has not been run in a Kubernetes cluster. What follows is read from the chart and the code.

## Two copies

The chart runs 2 copies and refuses fewer, unless you set `allowSingleCopy: true`. With one copy, paid work stops, or runs without a limit, while that copy is away. Both copies count in the same database, so either may answer.

A PodDisruptionBudget lets one copy at a time be taken away. The copies are spread over nodes where possible; set `spread.whenUnsatisfiable: DoNotSchedule` to keep them apart strictly, with as many nodes as copies.

## Update

1. Read the [changelog](../../CHANGELOG.md) for every version between yours and the new one.
2. Check [the release](check-a-release.md).
3. Make sure `limits.writeMarker` is off.
4. Upgrade:

   ```sh
   helm upgrade quota oci://ghcr.io/truvity/quota/charts/quota-service --version X.Y.Z -n shop -f values.yaml
   ```

5. Wait: `kubectl -n shop rollout status deployment/quota-quota-service`.

The Job that makes the tables runs first; it leaves tables that are there as they are, and is safe to run again. The marker is not touched. A new copy starts before an old one stops, so the cluster needs room for one pod more.

**Your programs' client and the service.** Take both from the same release; other pairs are not tested, and nothing is promised across versions. See [which client goes with which service](../integrating.md#which-client-goes-with-which-service).

**The store driver** is a separate image. The version it must have is the `atoom.id/store/postgres` line of [postgrescontract/go.mod](../../postgrescontract/go.mod), at the tag of your release of quota. For quota 0.9.0 it is 0.45.0. To change it, set `storeDriver.tag` or `digest` to that version, and upgrade.

## Restart

```sh
kubectl -n shop rollout restart deployment/quota-quota-service
```

When a pod is deleted, the cluster takes it out of the Service while the pod waits `shutdown.preStopSeconds` (10). Then the service closes its port, finishes the running calls in at most 5 seconds and ends, and the store drivers stop after it.

## Watch

### Health

`GET /readyz` on the health port (8081) answers 200 while the service can take calls; it answers 503 while it stops, or when it holds no recent keys to verify the callers' tokens with. `GET /livez` answers 200 while the process runs. **Ready does not mean the database answers:** watch that in the metrics and the log.

### Metrics

Off by default. Set `metrics.enabled: true`, and with a NetworkPolicy name your scraper in `networkPolicy.metricsIngress`. The page is `/metrics` on port 9090, without TLS and without a check of who reads it. The chart brings no dashboard and no alert. To send by OpenTelemetry instead, see [the settings](../reference/settings.md#telemetry).

| Metric | What it counts | Watch for |
|---|---|---|
| `quota_store_failures_total`, by `call` | calls for which the counters' or the limits' store gave no answer | any increase. It starts at 0 |
| `quota_decisions_total`, by `product`, `meter`, `outcome` (`admitted`, `exhausted`, `unavailable`) | answers to "may I?" | `unavailable`: work refused because the store did not answer |
| `quota_refusals_total`, by `reason` (`token`, `keys`, `caller`, `right`, `procedure`, `busy`, `other`) | calls turned away before they were read | `token`, `caller`, `right`: a caller is set up wrongly, or someone who may not call tries. `keys`: the token keys cannot be fetched. `busy`: too many calls at once |
| `quota_store_panics_total`, by `call` | store calls that panicked | any: it is a fault in the program |
| `rpc_server_call_duration_seconds`, by `rpc_method` | time of each call | the slow end of `Admit` |

No metric has a customer in it.

### Log lines

The service writes text lines to standard error. A line of one kind is written at most once a minute, and `count` says how many there were since the last. No line names a customer or holds a token.

| Line | Level | Meaning and what to do |
|---|---|---|
| `quota-service serves` | info | It started. It shows the version, audience, callers, product and time limits |
| `quota-service stopped` | info | It ended cleanly |
| `the store gives no answer` | warn | A store call failed. `cause` is `timeout`, `no marker`, an error code, or `other`. Look at the database and the driver containers |
| `the store answers again` | info | The failure is over |
| `admitted without the store's answer` | warn | A meter with `fail: open` let work run |
| `refused at the ceiling` | info | A customer is at the limit. Normal |
| `refused a caller` | warn | `reason` says why: see the table of metrics. Compare the caller with `callers`, and its token's audience with `quota-service.<project>` |
| `a TLS handshake failed` | warn | A client does not trust the certificate, or speaks no TLS 1.3 |
| `too many calls at once: refused` | warn | More than 256 calls were in one copy. Look for a slow database first |
| `the limits store has no marker: an answer of no limit counts as a store that does not answer` | error | A new table without its marker, or a lost table. See [Back up and restore](back-up.md) |
| `the limits store holds the marker of another product: an answer of no limit counts as a store that does not answer` | error | The service is pointed at another product's table |
| `the counter store does not answer: whether it holds the limits' table was not checked` | warn | At start, the counters' store was away |
| `the store refused a call as malformed: this is a bug` | error | Report it |
| `a store call panicked` | error | Report it, with the `stack` of the line |

The store drivers log in their own containers, `store-counters` and `store-limits`.

### When questions are slow

All store calls of one question must end in 150 ms. If the store does not answer in that time, it **gave no verdict**, and the meter's `fail` mode decides. The attempt may still have been counted. With many questions at once for one customer, each waits for that customer's row, so on a slow database disk some get no verdict at that default. Measure on your own storage before you depend on it. The limit is `timeouts.store`.

## Change safely

| Change | How | What happens |
|---|---|---|
| A meter or a default limit | edit `plans.inline`, upgrade | the pods roll. With `plans.existingConfigMap`, restart the Deployment yourself |
| A new caller | add to `callers`, upgrade | the pods roll |
| One customer's limit | `SetLimit`, by a caller with the right `limits` | no restart. A limit lowered below the present count stays exceeded until the period ends |
| Time limits, memory, metrics | values, upgrade | the pods roll |
| The certificate | renew the Secret | read again from the file when it changes |
| A database password | change the Secret, then restart the Deployment | it is not tested whether a running driver reads a new password |

**Do not change these on a running installation:**

- `project`: it is the audience of every caller's token. Callers would be refused until they have new tokens.
- `database.counters.schema`: another schema holds other counters, so counts start from what is there.
- `database.limits.schema`: a new table has no marker and no limits.
- `limits.writeMarker`: it stays off.

**Memory limits:** start with the chart's values and watch the memory of the three containers; the values are cautious and are not tested in a cluster. There is no CPU limit on purpose: a throttled copy misses the store's time limit.

## With Argo CD

The chart has **not been run under Argo CD**. What follows is read from the templates.

- The Job, and what it needs from the chart (its ServiceAccount, its NetworkPolicy, and with the marker the ConfigMap of the Plan), are Helm hooks `pre-install` and `pre-upgrade`. Argo CD runs them before every other object of the application (PreSync).
- So **what the Job uses must exist before the sync:** the Secret of the owner role (with the marker, also that of the limits' role), the CA of the database server, the roles and schemas, and, with the marker and `plans.existingConfigMap`, that ConfigMap. Do not make them in the same application, for example by an ExternalSecret: it is applied after the Job that waits for it.
- **The marker takes two commits:** one with `limits.writeMarker` on, one good sync, then one with it off.
- A later sync with it on **fails in the Job**, before the Deployment is touched: the running copies stay, and your changes do not arrive.

**Next:** [back up the limits](back-up.md).
