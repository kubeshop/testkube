{{/*
Expand the name of the chart.
*/}}
{{- define "testkube-api.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "testkube-api.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
API labels
*/}}
{{- define "testkube-api.labels" -}}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{ include "global.labels.standard" . }}
{{ include "testkube-api.selectorLabels" . }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "testkube-api.selectorLabels" -}}
app.kubernetes.io/name: {{ include "testkube-api.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Monitoring labels
*/}}
{{- define "testkube-api.monitoring" -}}
app: prometheus
{{- end }}

{{/*
Create the name of the service account to use
*/}}
{{- define "testkube-api.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "testkube-api.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Create the name of the test service account to use
*/}}
{{- define "testkube-api.testServiceAccountName" -}}
{{- if .Values.testServiceAccount.create }}
{{- $prefix := default (include "testkube-api.fullname" .) .Values.jobServiceAccountName }}
{{- printf "%s-%s" $prefix "tests-job" }}
{{- else }}
{{- default "default" .Values.jobServiceAccountName }}
{{- end }}
{{- end }}

{{/*
Define API image
*/}}
{{- define "testkube-api.image" -}}
{{- $registryName := .Values.image.registry -}}
{{- $repositoryName := .Values.image.repository -}}
{{- $tag := default .Chart.AppVersion .Values.image.tag | toString -}}
{{- $tagSuffix := .Values.image.tagSuffix -}}
{{- $separator := ":" -}}
{{- if .Values.image.digest }}
    {{- $separator = "@" -}}
    {{- $tag = .Values.image.digest | toString -}}
{{- end -}}
{{- if .Values.global }}
    {{- if .Values.global.testkubeVersion -}}
        {{- $tag = .Values.global.testkubeVersion | toString -}}
    {{- end -}}
    {{- if .Values.global.imageRegistry }}
        {{- printf "%s/%s%s%s%s" .Values.global.imageRegistry $repositoryName $separator $tag $tagSuffix -}}
    {{- else -}}
        {{- printf "%s/%s%s%s%s" $registryName $repositoryName $separator $tag $tagSuffix -}}
    {{- end -}}
{{- else -}}
    {{- printf "%s/%s%s%s%s" $registryName $repositoryName $separator $tag $tagSuffix -}}
{{- end -}}
{{- end -}}

{{/*
Define API environment in agent mode
*/}}
{{- define "testkube-api.env-agent-mode" -}}
{{- if .Values.cloud.key -}}
{{ include "testkube-api.credentials.env" (dict "root" . "name" "TESTKUBE_PRO_API_KEY" "value" .Values.cloud.key) }}
- name: TESTKUBE_PRO_AGENT_ID
  value: "{{ .Values.cloud.agentId }}"
{{- else if .Values.cloud.existingSecret.key -}}
- name: TESTKUBE_PRO_API_KEY
  valueFrom:
    secretKeyRef:
      key: {{ .Values.cloud.existingSecret.key }}
      name: {{ .Values.cloud.existingSecret.name }}
{{- end }}
- name: RUNNER_IS_GLOBAL
  value: "true"
{{- if .Values.cloud.url }}
- name: TESTKUBE_CLOUD_URL
  value:  {{ tpl .Values.cloud.url $ | quote }}
- name: TESTKUBE_PRO_URL
  value:  {{ tpl .Values.cloud.url $ | quote }}
{{- end }}
{{- if .Values.cloud.uiUrl}}
- name: TESTKUBE_CLOUD_UI_URL
  value: {{ tpl .Values.cloud.uiUrl $ | quote }}
- name: TESTKUBE_PRO_UI_URL
  value: {{ tpl .Values.cloud.uiUrl $ | quote }}
{{- end}}
{{- if not .Values.cloud.tls.enabled }}
- name: TESTKUBE_PRO_TLS_INSECURE
  value:  "true"
{{- end }}
{{- if .Values.cloud.tls.certificate.secretRef }}
- name: TESTKUBE_PRO_TLS_SECRET
  value: {{ .Values.cloud.tls.certificate.secretRef }}
