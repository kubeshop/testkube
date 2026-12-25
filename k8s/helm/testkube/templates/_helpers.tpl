{{/*
MongoDB upgrade labels
*/}}
{{- define "mongodb.labels" -}}
app.kubernetes.io/component: mongodb
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/name: mongodb-upgrade
{{- end -}}

{{/*
Mongo FCV Job labels
*/}}
{{- define "testkube.mongoFcv.labels" -}}
{{- include "global.labels.standard" . }}
app.kubernetes.io/component: mongodb-fcv
app.kubernetes.io/version: {{ .Values.mongodb.image.tag | quote }}
{{ include "testkube.mongoFcv.selectorLabels" . }}
{{- if .Values.global.labels }}
{{ toYaml .Values.global.labels }}
{{- end }}
{{- end }}

{{/*
Mongo FCV selector labels
*/}}
{{- define "testkube.mongoFcv.selectorLabels" -}}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/name: mongodb-fcv
{{- end }}

{{/*
Mongo FCV prepare Job name
*/}}
{{- define "testkube.mongoFcv.prepareName" -}}
{{- $name := .Values.mongodb.fullnameOverride | default (printf "%s-mongodb" .Release.Name) -}}
{{- printf "%s-fcv-prepare-%d" $name .Release.Revision | trunc 63 | trimSuffix "-" -}}
{{- end }}

{{/*
Mongo FCV apply Job name
*/}}
{{- define "testkube.mongoFcv.applyName" -}}
{{- $name := .Values.mongodb.fullnameOverride | default (printf "%s-mongodb" .Release.Name) -}}
{{- printf "%s-fcv-apply-%d" $name .Release.Revision | trunc 63 | trimSuffix "-" -}}
{{- end }}

{{/*
Mongo FCV Job podSecurityContext
*/}}
{{- define "testkube.mongoFcv.podSecurityContext" -}}
{{- $secContext := dict -}}
{{- if .Values.global.podSecurityContext }}
{{- $secContext = .Values.global.podSecurityContext -}}
{{- else if .Values.mongodb.preUpgradeFCVJob.podSecurityContext }}
{{- $secContext = .Values.mongodb.preUpgradeFCVJob.podSecurityContext -}}
{{- end }}
{{- if hasKey $secContext "enabled" }}
{{ omit $secContext "enabled" | toYaml }}
{{- else }}
{{ toYaml $secContext }}
{{- end }}
{{- end }}

{{/*
Mongo FCV Job containerSecurityContext
*/}}
{{- define "testkube.mongoFcv.containerSecurityContext" -}}
{{- $secContext := dict -}}
{{- if .Values.global.containerSecurityContext }}
{{- $secContext = .Values.global.containerSecurityContext -}}
{{- else if .Values.mongodb.preUpgradeFCVJob.securityContext }}
{{- $secContext = .Values.mongodb.preUpgradeFCVJob.securityContext -}}
{{- end }}
{{- if hasKey $secContext "enabled" }}
{{ omit $secContext "enabled" | toYaml }}
{{- else }}
{{ toYaml $secContext }}
{{- end }}
{{- end }}

{{/*
Mongo FCV Job nodeSelector
*/}}
{{- define "testkube.mongoFcv.nodeSelector" -}}
{{- if .Values.mongodb.preUpgradeFCVJob.nodeSelector }}
{{ toYaml (.Values.mongodb.preUpgradeFCVJob.nodeSelector | default dict) }}
{{- else if .Values.global.nodeSelector }}
{{ toYaml .Values.global.nodeSelector }}
{{- end }}
{{- end }}

{{/*
Mongo FCV Job affinity
*/}}
{{- define "testkube.mongoFcv.affinity" -}}
{{- if .Values.mongodb.preUpgradeFCVJob.affinity }}
{{ toYaml (.Values.mongodb.preUpgradeFCVJob.affinity | default dict) }}
{{- else if .Values.global.affinity }}
{{ toYaml .Values.global.affinity }}
{{- end }}
{{- end }}

