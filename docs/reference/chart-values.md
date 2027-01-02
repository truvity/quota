# The chart values

Every value of the Helm chart of `quota-service`, with its type and default. The chart refuses a key that it does not know. No value holds a secret: secrets are Secrets that you make, named here. A complete example is on [the install page](../guides/install.md#3-write-valuesyaml).

This page is generated from the chart's `values.yaml` and `values.schema.json` by `go test ./hack/docspages -update`: do not edit it by hand.

### `project`

Type: string. Default: `""`.

The product's project, for the audience of the callers' tokens: `quota-service.<project>`. Required.

### `nameOverride`

Type: string. Default: `""`.

### `fullnameOverride`

Type: string. Default: `""`.

### `replicaCount`

Type: integer. Default: `2`.

### `allowSingleCopy`

Type: boolean. Default: `false`.

Fewer than 2 copies is refused: a lost copy then stops paid work, or lets it run without a limit.

### `image.repository`

Type: string. Default: `ghcr.io/truvity/quota/images/quota-service`.

### `image.tag`

Type: string. Default: `""`.

Empty is the chart's appVersion, which is the release version.

### `image.digest`

Type: string. Default: `""`.

sha256:..., of the multi-architecture index. Wins over the tag.

### `image.pullPolicy`

Type: one of `Always`, `IfNotPresent`, `Never`. Default: `IfNotPresent`.

## `storeDriver`

The driver program of the store (atoom's PostgreSQL driver of the item port, /usr/bin/atoom-store-postgres), run twice in each pod: once for the counters and once for the limits. The chart names no image: set `repository`, and `tag` or `digest`.

### `storeDriver.repository`

Type: string. Default: `""`.

### `storeDriver.tag`

Type: string. Default: `""`.

### `storeDriver.digest`

Type: string. Default: `""`.

### `storeDriver.pullPolicy`

Type: one of `Always`, `IfNotPresent`, `Never`. Default: `IfNotPresent`.

### `storeDriver.startupProbe`

Type: boolean. Default: `true`.

A startup probe that runs the driver's `check` against the database, so that the service starts after its drivers can serve.

### `imagePullSecrets`

Type: list. Default: `[]`.

## `plans`

The Plan documents of the one product: exactly one of the two.

### `plans.inline`

Type: map. Default: `{}`.

File name to document. The chart makes a ConfigMap, and a change of it rolls the pods.

### `plans.existingConfigMap`

Type: string. Default: `""`.

A ConfigMap of the installation, and the names of the files in it. A change of it does not roll the pods by itself.

### `plans.files`

Type: list. Default: `[]`.

### `callers`

Type: list. Default: `[]`.

Who may call (required, at least one): a ServiceAccount and its rights. spend: Admit, Usage, GetLimit. limits: SetLimit, DeleteLimit, GetLimit, Usage. No wildcard and no `default` ServiceAccount.

```yaml
  - namespace: shop
    serviceAccount: shop-api
    rights: [spend]
    # Only for the NetworkPolicy: the pods of this caller in its namespace. Without it, the whole namespace may connect.
    podSelector: {}
```

## `tokens`

The projected ServiceAccount tokens that callers present. The audience is `quota-service.<project>`.

### `tokens.issuer`

Type: string. Default: `""`.

The issuer (iss) of the cluster's ServiceAccount tokens, as an exact string. Required.

### `tokens.jwksURL`

Type: string. Default: `""`.

The https URL of the key set; empty is the issuer's discovery document.

## `tokens.ca`

The CA of the key set's server; empty is the system's roots, or the cluster's CA with serviceAccountToken.

### `tokens.ca.configMapName`

Type: string. Default: `""`.

### `tokens.ca.secretName`

Type: string. Default: `""`.

### `tokens.ca.key`

Type: string. Default: `ca.crt`.

### `tokens.serviceAccountToken`

Type: boolean. Default: `false`.

Send the pod's own ServiceAccount token with the fetch of the keys, for an API server that asks for one. A projected token is mounted into the service container only.

### `tokens.maxLifetime`

Type: string. Default: `10m`.

The longest life of a token accepted, at most 10m.

## `tls`

The listener's certificate: a Secret of type kubernetes.io/tls, by name.

### `tls.secretName`

Type: string. Default: `""`.

Required, unless certificate.create is on (then empty is `<fullname>-tls`).

### `tls.certificate.create`

Type: boolean. Default: `false`.

Make a cert-manager Certificate for the Secret above.

### `tls.certificate.issuerRef.name`

Type: string. Default: `""`.

### `tls.certificate.issuerRef.kind`

Type: string. Default: `ClusterIssuer`.

### `tls.certificate.issuerRef.group`

Type: string. Default: `cert-manager.io`.

### `tls.certificate.dnsNames`

Type: list. Default: `[]`.

Empty is the Service's names in the cluster.

### `tls.certificate.duration`

Type: string. Default: `""`.

### `service.port`

Type: integer. Default: `8443`.

### `service.annotations`

Type: map. Default: `{}`.

### `health.port`

Type: integer. Default: `8081`.

### `metrics.enabled`

Type: boolean. Default: `false`.

### `metrics.port`

Type: integer. Default: `9090`.

## `timeouts`

Each value is a Go duration; empty leaves the program's default. The program refuses to start outside its bounds: the store limit is below the default deadline (1s), which is at most 4s, and the write limit (1s) is at most 3.5s.

### `timeouts.defaultDeadline`

Type: string. Default: `""`.

### `timeouts.store`

Type: string. Default: `""`.

### `timeouts.storeWrite`

Type: string. Default: `""`.

### `extraEnv`

Type: list. Default: `[]`.

Extra environment of the service container, such as the OTEL_ variables. No secret values: use valueFrom.

### `database.host`

Type: string. Default: `""`.

### `database.port`

Type: integer. Default: `5432`.

### `database.name`

Type: string. Default: `""`.

## `database.tls.ca`

The CA of the database server. With it the connection is verify-full. Required unless allowUnverified.

### `database.tls.ca.configMapName`

Type: string. Default: `""`.

### `database.tls.ca.secretName`

Type: string. Default: `""`.

### `database.tls.ca.key`

Type: string. Default: `ca.crt`.

### `database.tls.serverName`

Type: string. Default: `""`.

The name the server's certificate must hold; empty is the host.

### `database.tls.allowUnverified`

Type: boolean. Default: `false`.

Connect without verifying the server. Only for a trial.

## `database.counters`

Each part has a role of its own. auth: password reads the key `password` of the Secret; auth: certificate reads tls.crt and tls.key of it. The counters' and the limits' roles have SELECT, INSERT, UPDATE and DELETE only; the owner makes the tables.

### `database.counters.schema`

Type: string. Default: `quota_counters`.

### `database.counters.role`

Type: string. Default: `""`.

### `database.counters.secretName`

Type: string. Default: `""`.

### `database.counters.auth`

Type: one of `password`, `certificate`. Default: `password`.

### `database.limits.schema`

Type: string. Default: `quota_limits`.

### `database.limits.role`

Type: string. Default: `""`.

### `database.limits.secretName`

Type: string. Default: `""`.

### `database.limits.auth`

Type: one of `password`, `certificate`. Default: `password`.

### `database.owner.role`

Type: string. Default: `""`.

### `database.owner.secretName`

Type: string. Default: `""`.

### `database.owner.auth`

Type: one of `password`, `certificate`. Default: `password`.

## `schemaJob`

The hook Job that makes the two schemas' tables under the owner role (pre-install and pre-upgrade; Argo CD runs it before a sync). It is safe to run again: tables that are there and right are left as they are.

### `schemaJob.enabled`

Type: boolean. Default: `true`.

### `schemaJob.annotations`

Type: map. Default: `{}`.

### `schemaJob.backoffLimit`

Type: integer. Default: `6`.

### `schemaJob.activeDeadlineSeconds`

Type: integer. Default: `600`.

### `limits.writeMarker`

Type: boolean. Default: `false`.

Write the marker of the product into the limits' table, in the schema Job, with `quota-service init-limits`. For the FIRST install only, and then off again: init-limits fails when the marker is there already, and a marker written again into a table that was lost would hide the loss.

### `shutdown.preStopSeconds`

Type: integer. Default: `10`.

The pause between "not ready" and the closed port, in which the cluster takes the pod out of the Service.

### `shutdown.extraSeconds`

Type: integer. Default: `10`.

Added to preStopSeconds and the program's own 5 seconds, for the pod's terminationGracePeriodSeconds.

## `resources`

Limits in memory for each container. Measured on one computer only: about 36 to 38 MB for the service and for each driver. These limits are cautious first values and are to be measured in a cluster. No CPU limit: a throttled copy misses the store time of a question.

### `resources.service`

Type: map. Default:

```yaml
requests: {cpu: 50m, memory: 64Mi}
limits: {memory: 192Mi}
```

### `resources.driver`

Type: map. Default:

```yaml
requests: {cpu: 50m, memory: 64Mi}
limits: {memory: 192Mi}
```

### `resources.job`

Type: map. Default:

```yaml
requests: {cpu: 10m, memory: 64Mi}
limits: {memory: 192Mi}
```

### `serviceAccount.create`

Type: boolean. Default: `true`.

### `serviceAccount.name`

Type: string. Default: `""`.

Empty is the chart's full name. Never `default`.

### `serviceAccount.annotations`

Type: map. Default: `{}`.

### `podDisruptionBudget.enabled`

Type: boolean. Default: `true`.

### `podDisruptionBudget.maxUnavailable`

Type: integer or string. Default: `1`.

## `spread`

Spread the copies over nodes. DoNotSchedule keeps them apart strictly and needs as many nodes as copies.

### `spread.topologyKey`

Type: string. Default: `kubernetes.io/hostname`.

### `spread.whenUnsatisfiable`

Type: one of `ScheduleAnyway`, `DoNotSchedule`. Default: `ScheduleAnyway`.

### `podAnnotations`

Type: map. Default: `{}`.

### `podLabels`

Type: map. Default: `{}`.

### `nodeSelector`

Type: map. Default: `{}`.

### `tolerations`

Type: list. Default: `[]`.

### `affinity`

Type: map. Default: `{}`.

### `priorityClassName`

Type: string. Default: `""`.

## `networkPolicy`

Off by default. When on, database, and keys peers are required: the chart guesses no address.

### `networkPolicy.enabled`

Type: boolean. Default: `false`.

### `networkPolicy.databaseEgress`

Type: list. Default: `[]`.

Peers (NetworkPolicyPeer) of the database server, on database.port.

## `networkPolicy.keysEgress`

Peers and ports of the server of the token keys (the API server, or the issuer).

### `networkPolicy.keysEgress.to`

Type: list. Default: `[]`.

### `networkPolicy.keysEgress.port`

Type: integer. Default: `443`.

### `networkPolicy.dnsEgress`

Type: list. Default:

```yaml
- namespaceSelector:
    matchLabels:
      kubernetes.io/metadata.name: kube-system
  podSelector:
    matchLabels:
      k8s-app: kube-dns
```

### `networkPolicy.healthIngress`

Type: list. Default: `[]`.

More peers that may connect to the health port, if the CNI does not let the kubelet's probes through by itself.

### `networkPolicy.metricsIngress`

Type: list. Default: `[]`.

Peers that may scrape metrics, with metrics.enabled.

## `networkPolicy.telemetryEgress`

Peers that receive telemetry, and its port.

### `networkPolicy.telemetryEgress.to`

Type: list. Default: `[]`.

### `networkPolicy.telemetryEgress.port`

Type: integer. Default: `4318`.