- name: TESTKUBE_PRO_CERT_FILE
  value:  {{ .Values.cloud.tls.certificate.certFile }}
- name: TESTKUBE_PRO_KEY_FILE
  value: {{ .Values.cloud.tls.certificate.keyFile }}
- name: TESTKUBE_PRO_CA_FILE
  value: {{ .Values.cloud.tls.certificate.caFile }}
{{- end }}
- name: TESTKUBE_PRO_SKIP_VERIFY
  value:  "{{ if hasKey .Values.global.tls "skipVerify" }}{{ .Values.global.tls.skipVerify }}{{ else }}{{ .Values.cloud.tls.skipVerify }}{{ end }}"
{{- if .Values.cloud.orgId }}
- name: TESTKUBE_PRO_ORG_ID
  value:  "{{ .Values.cloud.orgId }}"
{{- end}}
{{- if .Values.cloud.existingSecret.orgId }}
- name: TESTKUBE_PRO_ORG_ID
  valueFrom:
    secretKeyRef:
      key: {{ .Values.cloud.existingSecret.orgId }}
      name: {{ .Values.cloud.existingSecret.name }}
{{- end}}
{{- if .Values.cloud.envId }}
- name: TESTKUBE_PRO_ENV_ID
  value:  "{{ .Values.cloud.envId }}"
{{- end}}
{{- if .Values.cloud.existingSecret.envId }}
- name: TESTKUBE_PRO_ENV_ID
  valueFrom:
    secretKeyRef:
      key: {{ .Values.cloud.existingSecret.envId }}
      name: {{ .Values.cloud.existingSecret.name }}
{{- end}}
{{- if .Values.cloud.migrate }}
- name: TESTKUBE_PRO_MIGRATE
  value:  "{{ .Values.cloud.migrate }}"
{{- end}}
- name: "NATS_EMBEDDED"
  value: "{{ .Values.nats.embedded }}"
{{- if .Values.nats.uri }}
{{- include "testkube-api.credentials.env" (dict "root" . "name" "NATS_URI" "value" .Values.nats.uri) | nindent 0 }}
{{- else }}
- name: NATS_URI
  {{- if .Values.nats.secretName }}
  valueFrom:
    secretKeyRef:
      name: {{ .Values.nats.secretName }}
      key: {{ .Values.nats.secretKey }}
  {{- else }}
  value: "nats://{{ .Release.Name }}-nats"
  {{- end }}
{{- end }}
- name: "NATS_SECURE"
  value: "{{ .Values.nats.tls.enabled }}"
{{- if .Values.nats.tls.certSecret.enabled }}
- name: "NATS_CERT_FILE"
  value:  "{{ .Values.nats.tls.certSecret.baseMountPath }}/{{ .Values.nats.tls.certSecret.certFile }}"
- name: "NATS_KEY_FILE"
  value: "{{ .Values.nats.tls.certSecret.baseMountPath }}/{{ .Values.nats.tls.certSecret.keyFile }}"
{{- if .Values.nats.tls.mountCACertificate }}
- name: "NATS_CA_FILE"
  value: "{{ .Values.nats.tls.certSecret.baseMountPath }}/{{ .Values.nats.tls.certSecret.caFile }}"
{{- end }}
{{- end }}
- name: "SCRAPPERENABLED"
  value:  "{{ .Values.storage.scrapperEnabled }}"
- name: "COMPRESSARTIFACTS"
  value:  "{{ .Values.storage.compressArtifacts }}"
- name: "ARTIFACTS_STORAGE"
  {{- if .Values.storage.storage }}
  value:  "{{ .Values.storage.storage }}"
  {{- else }}
  value:  ""
  {{- end }}
{{- end }}