{{/*
Mongo FCV Job tolerations
*/}}
{{- define "testkube.mongoFcv.tolerations" -}}
{{- if .Values.mongodb.preUpgradeFCVJob.tolerations }}
{{ toYaml .Values.mongodb.preUpgradeFCVJob.tolerations }}
{{- else if .Values.global.tolerations }}
{{ toYaml .Values.global.tolerations }}
{{- else }}
{{ toYaml .Values.mongodb.tolerations }}
{{- end }}
{{- end }}

{{/*
PostgreSQL upgrade labels
*/}}
{{- define "postgresql.labels" -}}
app.kubernetes.io/component: postgresql
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/name: postgresql-upgrade
{{- end -}}

{{/*
Convert Job name. Suffixed with the release revision so that re-running the
migration on a later upgrade creates a new Job instead of colliding with the
completed one, whose pod template is immutable.
*/}}
{{- define "testkube.convert.name" -}}
{{- printf "%s-convert-%d" .Release.Name .Release.Revision | trunc 63 | trimSuffix "-" -}}
{{- end }}

{{/*
Convert Job labels
*/}}
{{- define "testkube.convert.labels" -}}
{{- include "global.labels.standard" . }}
app.kubernetes.io/component: convert
{{ include "testkube.convert.selectorLabels" . }}
{{- if .Values.global.labels }}
{{ toYaml .Values.global.labels }}
{{- end }}
{{- end }}

{{/*
Convert Job selector labels
*/}}
{{- define "testkube.convert.selectorLabels" -}}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/name: testkube-convert
{{- end }}

{{/*
Secret with the DSNs of the convert Job that are given as plain values
*/}}
{{- define "testkube.convert.credentialsName" -}}
{{- printf "%s-convert-credentials" .Release.Name -}}
{{- end }}

{{/*
Convert Job MongoDB environment.

Sourced from the testkube-api subchart values rather than from a dedicated
convert block, so the DSN and its TLS material are never configured twice. Note
this is deliberately NOT gated on testkube-api.mongodb.enabled: the whole point
of the Job is to migrate off MongoDB, so it must still be able to read from it
once the API has been pointed at PostgreSQL.
*/}}
{{- define "testkube.convert.mongoEnv" -}}
{{- $mongo := (index .Values "testkube-api").mongodb -}}
{{- if $mongo.secretName }}
- name: API_MONGO_DSN
  valueFrom:
    secretKeyRef:
      name: {{ $mongo.secretName }}
      key: {{ required "testkube-api.mongodb.secretKey is required when secretName is set" $mongo.secretKey }}
{{- else }}
{{ include "testkube-api.credentials.env" (dict "secret" (include "testkube.convert.credentialsName" .) "name" "API_MONGO_DSN" "value" (required "testkube-api.mongodb.dsn is required to run the convert Job" $mongo.dsn)) }}
{{- end }}
{{- with $mongo.dbType }}
- name: API_MONGO_DB_TYPE
  value: {{ . | quote }}
{{- end }}
{{- with $mongo.allowTLS }}
- name: API_MONGO_ALLOW_TLS
  value: {{ . | quote }}
{{- end }}
{{- end }}

{{/*
Convert Job PostgreSQL environment.
*/}}
{{- define "testkube.convert.postgresEnv" -}}
{{- $postgres := (index .Values "testkube-api").postgresql -}}
{{- if $postgres.secretName }}
- name: API_POSTGRES_DSN
  valueFrom:
    secretKeyRef:
      name: {{ $postgres.secretName }}
      key: {{ required "testkube-api.postgresql.secretKey is required when secretName is set" $postgres.secretKey }}
{{- else }}
{{ include "testkube-api.credentials.env" (dict "secret" (include "testkube.convert.credentialsName" .) "name" "API_POSTGRES_DSN" "value" (required "testkube-api.postgresql.dsn is required to run the convert Job" $postgres.dsn)) }}
{{- end }}
{{- end }}

