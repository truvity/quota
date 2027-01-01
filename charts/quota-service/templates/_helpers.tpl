{{- define "quota-service.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "quota-service.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := include "quota-service.name" . -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "quota-service.selectorLabels" -}}
app.kubernetes.io/name: {{ include "quota-service.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{/* The Deployment's pods, apart from those of the schema Job. */}}
{{- define "quota-service.serverLabels" -}}
{{ include "quota-service.selectorLabels" . }}
app.kubernetes.io/component: server
{{- end -}}

{{- define "quota-service.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "quota-service.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "quota-service.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "quota-service.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{- define "quota-service.image" -}}
{{- if .Values.image.digest -}}
{{ .Values.image.repository }}@{{ .Values.image.digest }}
{{- else -}}
{{ .Values.image.repository }}:{{ .Values.image.tag | default .Chart.AppVersion }}
{{- end -}}
{{- end -}}

{{- define "quota-service.driverImage" -}}
{{- with .Values.storeDriver -}}
{{- if .digest -}}
{{ .repository }}@{{ .digest }}
{{- else -}}
{{ .repository }}:{{ .tag }}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "quota-service.tlsSecretName" -}}
{{- .Values.tls.secretName | default (printf "%s-tls" (include "quota-service.fullname" .)) -}}
{{- end -}}

{{- define "quota-service.planConfigMap" -}}
{{- .Values.plans.existingConfigMap | default (printf "%s-plans" (include "quota-service.fullname" .)) -}}
{{- end -}}

{{- define "quota-service.planFiles" -}}
{{- if .Values.plans.existingConfigMap -}}
{{- .Values.plans.files | toJson -}}
{{- else -}}
{{- keys (.Values.plans.inline | default dict) | sortAlpha | toJson -}}
{{- end -}}
{{- end -}}

{{/* The ConfigMap data of the inline Plans: a document given as a map is written as JSON, a string as it is. */}}
{{- define "quota-service.planData" -}}
{{- range $name, $doc := .Values.plans.inline }}
{{ $name }}: {{ if kindIs "string" $doc }}{{ $doc | quote }}{{ else }}{{ toJson $doc | quote }}{{ end }}
{{- end }}
{{- end -}}

{{- define "quota-service.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end -}}

{{- define "quota-service.securityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
runAsNonRoot: true
capabilities:
  drop: [ALL]
{{- end -}}

{{/* The connection flags of the driver for one role. Called with (dict "root" $ "part" "counters|limits|owner" "schema" name). */}}
{{- define "quota-service.connectionArgs" -}}
{{- $db := .root.Values.database -}}
{{- $role := index $db .part -}}
- --host={{ $db.host }}
- --port={{ int $db.port }}
- --database={{ $db.name }}
- --user={{ $role.role }}
- --schema={{ .schema }}
{{- if eq $role.auth "password" }}
- --password-file=/etc/quota/db/{{ .part }}/password
{{- else }}
- --tls-cert=/etc/quota/db/{{ .part }}/tls.crt
- --tls-key=/etc/quota/db/{{ .part }}/tls.key
{{- end }}
{{- if or $db.tls.ca.configMapName $db.tls.ca.secretName }}
- --tls-ca=/etc/quota/db-ca/{{ $db.tls.ca.key }}
{{- with $db.tls.serverName }}
- --tls-server-name={{ . }}
{{- end }}
{{- end }}
{{- end -}}

{{/* The mounts of a container that connects as the role of a part. */}}
{{- define "quota-service.connectionMounts" -}}
- name: db-{{ .part }}
  mountPath: /etc/quota/db/{{ .part }}
  readOnly: true
{{- if or .root.Values.database.tls.ca.configMapName .root.Values.database.tls.ca.secretName }}
- name: db-ca
  mountPath: /etc/quota/db-ca
  readOnly: true
{{- end }}
{{- end -}}

{{- define "quota-service.connectionVolume" -}}
- name: db-{{ .part }}
  secret:
    secretName: {{ (index .root.Values.database .part).secretName }}
    defaultMode: 0440
{{- end -}}

{{- define "quota-service.dbCAVolume" -}}
{{- with .Values.database.tls.ca -}}
{{- if .configMapName -}}
- name: db-ca
  configMap:
    name: {{ .configMapName }}
{{- else if .secretName -}}
- name: db-ca
  secret:
    secretName: {{ .secretName }}
    defaultMode: 0440
    items:
      - key: {{ .key }}
        path: {{ .key }}
{{- end }}
{{- end }}
{{- end -}}

{{/* A native sidecar that serves one table on one socket. Called with (dict "root" $ "part" "counters|limits"). */}}
{{- define "quota-service.driverContainer" -}}
{{- $v := .root.Values -}}
{{- $schema := (index $v.database .part).schema -}}
- name: store-{{ .part }}
  image: {{ include "quota-service.driverImage" .root | quote }}
  imagePullPolicy: {{ $v.storeDriver.pullPolicy }}
  restartPolicy: Always
  args:
    - serve
    - --socket=/run/quota/{{ .part }}/store.sock
    {{- include "quota-service.connectionArgs" (dict "root" .root "part" .part "schema" $schema) | nindent 4 }}
  {{- if $v.storeDriver.startupProbe }}
  startupProbe:
    exec:
      command:
        - /usr/bin/atoom-store-postgres
        - check
        {{- include "quota-service.connectionArgs" (dict "root" .root "part" .part "schema" $schema) | nindent 8 }}
    periodSeconds: 5
    timeoutSeconds: 5
    failureThreshold: 30
  {{- end }}
  securityContext:
    {{- include "quota-service.securityContext" . | nindent 4 }}
  resources:
    {{- toYaml $v.resources.driver | nindent 4 }}
  volumeMounts:
    - name: socket-{{ .part }}
      mountPath: /run/quota/{{ .part }}
    {{- include "quota-service.connectionMounts" (dict "root" .root "part" .part) | nindent 4 }}
{{- end -}}