{{/*
Define API environment in standalone mode

The API stores its data in PostgreSQL only: MongoDB is no longer supported, so
no MongoDB env is set (the testkube chart's convert Job reads mongodb.* to move
the data). With postgresql.enabled off, no database env is set either, and the
DSN comes from extraEnvVars.
*/}}
{{- define "testkube-api.env-standalone-mode" -}}
{{- if .Values.postgresql.enabled }}
{{- if .Values.postgresql.secretName }}
- name: API_POSTGRES_DSN
  valueFrom:
    secretKeyRef:
      name: {{ .Values.postgresql.secretName }}
      key: {{ required "postgresql.secretKey is required when postgresql.secretName is set" .Values.postgresql.secretKey }}
{{- else }}
{{- include "testkube-api.credentials.env" (dict "root" . "name" "API_POSTGRES_DSN" "value" .Values.postgresql.dsn) | nindent 0 }}
{{- end }}
{{- end }}
- name: "NATS_EMBEDDED"
  value: "{{ .Values.nats.embedded }}"
{{- if .Values.nats.uri }}
{{- include "testkube-api.credentials.env" (dict "root" . "name" "NATS_URI" "value" .Values.nats.uri) | nindent 0 }}
{{- else }}
- name: NATS_URI
  {{- if .Values.nats.secretName }}
  valueFrom:
    secretKeyRef:
      name: {{ .Values.nats.secretName }}
      key: {{ .Values.nats.secretKey }}
  {{- else }}
  value: "nats://{{ .Release.Name }}-nats"
  {{- end }}
{{- end }}
- name: "NATS_SECURE"
  value: "{{ .Values.nats.tls.enabled }}"
{{- if .Values.nats.tls.certSecret.enabled }}
- name: "NATS_CERT_FILE"
  value:  "{{ .Values.nats.tls.certSecret.baseMountPath }}/{{ .Values.nats.tls.certSecret.certFile }}"
- name: "NATS_KEY_FILE"
  value: "{{ .Values.nats.tls.certSecret.baseMountPath }}/{{ .Values.nats.tls.certSecret.keyFile }}"
{{- if .Values.nats.tls.mountCACertificate }}
- name: "NATS_CA_FILE"
  value: "{{ .Values.nats.tls.certSecret.baseMountPath }}/{{ .Values.nats.tls.certSecret.caFile }}"
{{- end }}
{{- end }}
- name: "STORAGE_ENDPOINT"
  {{- if .Values.storage.endpoint }}
  value:  "{{ .Values.storage.endpoint }}"
  {{- else if .Values.executionNamespaces }}
  value:  "testkube-minio-service-{{ .Release.Namespace }}.{{ .Release.Namespace }}.svc.cluster.local:{{ .Values.storage.endpoint_port }}"
  {{- else }}
  value:  "testkube-minio-service-{{ .Release.Namespace }}:{{ .Values.storage.endpoint_port }}"
  {{- end }}
- name: "STORAGE_BUCKET"
  value:  "{{ .Values.storage.bucket }}"
- name: "STORAGE_EXPIRATION"
  value:  "{{ .Values.storage.expiration }}"
- name: "STORAGE_CACHE_EXPIRATION"
  value:  "{{ .Values.storage.cacheExpiration }}"
{{- if .Values.storage.secretNameAccessKeyId }}
- name: STORAGE_ACCESSKEYID
  valueFrom:
    secretKeyRef:
      name: {{ .Values.storage.secretNameAccessKeyId }}
      key: {{ .Values.storage.secretKeyAccessKeyId }}
{{- else }}
{{- include "testkube-api.credentials.env" (dict "root" . "name" "STORAGE_ACCESSKEYID" "value" .Values.storage.accessKeyId) | nindent 0 }}
{{- end }}
{{- if .Values.storage.secretNameSecretAccessKey }}
- name: STORAGE_SECRETACCESSKEY
  valueFrom:
    secretKeyRef:
      name: {{ .Values.storage.secretNameSecretAccessKey }}
      key: {{ .Values.storage.secretKeySecretAccessKey }}
{{- else }}
{{- include "testkube-api.credentials.env" (dict "root" . "name" "STORAGE_SECRETACCESSKEY" "value" .Values.storage.accessKey) | nindent 0 }}
{{- end }}
- name: "STORAGE_REGION"
  value: "{{ .Values.storage.region }}"
{{- include "testkube-api.credentials.env" (dict "root" . "name" "STORAGE_TOKEN" "value" .Values.storage.token) | nindent 0 }}
- name: "STORAGE_SSL"
  value:  "{{ .Values.storage.SSL }}"
