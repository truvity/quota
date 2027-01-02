# quota-service

The Helm chart of `quota-service`: `quota.v1alpha1.QuotaService` over the network, **one installation for each product**,
beside that product ([record 0011](../../docs/decisions/0011-quota-service.md)). Each release publishes it as
`oci://ghcr.io/truvity/quota/charts/quota-service`, under quota's own version.

## What it makes

- A Deployment, 2 copies, that never drops below that number while it rolls. Each pod has three containers: two store drivers
  (native sidecars, one for the counters and one for the limits, each with a socket and a database role of its own) and the
  service.
- A ClusterIP Service, a ServiceAccount with no mounted token, a PodDisruptionBudget, a spread over nodes, a ConfigMap of the
  Plan (or a reference to yours), an optional cert-manager Certificate and an optional NetworkPolicy.
- A hook Job that makes the tables of the two schemas under an owner role, and on request writes the marker of the product.

It needs Kubernetes 1.30 or later.

## Before you install

**The database.** One PostgreSQL database, with three roles and two schemas. The drivers' roles read and write rows only; the
owner role makes the tables. The store drivers' command line has no grants, so run this once yourself (names are the example's;
give the roles a password or a client certificate as your installation does):

```sql
CREATE ROLE quota_owner LOGIN;
CREATE ROLE quota_counters LOGIN;
CREATE ROLE quota_limits LOGIN;
-- The driver's create-schema needs this even when the schema exists.
GRANT CREATE ON DATABASE shop_quota TO quota_owner;

CREATE SCHEMA quota_counters AUTHORIZATION quota_owner;
CREATE SCHEMA quota_limits AUTHORIZATION quota_owner;
GRANT USAGE ON SCHEMA quota_counters TO quota_counters;
GRANT USAGE ON SCHEMA quota_limits TO quota_limits;
ALTER DEFAULT PRIVILEGES FOR ROLE quota_owner IN SCHEMA quota_counters
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO quota_counters;
ALTER DEFAULT PRIVILEGES FOR ROLE quota_owner IN SCHEMA quota_limits
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO quota_limits;
```

A product that moves from the library or the sidecar keeps its counters: set `database.counters.schema` to the schema that
holds them and grant the counters' role on the tables that are there ([record 0011, "Moving a product"](../../docs/decisions/0011-quota-service.md#moving-a-product)).
The limits' table is backed up; the counters' may be lost at a price the product knows.

**Secrets and certificates,** in the release's namespace. The chart holds no secret value; it names yours.

| What | Shape |
|---|---|
| `database.<part>.secretName` (`counters`, `limits`, `owner`) | key `password`; with `auth: certificate`, keys `tls.crt` and `tls.key` |
| `database.tls.ca` | a ConfigMap or Secret with the CA of the database server |
| `tls.secretName` | `kubernetes.io/tls`: the certificate of the Service's names |

**The store driver's image.** The chart names none: set `storeDriver.repository`, and `storeDriver.tag` or `digest`, to
atoom's PostgreSQL driver of the version that quota's `go.mod` requires.

## A complete example

A made-up product `example-shop`. Its API server may spend; its billing program may also set limits, under a ServiceAccount of
its own.

```yaml
# values.yaml
project: example-shop                    # the token audience is quota-service.example-shop

plans:
  inline:
    example-shop.json:
      kind: QuotaPlan
      product: example-shop
      lines:
        - {meter: exports, period: month, ceiling: 100, scope: customer, fail: closed}
        - {meter: previews, period: day, ceiling: 1000, scope: customer, fail: open}

callers:
  - {namespace: shop, serviceAccount: shop-api, rights: [spend], podSelector: {matchLabels: {app: shop-api}}}
  - {namespace: shop, serviceAccount: shop-billing, rights: [limits], podSelector: {matchLabels: {app: shop-billing}}}

tokens:
  issuer: https://kubernetes.default.svc.cluster.local   # your cluster's issuer, exactly
  jwksURL: https://kubernetes.default.svc.cluster.local/openid/v1/jwks
  serviceAccountToken: true              # the API server asks for a token; no other right is needed

tls:
  certificate:
    create: true
    issuerRef: {name: internal-ca, kind: ClusterIssuer}

storeDriver:
  repository: registry.example.com/atoom-store-postgres
  tag: "0.45.0"

database:
  host: shop-db-rw.shop.svc
  name: shop_quota
  tls:
    ca: {configMapName: shop-db-ca}
  counters: {role: quota_counters, secretName: quota-db-counters}
  limits: {role: quota_limits, secretName: quota-db-limits}
  owner: {role: quota_owner, secretName: quota-db-owner}

networkPolicy:
  enabled: true
  databaseEgress:
    - podSelector: {matchLabels: {app: shop-db}}
  keysEgress:
    to:
      - ipBlock: {cidr: 192.0.2.10/32}   # your API server
    port: 6443
```

## Install, upgrade, retry, loss

The limits' table holds a marker of the product. Without it, a customer for whom no limit is found is not given the Plan's
ceiling: the store counts as having given no verdict, so each line's fail mode decides in `Admit`, and the other calls
answer `unavailable`. `limits.writeMarker` writes the marker, through `quota-service init-limits`.

**The first install.** Turn `limits.writeMarker` on once.

```sh
helm install quota oci://ghcr.io/truvity/quota/charts/quota-service --version X.Y.Z -n shop -f values.yaml --set limits.writeMarker=true
```