{{/*
Convert Job image. Mirrors testkube-api.image: the tag falls back to the chart
appVersion, and global.testkubeVersion / global.imageRegistry win when set, so
the Job is always built from the same Testkube release as the API.
*/}}
{{- define "testkube.convert.image" -}}
{{- $image := .Values.convert.image -}}
{{- $registryName := $image.registry -}}
{{- $tag := default .Chart.AppVersion $image.tag | toString -}}
{{- $separator := ":" -}}
{{- if $image.digest }}
    {{- $separator = "@" -}}
    {{- $tag = $image.digest | toString -}}
{{- else if .Values.global }}
    {{- if .Values.global.testkubeVersion }}
        {{- $tag = .Values.global.testkubeVersion | toString -}}
    {{- end }}
{{- end }}
{{- if and .Values.global .Values.global.imageRegistry }}
    {{- $registryName = .Values.global.imageRegistry -}}
{{- end }}
{{- printf "%s/%s%s%s" $registryName $image.repository $separator $tag -}}
{{- end }}

{{/*
The MongoDB notice and the steps that move an installation's data to PostgreSQL.
Shared by NOTES.txt and the preflight guard so both give the same instructions.

The API runs on PostgreSQL only. The copy runs with the API stopped
(testkube-api.replicaCount=0) for its whole duration: a standalone installation
has no maintenance mode, and with no API no execution is submitted, no cron,
trigger or webhook fires and no record is edited, so nothing written to MongoDB
during the copy is lost. Stopping the API and the copy are two upgrades: scaling
to zero is asynchronous, so a Job created in the same upgrade could start while
API pods still write to MongoDB.
*/}}
{{- define "testkube.mongodbMigrationSteps" -}}
{{- $apiName := (index .Values "testkube-api" | default dict).nameOverride | default "testkube-api" -}}
{{- $upgrade := printf "helm upgrade %s kubeshop/testkube -n %s -f <your values>" .Release.Name .Release.Namespace -}}
MongoDB is no longer supported: the Testkube API stores its data in PostgreSQL only.
Move this installation's data from MongoDB to PostgreSQL with the convert Job.
Testkube is unavailable from step 1 until step 3 completes:

  1. Wait until no executions are running, then stop the API and deploy
     PostgreSQL next to MongoDB; --wait holds until PostgreSQL is ready, so the
     convert Job can connect. Then wait for the API pods to go. With the API
     stopped, nothing is written to MongoDB (with testkube-api.autoscaling.enabled,
     also set it to false for steps 1 and 2):
       {{ $upgrade }} \
         --set testkube-api.replicaCount=0 --set mongodb.enabled=true \
         --set postgresql.enabled=true --set testkube-api.postgresql.enabled=true \
         --wait --timeout=10m
       kubectl wait --for=delete pod -n {{ .Release.Namespace }} --timeout=10m \
         -l app.kubernetes.io/name={{ $apiName }},app.kubernetes.io/instance={{ .Release.Name }}
  2. Copy the data, with the API still stopped:
       {{ $upgrade }} \
         --set testkube-api.replicaCount=0 --set mongodb.enabled=true \
         --set postgresql.enabled=true --set testkube-api.postgresql.enabled=true \
         --set convert.enabled=true
       kubectl wait --for=condition=complete job -n {{ .Release.Namespace }} --timeout=1h \
         -l app.kubernetes.io/name=testkube-convert,app.kubernetes.io/instance={{ .Release.Name }}
  3. Start the API on PostgreSQL, keeping MongoDB until you have checked the data (and
     turn testkube-api.autoscaling.enabled back on if you turned it off):
       {{ $upgrade }} \
         --set mongodb.enabled=true \
         --set postgresql.enabled=true --set testkube-api.postgresql.enabled=true
  4. Remove MongoDB:
       {{ $upgrade }} \
         --set mongodb.enabled=false \
         --set postgresql.enabled=true --set testkube-api.postgresql.enabled=true