- name: "STORAGE_SKIP_VERIFY"
  value: "{{ if hasKey .Values.global.tls "skipVerify" }}{{ .Values.global.tls.skipVerify }}{{ else }}{{ .Values.storage.skipVerify }}{{ end }}"
{{- if .Values.storage.certSecret.enabled }}
- name: "STORAGE_CERT_FILE"
  value:  "{{ .Values.storage.certSecret.baseMountPath }}/{{ .Values.storage.certSecret.certFile }}"
- name: "STORAGE_KEY_FILE"
  value: "{{ .Values.storage.certSecret.baseMountPath }}/{{ .Values.storage.certSecret.keyFile }}"
{{- if .Values.storage.mountCACertificate }}
- name: "STORAGE_CA_FILE"
  value: "{{ .Values.storage.certSecret.baseMountPath }}/{{ .Values.storage.certSecret.caFile }}"
{{- end }}
{{- end }}
- name: "STORAGE_USE_VIRTUAL_HOSTED_STYLE"
  value: "{{ .Values.storage.useVirtualHostedStyle }}"
- name: "SCRAPPERENABLED"
  value:  "{{ .Values.storage.scrapperEnabled }}"
- name: "COMPRESSARTIFACTS"
  value:  "{{ .Values.storage.compressArtifacts }}"
- name: "ARTIFACTS_STORAGE"
  {{- if .Values.storage.storage }}
  value:  "{{ .Values.storage.storage }}"
  {{- else }}
  value:  ""
  {{- end }}
- name: "LOGS_BUCKET"
  value:  "{{ .Values.logs.bucket }}"
- name: "LOGS_STORAGE"
  {{- if .Values.logs.storage }}
  value:  "{{ .Values.logs.storage }}"
  {{- else }}
  value:  "minio"
  {{- end }}
{{- end }}

{{/*
Define Test Workflows Toolkit Image
*/}}
{{- define "testkube-tw-toolkit.image" -}}
{{- $registryName := .Values.imageTwToolkit.registry -}}
{{- $repositoryName := .Values.imageTwToolkit.repository -}}
{{- $tag := default .Chart.AppVersion (default .Values.image.tag .Values.imageTwToolkit.tag) | toString -}}
{{- $tagSuffix := .Values.imageTwToolkit.tagSuffix -}}
{{- $separator := ":" -}}
{{- if .Values.imageTwToolkit.digest }}
    {{- $separator = "@" -}}
    {{- $tag = .Values.imageTwToolkit.digest | toString -}}
{{- end -}}
{{- if .Values.global }}
    {{- if .Values.global.testkubeVersion -}}
        {{- $tag = .Values.global.testkubeVersion | toString -}}
    {{- end -}}
    {{- if .Values.global.imageRegistry }}
        {{- printf "%s/%s%s%s%s" .Values.global.imageRegistry $repositoryName $separator $tag $tagSuffix -}}
    {{- else -}}
        {{- printf "%s/%s%s%s%s" $registryName $repositoryName $separator $tag $tagSuffix -}}
    {{- end -}}
{{- else -}}
    {{- printf "%s/%s%s%s%s" $registryName $repositoryName $separator $tag $tagSuffix -}}
{{- end -}}
{{- end -}}