With Argo CD, see [below](#with-argo-cd).

**An upgrade.** Leave `limits.writeMarker` off. The schema Job runs before every install and upgrade, leaves tables that are
there as they are, and is safe to run again. The marker is not touched.

**A first install that is retried after the marker was written.** Turn `limits.writeMarker` off and install again. With it on,
`init-limits` fails with "the marker is there already", and so does the release. Uninstalling the release does not remove the
database, so the marker stays. `init-limits` never overwrites the marker of another product.

**The limits' table is lost.** Restore it from its backup: the marker comes back with the data, and if it does not, the restore
is not complete. Do not turn `limits.writeMarker` on to make the errors stop. The next upgrade makes an empty table without a
marker (if the schema went with the table, run its SQL above first), and the service keeps treating it as a store that gives no
verdict. Only with no backup: write the marker once and set every customer's limit again with `SetLimit`. Until a customer's
limit is set, that customer gets the Plan's ceiling.

## With Argo CD

The chart has **not been run under Argo CD yet**. What follows is read from the templates.

- **The schema Job and what it needs from the chart** (its ServiceAccount, its NetworkPolicy, and with the marker the ConfigMap of
  the Plans) are Helm hooks, `pre-install` and `pre-upgrade`. Argo CD runs them as PreSync, before every other object of the
  application.
- **So what the Job uses must exist before the sync:** the Secret of the owner role (with the marker, also that of the limits'
  role), the CA of the database server, the roles and the schemas, and, with the marker and `plans.existingConfigMap`, that
  ConfigMap. Do not make them in the same application, such as by an ExternalSecret: it is applied after the Job that waits
  for it.
- **The marker takes two commits:** one with `limits.writeMarker` on, one good sync, then one with it off.
- **A later sync with it on fails in the Job,** before the Deployment is touched: the running copies stay, and your changes do
  not arrive.
- **Never leave it on.** After a loss of the limits' table it would write a marker into the empty table and hide the loss.

## Back up and restore the limits' table

**What to back up:** the schema of the limits (`database.limits.schema`, `quota_limits` in the example) in the service's database.
It holds the customers' limits and the marker, one more row of the same table. The chart makes no backup.

**The backup of the limits must be restorable alone,** without taking the product's own data back with it. A restore of a whole
database server to a point in time is not that, if the server also holds the product's data. A dump of the schema is:

```sh
pg_dump -h <host> -U quota_owner -d shop_quota -n quota_limits -Fc -f quota_limits.dump
```

The counters' schema needs no backup if you can accept that every customer starts the period again from 0.

**Restore** into a database that has the three roles. (Tried on 2027-01-02 with PostgreSQL 18, the driver of the version in
`go.mod` and `trust` sign-in: the marker, the grants and the default privileges came back, and the running driver needed no
restart.) While the table is missing or has no marker, the store gives no verdict:
`Admit` follows each line's fail mode, so a line that fails open lets work pass uncounted, and the other calls answer
`unavailable`. Keep `limits.writeMarker` off.

1. If the schema is still there, drop it: `DROP SCHEMA quota_limits CASCADE;`
2. Restore it, as a superuser or as `quota_owner`. The dump brings the schema's grants and default privileges with it:
   `pg_restore -h <host> -U quota_owner -d shop_quota quota_limits.dump`

**Changes of limits after the backup are lost, and have to be set again.** The restored marker makes the table look right, so the service believes what
is in it. A limit written after the backup is the older one, or missing, and a missing limit means the Plan's ceiling: a blocked
customer is let in and a paying one is cut. A limit deleted after the backup is back. The program that writes limits sends the
current limit of every such customer with `SetLimit`; if it cannot tell which changed, of every customer.

**With no backup,** the limits are gone: see "The limits' table is lost" above.

## Calling it

A caller presents a projected ServiceAccount token on every call, with the audience `quota-service.<project>` and a life of at
most 10 minutes:

```yaml
volumes:
  - name: quota-token
    projected:
      sources:
        - serviceAccountToken: {path: token, audience: quota-service.example-shop, expirationSeconds: 600}
```

The address is `https://<release>-quota-service.<namespace>.svc:8443`.

## Connections

With `networkPolicy.enabled` the pods may do this and nothing else.

| Direction | Peer | Port | Why |
|---|---|---|---|
| in | the namespaces of `callers` (their pods, with a `podSelector`) | `service.port` | the calls |
| in | the kubelet | `health.port` | probes; node traffic is let through by Kubernetes, `healthIngress` if your CNI differs |
| in | `metricsIngress` | `metrics.port` | scraping, with `metrics.enabled` |
| out | `databaseEgress` | `database.port` | the two drivers, and the schema Job |
| out | `dnsEgress` | 53 | names |
| out | `keysEgress` | `keysEgress.port` | the keys that verify the callers' tokens |
| out | `telemetryEgress` | its port | OTLP, if `extraEnv` names a collector |

A NetworkPolicy cannot select a ServiceAccount. Who may call is decided by the service; the policy only narrows who can reach it.

## Running it

- **A new Plan** in `plans.inline` rolls the pods. With `plans.existingConfigMap` restart the Deployment yourself.
- **A new caller** is a new value in `callers` and rolls the pods.
- **A clean stop:** when a pod is deleted the cluster takes it out of the Service while `preStop` sleeps
  `shutdown.preStopSeconds`; then the service closes its port, finishes its calls in 5 seconds and ends, and the drivers stop
  after it.
- **The store's time limit** is 150 ms by default (`timeouts.store`). When the store does not answer in it, **the store gave no
  verdict**, and the line's fail mode decides: `UNAVAILABLE`, or `ADMITTED` with `flagged`. The attempt may still have been
  counted. This is not **no answer**, which is the service not answering the product. With many questions at once for one
  customer, each waits for that customer's row, so on a slow database disk the store gives no verdict for some of them at that
  default. Measure on your own storage before you depend on it.
- **Memory limits** are cautious first values and are to be measured in a cluster.
- `copy-limits` is not run by the chart.
