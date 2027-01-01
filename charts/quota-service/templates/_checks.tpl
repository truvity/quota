{{/*
What the chart refuses to render. Each is a setting that the programs reject at start, or that would leave the service open or
half-installed. testdata/refusals.txt holds each of them.
*/}}
{{- define "quota-service.check" -}}
{{- $v := .Values -}}
{{- if not $v.project -}}
{{- fail "quota-service: set `project`: the audience of the callers' tokens is quota-service.<project>" -}}
{{- end -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$" $v.project) -}}
{{- fail "quota-service: `project` is a lower-case name of letters, digits, '-' and '.'" -}}
{{- end -}}
{{- if and (lt (int $v.replicaCount) 2) (not $v.allowSingleCopy) -}}
{{- fail "quota-service: fewer than 2 copies is refused: set `allowSingleCopy: true` to accept that paid work stops, or runs without a limit, while the one copy is away" -}}
{{- end -}}

{{- if not $v.callers -}}
{{- fail "quota-service: `callers` is empty: the service has no default caller, so name at least one ServiceAccount" -}}
{{- end -}}
{{- $seen := dict -}}
{{- range $c := $v.callers -}}
{{- $ns := toString ($c.namespace | default "") -}}
{{- $sa := toString ($c.serviceAccount | default "") -}}
{{- if or (contains "*" $ns) (contains "*" $sa) -}}
{{- fail "quota-service: a wildcard is not a caller: name each namespace and ServiceAccount" -}}
{{- end -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$" $ns) -}}
{{- fail (printf "quota-service: a caller's `namespace` is not a Kubernetes namespace name: %q" $ns) -}}
{{- end -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$" $sa) -}}
{{- fail (printf "quota-service: a caller's `serviceAccount` is not a ServiceAccount name: %q" $sa) -}}
{{- end -}}
{{- if eq $sa "default" -}}
{{- fail "quota-service: the `default` ServiceAccount is not a caller: give the program an account of its own" -}}
{{- end -}}
{{- if not $c.rights -}}
{{- fail (printf "quota-service: the caller %s/%s has no rights: spend, limits or both" $ns $sa) -}}
{{- end -}}
{{- range $r := $c.rights -}}
{{- if not (has $r (list "spend" "limits")) -}}
{{- fail (printf "quota-service: the rights are only `spend` and `limits`, not %q" (toString $r)) -}}
{{- end -}}
{{- end -}}
{{- $key := printf "%s/%s" $ns $sa -}}
{{- if hasKey $seen $key -}}
{{- fail (printf "quota-service: the caller %s is listed twice" $key) -}}
{{- end -}}
{{- $_ := set $seen $key true -}}
{{- end -}}

{{- if eq (empty $v.plans.inline) (empty $v.plans.existingConfigMap) -}}
{{- fail "quota-service: give the Plan in exactly one way: `plans.inline` or `plans.existingConfigMap`" -}}
{{- end -}}
{{- if and $v.plans.existingConfigMap (not $v.plans.files) -}}
{{- fail "quota-service: `plans.existingConfigMap` needs `plans.files`, the names of the Plan documents in it" -}}
{{- end -}}

{{- if not $v.tokens.issuer -}}
{{- fail "quota-service: set `tokens.issuer`, the issuer of the cluster's ServiceAccount tokens" -}}
{{- end -}}
{{- if not (regexMatch "^([0-9]+(\\.[0-9]+)?(ns|us|ms|s|m|h))+$" $v.tokens.maxLifetime) -}}
{{- fail "quota-service: `tokens.maxLifetime` is a Go duration such as 10m" -}}
{{- end -}}
{{- if gt (float64 (include "quota-service.seconds" $v.tokens.maxLifetime)) 600.0 -}}
{{- fail "quota-service: `tokens.maxLifetime` is at most 10m: a stolen token of a caller that may spend can use up a customer's month" -}}
{{- end -}}
{{- if and (not $v.tls.secretName) (not $v.tls.certificate.create) -}}
{{- fail "quota-service: set `tls.secretName`, or `tls.certificate.create` for cert-manager to make the Secret" -}}
{{- end -}}
{{- if and $v.tls.certificate.create (not $v.tls.certificate.issuerRef.name) -}}
{{- fail "quota-service: `tls.certificate.create` needs `tls.certificate.issuerRef.name`" -}}
{{- end -}}

{{- if not $v.storeDriver.repository -}}
{{- fail "quota-service: set `storeDriver.repository`, the image of the PostgreSQL store driver" -}}
{{- end -}}
{{- if and (not $v.storeDriver.tag) (not $v.storeDriver.digest) -}}
{{- fail "quota-service: set `storeDriver.tag` or `storeDriver.digest`" -}}
{{- end -}}

{{- $db := $v.database -}}
{{- if or (not $db.host) (not $db.name) -}}
{{- fail "quota-service: set `database.host` and `database.name`" -}}
{{- end -}}
{{- $parts := list "counters" "limits" -}}
{{- if $v.schemaJob.enabled -}}
{{- $parts = append $parts "owner" -}}
{{- end -}}
{{- range $part := $parts -}}
{{- $p := index $db $part -}}
{{- if or (not $p.role) (not $p.secretName) -}}
{{- fail (printf "quota-service: set `database.%s.role` and `database.%s.secretName`: each part has a role of its own" $part $part) -}}
{{- end -}}
{{- end -}}
{{- if eq $db.counters.schema $db.limits.schema -}}
{{- fail "quota-service: `database.counters.schema` and `database.limits.schema` are one: the limits have a table of their own" -}}
{{- end -}}
{{- if eq $db.counters.role $db.limits.role -}}
{{- fail "quota-service: the counters and the limits have one database role: each has its own" -}}
{{- end -}}
{{- if and $v.schemaJob.enabled (or (eq $db.owner.role $db.counters.role) (eq $db.owner.role $db.limits.role)) -}}
{{- fail "quota-service: `database.owner.role` is a runtime role: the drivers' roles may not make tables" -}}
{{- end -}}
{{- $ca := $db.tls.ca -}}
{{- if and $ca.configMapName $ca.secretName -}}
{{- fail "quota-service: `database.tls.ca` names a ConfigMap and a Secret: one of them" -}}
{{- end -}}
{{- if not (or $ca.configMapName $ca.secretName) -}}
{{- if not $db.tls.allowUnverified -}}
{{- fail "quota-service: set `database.tls.ca`, so that the database server is verified (`database.tls.allowUnverified: true` is for a trial only)" -}}
{{- end -}}
{{- range $part := $parts -}}
{{- if eq (index $db $part).auth "certificate" -}}
{{- fail "quota-service: a client certificate needs `database.tls.ca`" -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if and $v.limits.writeMarker (not $v.schemaJob.enabled) -}}
{{- fail "quota-service: `limits.writeMarker` runs in the schema Job: `schemaJob.enabled` is off" -}}
{{- end -}}

{{- if eq (include "quota-service.serviceAccountName" .) "default" -}}
{{- fail "quota-service: the service does not run as the `default` ServiceAccount" -}}
{{- end -}}
{{- if not (include "quota-service.serviceAccountName" .) -}}
{{- fail "quota-service: `serviceAccount.create` is off, so set `serviceAccount.name`" -}}
{{- end -}}

{{- if $v.networkPolicy.enabled -}}
{{- if not $v.networkPolicy.databaseEgress -}}
{{- fail "quota-service: `networkPolicy.databaseEgress` is empty: name the database's peers, or the pods cannot reach it" -}}
{{- end -}}
{{- if not $v.networkPolicy.keysEgress.to -}}
{{- fail "quota-service: `networkPolicy.keysEgress.to` is empty: name the server of the token keys, or no caller can be verified" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* Seconds of a Go duration of h, m, s, ms, us and ns parts. */}}
{{- define "quota-service.seconds" -}}
{{- $total := 0.0 -}}
{{- range $part := regexFindAll "[0-9]+(\\.[0-9]+)?(ns|us|ms|h|m|s)" . -1 -}}
{{- $n := float64 (regexFind "^[0-9.]+" $part) -}}
{{- $unit := regexFind "(ns|us|ms|h|m|s)$" $part -}}
{{- $mult := get (dict "h" 3600.0 "m" 60.0 "s" 1.0 "ms" 0.001 "us" 0.000001 "ns" 0.000000001) $unit -}}
{{- $total = addf $total (mulf $n $mult) -}}
{{- end -}}
{{- $total -}}
{{- end -}}