{{/*
Define Test Workflows Init Image
*/}}
{{- define "testkube-tw-init.image" -}}
{{- $registryName := .Values.imageTwInit.registry -}}
{{- $repositoryName := .Values.imageTwInit.repository -}}
{{- $tag := default .Chart.AppVersion (default .Values.image.tag .Values.imageTwInit.tag) | toString -}}
{{- $tagSuffix := .Values.imageTwInit.tagSuffix -}}
{{- $separator := ":" -}}
{{- if .Values.imageTwInit.digest }}
    {{- $separator = "@" -}}
    {{- $tag = .Values.imageTwInit.digest | toString -}}
{{- end -}}
{{- if .Values.global }}
    {{- if .Values.global.testkubeVersion -}}
        {{- $tag = .Values.global.testkubeVersion | toString -}}
    {{- end -}}
    {{- if .Values.global.imageRegistry }}
        {{- printf "%s/%s%s%s%s" .Values.global.imageRegistry $repositoryName $separator $tag $tagSuffix -}}
    {{- else -}}
        {{- printf "%s/%s%s%s%s" $registryName $repositoryName $separator $tag $tagSuffix -}}
    {{- end -}}
{{- else -}}
    {{- printf "%s/%s%s%s%s" $registryName $repositoryName $separator $tag $tagSuffix -}}
{{- end -}}
{{- end -}}

{{/*
Define TESTKUBE_WATCHER_NAMESPACES variable
*/}}
{{- define "testkube-api.watcher-namespaces" -}}
{{- if .Values.multinamespace.enabled }}
{{ join "," (concat (list .Release.Namespace) .Values.additionalNamespaces) }}
{{- else }}
{{- printf "" }}
{{- end }}
{{- end }}

{{/*
Define podSecurityContext
*/}}
{{- define "testkube-api.podSecurityContext" -}}
{{- if .Values.global.podSecurityContext }}
{{ toYaml .Values.global.podSecurityContext }}
{{- else }}
{{ toYaml .Values.podSecurityContext }}
{{- end }}
{{- end }}

{{/*
Define containerSecurityContext
*/}}
{{- define "testkube-api.containerSecurityContext" -}}
{{- if .Values.global.containerSecurityContext }}
{{- toYaml .Values.global.containerSecurityContext }}
{{- else }}
{{- toYaml .Values.securityContext }}
{{- end }}
{{- end }}

{{/*
Define podSecurityContext for MinIo
*/}}
{{- define "minio.podSecurityContext" -}}
{{- if .Values.global.podSecurityContext }}
{{ toYaml .Values.global.podSecurityContext }}
{{- else }}
{{ toYaml .Values.minio.podSecurityContext }}
{{- end }}
{{- end }}

{{/*
Define containerSecurityContext for MinIo
*/}}
{{- define "minio.containerSecurityContext" -}}
{{- if .Values.global.containerSecurityContext }}
{{- toYaml .Values.global.containerSecurityContext }}
{{- else }}
{{- toYaml .Values.minio.securityContext }}
{{- end }}
{{- end }}

{{/*
Name of the Secret that holds the credentials given as plain values
*/}}
{{- define "testkube-api.credentials.name" -}}
{{- printf "%s-agent-credentials" (include "testkube-api.fullname" .) -}}
{{- end -}}

{{/*
Whether the credential . goes into that Secret. An empty value has nothing to keep, and Kubernetes expands $(VAR)
only in a plain value, so both stay in the environment.
*/}}
{{- define "testkube-api.credentials.keep" -}}
{{- if and . (not (contains "$(" (toString .))) -}}true{{- end -}}
{{- end -}}

{{/*
Kubernetes reduces $$ to $ in a plain value of the environment, but not in a Secret, so do it here
*/}}
{{- define "testkube-api.credentials.unescape" -}}
{{- replace "$$" "$" (toString .) -}}
{{- end -}}