With an external MongoDB, leave mongodb.enabled off and set testkube-api.mongodb.dsn
(or secretName/secretKey): the convert Job reads it there. With an external
PostgreSQL, leave postgresql.enabled off and set testkube-api.postgresql.dsn (or
secretName/secretKey).

The --set flags apply to these upgrades only. Before any later upgrade, put
postgresql.enabled=true, testkube-api.postgresql.enabled=true and the
PostgreSQL connection in the values files you upgrade with, and remove any
enabled: false they set for them: an ordinary upgrade from an older values file
can otherwise remove PostgreSQL or the API's database connection.
{{- end }}

{{/*
"true" when the API Deployment of this release still runs on MongoDB, else empty:
a container sets API_MONGO_DSN and no API_POSTGRES_DSN (a DSN counts with a
non-empty value or a valueFrom reference). The API is found by its DSN env,
whatever its name, among the Deployments of this release (Helm's
meta.helm.sh/release-name annotation). `lookup` reads the cluster as the
previous release left it, and is empty under helm template, Argo CD and dry
runs, where this is always empty.
Usage: {{ if include "testkube.apiOnMongo" . }}
*/}}
{{- define "testkube.apiOnMongo" -}}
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
"true" when the bundled MongoDB of this release is in the cluster, else empty.
It is found among the StatefulSets and Deployments of this release (Helm's
meta.helm.sh/release-name annotation), not by one fixed name, so a
mongodb.fullnameOverride or nameOverride, today's or the one it was deployed
with, does not hide it. A workload counts when the mongodb chart made it (its
helm.sh/chart label is mongodb-<version>, whatever the overrides) or it carries
the chart's app.kubernetes.io/component=mongodb label, or, for a workload whose
labels were changed, when it has one of the names the chart gives it: the
current mongodb.fullnameOverride, testkube-mongodb or <release>-mongodb. Like
testkube.apiOnMongo it reads the cluster through `lookup`, and is empty where
lookup is.
Usage: {{ if include "testkube.bundledMongo" . }}
*/}}
{{- define "testkube.bundledMongo" -}}
{{- $release := .Release.Name -}}
{{- $mongo := .Values.mongodb | default dict -}}
{{- $names := list "testkube-mongodb" (printf "%s-mongodb" $release) -}}
{{- with $mongo.fullnameOverride }}{{- $names = append $names (toString .) -}}{{- end -}}
{{- $found := false -}}
{{- range $kind := list "StatefulSet" "Deployment" -}}
{{- $workloads := lookup "apps/v1" $kind $.Release.Namespace "" | default dict -}}
{{- range $w := $workloads.items | default list -}}
{{- $annotations := $w.metadata.annotations | default dict -}}
{{- $labels := $w.metadata.labels | default dict -}}
{{- if eq (get $annotations "meta.helm.sh/release-name") $release -}}
{{- if or (hasPrefix "mongodb-" (get $labels "helm.sh/chart")) (eq (get $labels "app.kubernetes.io/component") "mongodb") (has $w.metadata.name $names) -}}
{{- $found = true -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if $found -}}true{{- end -}}
{{- end }}

{{/*
"true" when the API runs as a cloud agent, else empty: the same test the
testkube-api Deployment makes (cloud.key or cloud.existingSecret.key). An agent
stores nothing in a local database, so the database guard and notes skip it.
Missing keys, as in a release upgraded with --reuse-values, count as unset.
Usage: {{ if include "testkube.agentMode" . }}
*/}}
{{- define "testkube.agentMode" -}}
{{- $api := index .Values "testkube-api" | default dict -}}
{{- $cloud := $api.cloud | default dict -}}
{{- $existing := $cloud.existingSecret | default dict -}}
{{- if or $cloud.key $existing.key -}}true{{- end -}}
{{- end }}
