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
*/}}
{{- define "testkube-api.env-standalone-mode" -}}
{{- if .Values.mongodb.enabled }}
{{- if .Values.mongodb.secretName }}
- name: API_MONGO_DSN
  valueFrom:
    secretKeyRef:
      name: {{ .Values.mongodb.secretName }}
      key: {{ .Values.mongodb.secretKey }}
{{- else }}
{{- include "testkube-api.credentials.env" (dict "root" . "name" "API_MONGO_DSN" "value" .Values.mongodb.dsn) | nindent 0 }}
{{- end }}
{{- if .Values.mongodb.sslCertSecret }}
- name: API_MONGO_SSL_CERT
  value: {{ .Values.mongodb.sslCertSecret }}
  {{- else }}
  {{- if .Values.mongodb.sslCertSecretSecretName }}
- name: API_MONGO_SSL_CERT
  valueFrom:
    secretKeyRef:
      name: {{ .Values.mongodb.sslCertSecretSecretName }}
      key: {{ .Values.mongodb.sslCertSecretSecretKey }}
{{- end }}
{{- end }}
{{- if .Values.mongodb.sslCAFileKey }}
- name: API_MONGO_SSL_CA_FILE_KEY
  value: {{ .Values.mongodb.sslCAFileKey }}
  {{- else }}
  {{- if .Values.mongodb.sslCAFileKeySecretName }}
- name: API_MONGO_SSL_CA_FILE_KEY
  valueFrom:
    secretKeyRef:
      name: {{ .Values.mongodb.sslCAFileKeySecretName }}
      key: {{ .Values.mongodb.sslCAFileKeySecretKey }}
  {{- end }}
{{- end }}
{{- if .Values.mongodb.sslClientFileKey }}
- name: API_MONGO_SSL_CLIENT_FILE_KEY
  value: {{ .Values.mongodb.sslClientFileKey }}
  {{- else }}
{{- if .Values.mongodb.sslClientFileKeySecretName }}
- name: API_MONGO_SSL_CLIENT_FILE_KEY
  valueFrom:
    secretKeyRef:
      name: {{ .Values.mongodb.sslClientFileKeySecretName }}
      key: {{ .Values.mongodb.sslClientFileKeySecretKey }}
{{- end }}
{{- end }}
{{- if .Values.mongodb.sslClientFilePassKey }}
- name: API_MONGO_SSL_CLIENT_FILE_PASS_KEY
  value: {{ .Values.mongodb.sslClientFilePassKey }}
  {{- else }}
{{- if .Values.mongodb.sslClientFilePassKeySecretName }}
- name: API_MONGO_SSL_CLIENT_FILE_PASS_KEY
  valueFrom:
    secretKeyRef:
      name: {{ .Values.mongodb.sslClientFilePassKeySecretName }}
      key: {{ .Values.mongodb.sslClientFilePassKeySecretKey }}
  {{- end }}
{{- end }}
{{- if .Values.mongodb.dbType }}
- name: API_MONGO_DB_TYPE
  value: {{ .Values.mongodb.dbType }}
{{- end }}
{{- if .Values.mongodb.allowTLS }}
- name: API_MONGO_ALLOW_TLS
  value: "{{ .Values.mongodb.allowTLS }}"
{{- end }}
- name: API_MONGO_ALLOW_DISK_USE
  value: "{{ .Values.mongodb.allowDiskUse }}"
{{- end }}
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
  value:  "mongo"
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
The default service account of the workflow pods. Same as JOB_SERVICE_ACCOUNT_NAME in deployment.yaml, empty means "default".
*/}}
{{- define "testkube-api.jobServiceAccountName" -}}
{{- if .Values.jobServiceAccountName -}}
{{ .Values.jobServiceAccountName }}
{{- else if .Values.testServiceAccount.create -}}
{{ include "testkube-api.testServiceAccountName" . }}
{{- end -}}
{{- end }}

{{/*
The default namespace of the workflow pods
*/}}
{{- define "testkube-api.jobNamespace" -}}
{{- .Release.Namespace -}}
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
{{- if and .Values.mongodb.enabled (not .Values.mongodb.secretName) }}{{ $_ := set $all "API_MONGO_DSN" .Values.mongodb.dsn }}{{ end -}}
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