{{/*
The credentials given as plain values, as JSON: environment variable name to value
*/}}
{{- define "testkube-api.credentials" -}}
{{- $all := dict -}}
{{- if .Values.cloud.key -}}
{{- $_ := set $all "TESTKUBE_PRO_API_KEY" .Values.cloud.key -}}
{{- else if not .Values.cloud.existingSecret.key -}}
{{- if and .Values.postgresql.enabled (not .Values.postgresql.secretName) }}{{ $_ := set $all "API_POSTGRES_DSN" .Values.postgresql.dsn }}{{ end -}}
{{- if not .Values.storage.secretNameAccessKeyId }}{{ $_ := set $all "STORAGE_ACCESSKEYID" .Values.storage.accessKeyId }}{{ end -}}
{{- if not .Values.storage.secretNameSecretAccessKey }}{{ $_ := set $all "STORAGE_SECRETACCESSKEY" .Values.storage.accessKey }}{{ end -}}
{{- $_ := set $all "STORAGE_TOKEN" .Values.storage.token -}}
{{- end -}}
{{- $_ := set $all "NATS_URI" .Values.nats.uri -}}
{{- if .Values.minio.enabled -}}
{{- if not .Values.minio.secretUserName }}{{ $_ := set $all "MINIO_ROOT_USER" .Values.minio.minioRootUser }}{{ end -}}
{{- if not .Values.minio.secretPasswordName }}{{ $_ := set $all "MINIO_ROOT_PASSWORD" .Values.minio.minioRootPassword }}{{ end -}}
{{- end -}}
{{- $kept := dict -}}
{{- range $name, $value := $all -}}
{{- if include "testkube-api.credentials.keep" $value }}{{ $_ := set $kept $name (include "testkube-api.credentials.unescape" $value) }}{{ end -}}
{{- end -}}
{{- toJson $kept -}}
{{- end -}}

{{/*
Environment variable with a credential given as a plain value (.root, .name, .value). .secret replaces the name of the
Secret, for another chart that keeps such a credential.
*/}}
{{- define "testkube-api.credentials.env" -}}
- name: {{ .name }}
  {{- if include "testkube-api.credentials.keep" .value }}
  valueFrom:
    secretKeyRef:
      name: {{ if .secret }}{{ .secret }}{{ else }}{{ include "testkube-api.credentials.name" .root }}{{ end }}
      key: {{ .name }}
  {{- else }}
  value: {{ default "" .value | toString | quote }}
  {{- end }}
{{- end -}}

{{/*
Pod annotation that restarts the pod when a credential changes. It is a slow hash, since pods are easier to read
than Secrets. It covers the values as Helm sees them: with a tool that fills in placeholders after rendering, a changed
credential does not restart the pod. .minio picks the credentials of the MinIO pod, otherwise it takes those of the agent.
*/}}
{{- define "testkube-api.credentials.checksum" -}}
{{- $names := list "MINIO_ROOT_USER" "MINIO_ROOT_PASSWORD" -}}
{{- $used := dict -}}
{{- $minio := .minio -}}
{{- range $name, $value := include "testkube-api.credentials" .root | fromJson -}}
{{- if eq (has $name $names) $minio }}{{ $_ := set $used $name $value }}{{ end -}}
{{- end -}}
{{- if $used -}}
checksum/credentials: {{ derivePassword 1 "maximum" (toJson $used) .root.Release.Name .root.Release.Namespace | sha256sum }}
{{- end -}}
{{- end -}}

