# Install quota-service

How to install `quota-service` in your Kubernetes cluster, beside your product, so that your programs can ask it whether a customer may do one more. You install **one service for each product**. It keeps the count and each customer's limit in your PostgreSQL.

**State: released, and early.** These pages describe version 0.9.0. It has **not been run in a Kubernetes cluster**: the chart is rendered and checked by tests, and the service is tested as two copies on one computer with PostgreSQL 18. Before version 1.0 a release may change the API.

The words of this page: a **meter** is a named thing you count, such as `exports`. A **limit** is the highest count in one period. The **Plan** is the file that lists your meters and their default limits. A **store driver** is a small program that runs beside the service and talks to the database for it; the **store** is what it serves.

## What you need first

- **Kubernetes 1.30 or later**, and Helm.
- **A PostgreSQL database** with two schemas for quota, and someone who may create roles and schemas in it.
- **atoom's PostgreSQL driver, as a container image.** quota does not ship it and the chart names no image. It is the store driver `store/postgres` of atoom, version 0.45.0, with the program at `/usr/bin/atoom-store-postgres`. Get it from [atoom's PostgreSQL store](https://atoom.id/store/postgres#get-it). That page shows atoom's newest version: write 0.45.0 in its commands, because quota 0.9.0 is tested with that one. For all of atoom see [atoom.id/get](https://atoom.id/get). Put the image in a registry that your cluster can pull from.
- **A certificate for the service.** A Secret of type `kubernetes.io/tls` for the Service's names, or [cert-manager](https://cert-manager.io) with an issuer, and the chart makes the request.
- **The CA of your database server**, so that the connection is verified.
- **A ServiceAccount of its own for each program that calls.** `default` is refused. The caller proves who it is with a ServiceAccount token (a short-lived token that Kubernetes gives a pod).
- **The issuer of your cluster's ServiceAccount tokens**, as an exact string.

**Permissions.** In the database the service uses three roles that you create below; the two roles it runs with can read and write rows only. In the cluster, whoever installs needs the right to create, in the release's namespace, what the chart creates and what you create in step 2:

| Kind | When the chart creates it |
|---|---|
| Deployment, Service | always |
| ServiceAccount, for the service | unless `serviceAccount.create` is off |
| PodDisruptionBudget | unless `podDisruptionBudget.enabled` is off |
| ConfigMap, of the Plan | with `plans.inline` |
| Certificate (cert-manager) | with `tls.certificate.create` |
| NetworkPolicy | with `networkPolicy.enabled` |
| Job, and a ServiceAccount of its own | unless `schemaJob.enabled` is off |
| a second ConfigMap and NetworkPolicy, for the Job | the ConfigMap with `limits.writeMarker` and `plans.inline`, the NetworkPolicy with `networkPolicy.enabled` |
| Secret and ConfigMap | you create them in step 2, not the chart |

Helm also keeps its own record of the release in the namespace, by default in a Secret. The chart creates nothing outside the namespace: no ClusterRole and no other object of the whole cluster. The `ClusterIssuer` of the example is yours and has to be there already.

The example below is a made-up product, `example-shop`, in the namespace `shop`, with the Helm release named `quota`.

## Before you start

[Check the release](check-a-release.md) that you are going to install.

The namespace must exist before step 2:

```sh
kubectl create namespace shop
```

## 1. Create the database roles and schemas

The store drivers cannot grant rights, so you run this once, in your database (here `shop_quota`):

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

Then give each role a password or a client certificate, as your database is set up.

If your product already counts with the quota library or sidecar, it can keep its counters: read [how to move](older-ways.md#how-to-move) before you go on.

## 2. Create the Secrets

The chart holds no secret value. It names yours, in the release's namespace.

| What | Shape |
|---|---|
| `database.<part>.secretName`, for `counters`, `limits` and `owner` | key `password`; with `auth: certificate`, keys `tls.crt` and `tls.key` |
| `database.tls.ca` | a ConfigMap or Secret with the CA of the database server |
| `tls.secretName` | `kubernetes.io/tls`: the certificate of the Service's names. Not needed if the chart asks cert-manager for it |

With passwords, each from a file that holds the password and no line break:

```sh
kubectl -n shop create secret generic quota-db-counters \
  --from-file=password=./counters.password
kubectl -n shop create secret generic quota-db-limits \
  --from-file=password=./limits.password
kubectl -n shop create secret generic quota-db-owner \
  --from-file=password=./owner.password
kubectl -n shop create configmap shop-db-ca \
  --from-file=ca.crt=./ca.crt
```

## 3. Write values.yaml

The shop's backend (`shop-api`) may spend (ask for one more). Its billing program (`shop-billing`) may set limits, under a ServiceAccount of its own.

Find the issuer of your cluster's tokens first. Take `issuer` from this, exactly:

```sh
kubectl get --raw /.well-known/openid-configuration
```

```yaml
# values.yaml
project: example-shop   # audience: quota-service.example-shop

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
  issuer: https://kubernetes.default.svc.cluster.local
  # where the keys are; see below
  jwksURL: https://kubernetes.default.svc.cluster.local/openid/v1/jwks
  serviceAccountToken: true   # send a token when fetching the keys

tls:
  certificate:
    create: true
    issuerRef: {name: internal-ca, kind: ClusterIssuer}

storeDriver:
  # your copy of atoom's driver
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
    # example: the labels of your database's pods
    - podSelector: {matchLabels: {app: shop-db}}
  keysEgress:
    to:
      - ipBlock: {cidr: 192.0.2.10/32}   # example: your API server
    port: 6443                           # example: its port
```

**The keys that verify the tokens.** Without `jwksURL`, the service reads the issuer's discovery document (the command above shows it) and fetches the keys from its `jwks_uri`. Set `jwksURL` when your pods cannot use that address. The values above are for a cluster whose issuer is the API server inside the cluster: its `jwks_uri` is often an address of one node. With a public issuer, as many hosted clusters have, leave out `jwksURL` and `serviceAccountToken`.

**The API server's address.** `192.0.2.10/32` and port `6443` are examples. With `networkPolicy.enabled`, put the address and port of your API server there, or of your issuer's server. Most network plugins need the address behind the `kubernetes` Service, which this shows:

```sh
kubectl -n default get endpointslices \
  -l kubernetes.io/service-name=kubernetes
```

In the Plan, `ceiling` is the default limit, and `fail` says what a question gets when the store does not answer: `closed` refuses the work, `open` lets it run. Every value of the chart is in [Chart values](../reference/chart-values.md).

## 4. Install, and write the marker

The limits' table must hold a **marker** of your product. It is how the service tells a table that is really empty of limits from one that was lost. Without it, a customer for whom no limit is found is not given the Plan's default: the store counts as not answering.

Turn `limits.writeMarker` on for this first install only:

```sh
helm install quota \
  oci://ghcr.io/truvity/quota/charts/quota-service \
  --version 0.9.0 -n shop -f values.yaml \
  --set limits.writeMarker=true
```

A Job makes the tables under the owner role and writes the marker before the service starts. With Argo CD, do not use this command: see [With Argo CD](operate.md#with-argo-cd).

## 5. Turn the marker off

Upgrade once without the `--set`, so that the setting is off from now on:

```sh
helm upgrade quota \
  oci://ghcr.io/truvity/quota/charts/quota-service \
  --version 0.9.0 -n shop -f values.yaml
```

Never leave it on. After a loss of the limits' table it would write a marker into the empty table and hide the loss.

**A first install that failed after the marker was written** is retried with `limits.writeMarker` off. Run `helm uninstall quota -n shop` first: Helm does not install over a failed release. With it on, it fails with "the marker is there already". Removing the release does not remove the database, so the marker stays.

## 6. See that it runs

```sh
kubectl -n shop rollout status deployment/quota-quota-service
kubectl -n shop logs deployment/quota-quota-service \
  -c quota-service
```

The log has a line `quota-service serves`, with the version, the audience, the callers and the product.

## The CA for your programs

A program that calls must trust the certificate of the service. With cert-manager and an issuer that is a CA, the certificate's Secret holds the CA as `ca.crt`. Put it in a ConfigMap in the namespace of each caller:

```sh
kubectl -n shop get secret quota-quota-service-tls \
  -o jsonpath='{.data.ca\.crt}' | base64 -d > quota-ca.crt
kubectl -n shop create configmap quota-ca \
  --from-file=ca.crt=quota-ca.crt
```

If the Secret has no `ca.crt`, or you made the certificate yourself, take the CA from whoever issues it. The ConfigMap is a copy: change it when the CA changes.

## What is now in the namespace

- A Deployment of 2 copies. Each pod has the service and two store drivers, one for the counters and one for the limits, each with a database role of its own.
- A ClusterIP Service, a ServiceAccount whose token is not mounted by itself (the pod gets one short-lived token, to fetch the keys), a PodDisruptionBudget, a ConfigMap of the Plan, and, as set, a cert-manager Certificate and a NetworkPolicy.
- A Job before each install and upgrade that makes the tables.

The address for your programs is `https://quota-quota-service.shop.svc:8443`.

## Who can connect

With `networkPolicy.enabled` the pods may do this and nothing else. Check the rows against your network before you turn it on.

| Direction | Peer | Port | Why |
|---|---|---|---|
| in | the namespaces of `callers` (their pods, with a `podSelector`) | `service.port` | the calls |
| in | the kubelet | `health.port` | probes; Kubernetes lets node traffic through, `healthIngress` if your network plugin differs |
| in | `metricsIngress` | `metrics.port` | metrics, with `metrics.enabled` |
| out | `databaseEgress` | `database.port` | the two drivers, and the Job |
| out | `dnsEgress` | 53 | names |
| out | `keysEgress` | `keysEgress.port` | the keys that verify the callers' tokens |
| out | `telemetryEgress` | its port | OpenTelemetry, if `extraEnv` names a collector |

A NetworkPolicy cannot select a ServiceAccount. Who may call is decided by the service; the policy only narrows who can reach it.

See also: [operate it](operate.md), [back up the limits](back-up.md), and [all of the Go client](../reference/go-client.md).

**Next:** [connect a product](connect.md).