{{/*
"true" when the API Deployment of this release still runs on MongoDB, else empty:
a container sets API_MONGO_DSN and no API_POSTGRES_DSN (a DSN counts with a
non-empty value or a valueFrom reference). The API is found by its DSN env among
the Deployments of this release (Helm's meta.helm.sh/release-name annotation),
so a changed fullnameOverride does not hide it. `lookup` reads the cluster as the
previous release left it, and is empty under helm template, Argo CD and dry
runs, where this is always empty. The testkube chart has the same check
(testkube.apiOnMongo).
Usage: {{ if include "testkube-api.onMongo" . }}
*/}}
{{- define "testkube-api.onMongo" -}}
{{- $release := .Release.Name -}}
{{- $onMongo := false -}}
{{- $deployments := lookup "apps/v1" "Deployment" .Release.Namespace "" | default dict -}}
{{- range $dep := $deployments.items | default list -}}
{{- $annotations := $dep.metadata.annotations | default dict -}}
{{- if eq (get $annotations "meta.helm.sh/release-name") $release -}}
{{- $hasPg := false -}}
{{- $hasMongo := false -}}
{{- range $c := $dep.spec.template.spec.containers | default list -}}
{{- range $e := $c.env | default list -}}
{{- $set := or (ne (toString ($e.value | default "")) "") (not (empty $e.valueFrom)) -}}
{{- if and $set (eq $e.name "API_POSTGRES_DSN") -}}{{- $hasPg = true -}}{{- end -}}
{{- if and $set (eq $e.name "API_MONGO_DSN") -}}{{- $hasMongo = true -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- if and $hasMongo (not $hasPg) -}}{{- $onMongo = true -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- if $onMongo -}}true{{- end -}}
{{- end }}

{{/*
The steps that move the data of a testkube-api release installed on its own (not
through the testkube chart) from MongoDB to PostgreSQL, for the database guard
(database-preflight.yaml). This chart has no convert Job, so step 2 runs the
convert tool (cmd/convert) once as a pod. The copy runs with the API stopped, so
nothing written to MongoDB during it is lost.
*/}}
{{- define "testkube-api.mongodbMigrationSteps" -}}
{{- $upgrade := printf "helm upgrade %s kubeshop/testkube-api -n %s -f <your values>" .Release.Name .Release.Namespace -}}
{{- $tag := (.Values.global | default dict).testkubeVersion | default .Chart.AppVersion -}}
MongoDB is no longer supported: the Testkube API stores its data in PostgreSQL only.
Move this release's data from MongoDB to PostgreSQL with the convert tool before
the API runs on PostgreSQL. Testkube is unavailable from step 1 until step 3
completes:

  1. Wait until no executions are running, then stop the API and wait for its
     pods to go. With the API stopped, nothing is written to MongoDB. Autoscaling
     stays off until step 3: with it on, replicaCount=0 does not stop the API:
       {{ $upgrade }} \
         --set replicaCount=0 --set autoscaling.enabled=false \
         --set postgresql.enabled=true --set postgresql.dsn=<PostgreSQL DSN> \
         --wait --timeout=10m
       kubectl wait --for=delete pod -n {{ .Release.Namespace }} --timeout=10m \
         -l app.kubernetes.io/name={{ include "testkube-api.name" . }},app.kubernetes.io/instance={{ .Release.Name }}
  2. Copy the data with the convert tool, with the API still stopped. It exits 0
     once every record is copied and verified, and can be run again to resume:
       kubectl run testkube-convert -n {{ .Release.Namespace }} --rm -i --restart=Never \
         --image=docker.io/kubeshop/testkube-convert:{{ $tag }} \
         --env=API_MONGO_DSN=<MongoDB DSN> --env=API_POSTGRES_DSN=<PostgreSQL DSN>
     (the DSNs are visible in the pod spec while it runs; pkg/convert/doc.go lists
     the tool's other settings, such as MongoDB TLS)
  3. Start the API on PostgreSQL (set autoscaling.enabled=true again if it was on):
       {{ $upgrade }} \
         --set postgresql.enabled=true --set postgresql.dsn=<PostgreSQL DSN>

With the DSN in a Secret, set postgresql.secretName and postgresql.secretKey
instead of postgresql.dsn. The --set flags apply to these upgrades only: before
any later upgrade, put postgresql.enabled=true and the PostgreSQL connection in
the values files you upgrade with, and remove any postgresql.enabled: false they
set, so the API keeps its database connection.
{{- end }}
