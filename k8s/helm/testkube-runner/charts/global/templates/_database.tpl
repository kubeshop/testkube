{{/*
Database selection preservation helpers.

These live in the `global` chart because it is a dependency of BOTH the umbrella
`testkube` chart (which creates the marker ConfigMap, the preflight guard and the
NOTES) and the leaf `testkube-api` chart (which reads the effective database to
wire the API DSN). Both scopes must resolve the same value, so every input comes
from a place both can read:

  * the operator's choice and the marker name from global.database, which Helm
    passes to every subchart;
  * the enabled flags from the API's own settings: `testkube-api.mongodb` and
    `testkube-api.postgresql` in the umbrella scope, `mongodb` and `postgresql`
    in the leaf scope (see testkube.apiDatabaseValues). The bundled subchart
    flags (umbrella mongodb.enabled / postgresql.enabled) only say what is
    deployed, not what the API uses, so they never decide the database.

All lookups below are read-only. `lookup` returns empty during `helm template`,
`helm lint`, client-side dry-run and Argo CD renders, so in those cases resolution
falls through to the sentinel / enabled-flags fallback.

Note: `dig` is intentionally avoided — it type-asserts its argument to
map[string]interface{}, which fails on Helm's named `chartutil.Values` type. Safe
field access with `default dict` works on both plain maps and Values.
*/}}

{{/*
Marker ConfigMap name used to persist the selected database across upgrades.
Reads the optional override from the shared `global` scope so the umbrella (which
creates it) and the leaf (which reads it) always agree, regardless of scope.
Usage: {{ include "testkube.databaseMarkerName" . }}
*/}}
{{- define "testkube.databaseMarkerName" -}}
{{- $global := .Values.global | default dict -}}
{{- $dbCfg := $global.database | default dict -}}
{{- $override := $dbCfg.markerName | default "" -}}
{{- default (printf "%s-db-marker" .Release.Name) $override -}}
{{- end -}}

{{/*
global.database.preserve with the chart defaults filled in. Both chart scopes read
it, so the testkube-api subchart honours the toggle as well. An upgrade with
--reuse-values keeps the values of a release installed before this setting
existed, so it can be missing or partial: a key the operator set, false
included, is kept; a missing or null one takes the default.
Returned as YAML. Usage: {{ $dp := include "testkube.databasePreserve" . | fromYaml }}
*/}}
{{- define "testkube.databasePreserve" -}}
{{- $global := .Values.global | default dict -}}
{{- $dbCfg := $global.database | default dict -}}
{{- $given := $dbCfg.preserve | default dict -}}
{{- $defaults := dict "enabled" true "failOnMismatch" true "useArgoHooks" false "annotations" (dict) -}}
{{- $out := dict -}}
{{- range $key, $value := $defaults -}}
{{- if and (hasKey $given $key) (not (kindIs "invalid" (get $given $key))) -}}
{{- $_ := set $out $key (get $given $key) -}}
{{- else -}}
{{- $_ := set $out $key $value -}}
{{- end -}}
{{- end -}}
{{- toYaml $out -}}
{{- end -}}

{{/*
The API's database settings: the `testkube-api` block in the umbrella scope, the
chart's own values in the leaf scope. Returned as YAML; use with fromYaml.
  mongodb, postgresql: the enabled flags.
  extraMongo, extraPostgres: whether extraEnvVars set API_MONGO_DSN or
    API_POSTGRES_DSN, with a non-empty value or a valueFrom reference. Such a DSN
    is an explicit choice of endpoint that the chart neither repeats nor
    contradicts.
Usage: {{ $api := include "testkube.apiDatabaseValues" . | fromYaml }}
*/}}
{{- define "testkube.apiDatabaseValues" -}}
{{- $api := index .Values "testkube-api" | default .Values -}}
{{- $mongo := $api.mongodb | default dict -}}
{{- $pg := $api.postgresql | default dict -}}
{{- $extraMongo := false -}}
{{- $extraPg := false -}}
{{- /* render with the API chart's own context: in the umbrella scope, a context whose Values are the testkube-api values (with global), as the API Deployment renders them */ -}}
{{- $renderCtx := $ -}}
{{- if hasKey .Values "testkube-api" -}}
{{- $renderCtx = dict "Values" (merge (dict "global" (.Values.global | default dict)) (deepCopy $api)) "Release" .Release "Chart" .Chart "Capabilities" .Capabilities "Template" .Template "Files" .Files -}}
{{- end -}}
{{- with $api.extraEnvVars -}}
{{- range $e := (include "global.tplvalues.render" (dict "value" . "context" $renderCtx) | fromYamlArray) -}}
{{- if kindIs "map" $e -}}
{{- $set := or (ne (toString ($e.value | default "")) "") (not (empty $e.valueFrom)) -}}
{{- if and $set (eq (toString $e.name) "API_MONGO_DSN") -}}{{- $extraMongo = true -}}{{- end -}}
{{- if and $set (eq (toString $e.name) "API_POSTGRES_DSN") -}}{{- $extraPg = true -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
mongodb: {{ $mongo.enabled | default false }}
postgresql: {{ $pg.enabled | default false }}
extraMongo: {{ $extraMongo }}
extraPostgres: {{ $extraPg }}
{{- end -}}

{{/*
The operator's database selector, global.database.type, trimmed. Empty when
unset or blank; "mongodb" or "postgresql" when chosen; any other value fails the
render. The resolver, the preflight guard and the API env all read it here, so
a blank or mistyped value means the same everywhere: a typo must never count as
a choice, or it would pass the guard while resolution fell through to detection.
Usage: {{ $selector := include "testkube.databaseSelector" . }}
*/}}
{{- define "testkube.databaseSelector" -}}
{{- $global := .Values.global | default dict -}}
{{- $dbCfg := $global.database | default dict -}}
{{- $selector := $dbCfg.type | default "" | toString | trim -}}
{{- if and $selector (ne $selector "mongodb") (ne $selector "postgresql") -}}
{{- fail (printf "global.database.type=%q is not supported: use \"postgresql\", \"mongodb\" or leave it empty to keep the database in use" $selector) -}}
{{- end -}}
{{- $selector -}}
{{- end -}}

{{/*
The deployed API server of this release, as YAML {db, ready}; use with fromYaml.
db is "postgresql", "mongodb" or "" (no API Deployment with a DSN). The API is
the Deployment of this release (Helm's meta.helm.sh/release-name annotation)
whose containers set API_POSTGRES_DSN or API_MONGO_DSN (postgres wins, as in
the Go server). A DSN counts only with a non-empty value or a valueFrom
reference: the Go server ignores an empty one. Matching on the env vars rather
than a name finds the API whatever fullnameOverride it was given; the release
filter keeps another Testkube release in the same namespace out.

The template is what was requested, not what runs, so ready is true only once
the rollout has completed: observedGeneration caught up, every replica updated
and available, and no old one left. A Deployment scaled to zero never counts as
verified: no pod has used the database it names, so changing its DSN while it is
stopped proves nothing.
*/}}
{{- define "testkube.deployedApiDatabase" -}}
{{- $release := .Release.Name -}}
{{- $db := "" -}}
{{- $ready := false -}}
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
{{- if or $hasPg $hasMongo -}}
{{- $db = ternary "postgresql" "mongodb" $hasPg -}}
{{- $spec := $dep.spec | default dict -}}
{{- $status := $dep.status | default dict -}}
{{- $want := int (ternary $spec.replicas 1 (hasKey $spec "replicas")) -}}
{{- $caughtUp := ge (int ($status.observedGeneration | default 0)) (int ($dep.metadata.generation | default 0)) -}}
{{- $updated := eq (int ($status.updatedReplicas | default 0)) $want -}}
{{- $available := ge (int ($status.availableReplicas | default 0)) $want -}}
{{- $noOld := eq (int ($status.replicas | default 0)) $want -}}
{{- $ready = and (gt $want 0) $caughtUp $updated $available $noOld -}}
{{- end -}}
{{- end -}}
{{- end -}}
db: {{ $db | quote }}
ready: {{ $ready }}
{{- end -}}

{{/*
The database the marker ConfigMap records, or "" when there is none.
*/}}
{{- define "testkube.markerDatabase" -}}
{{- $marker := lookup "v1" "ConfigMap" .Release.Namespace (include "testkube.databaseMarkerName" .) -}}
{{- if and $marker $marker.data -}}
{{- $stored := trim (default "" (get $marker.data "database")) -}}
{{- if or (eq $stored "mongodb") (eq $stored "postgresql") -}}{{- $stored -}}{{- end -}}
{{- end -}}
{{- end -}}

{{/*
The database the marker ConfigMap may record: only one the cluster has shown to
work. Helm renders the marker before it applies anything, so this sees the
cluster as the previous release left it:
  * an API Deployment whose rollout has completed: the database it uses;
  * otherwise the database the marker already records, kept as it is;
  * no marker yet and an API rollout still unfinished: "", nothing is written;
  * no marker and no API yet (a fresh install, nothing to protect): the
    effective database.
The database this upgrade requests is therefore recorded only at the next
render, once its rollout has been seen to complete. A cutover that stalls,
with or without --wait, never overwrites the record of the database that
still serves, whenever the hook that writes the marker runs.
Usage: {{ include "testkube.verifiedDatabase" . }}
*/}}
{{- define "testkube.verifiedDatabase" -}}
{{- $api := include "testkube.deployedApiDatabase" . | fromYaml -}}
{{- $markerDb := include "testkube.markerDatabase" . -}}
{{- if and $api.db $api.ready -}}
{{- $api.db -}}
{{- else if $markerDb -}}
{{- $markerDb -}}
{{- else if not $api.db -}}
{{- include "testkube.effectiveDatabase" . | trim -}}
{{- end -}}
{{- end -}}

{{/*
Resolve the effective database for this release: "mongodb" or "postgresql".

Priority:
  1. Explicit selector global.database.type ("mongodb" | "postgresql", see
     testkube.databaseSelector). The empty default lets us distinguish a real
     user choice from a chart default, and it is the only signal that works
     where `lookup` is empty (helm template / Argo CD).
  Steps 2-4 read the cluster and run only while global.database.preserve.enabled
  is true; with it false, the configured engine (step 1, then step 4) decides.

  2. The deployed API server (testkube.deployedApiDatabase) and the marker
     (testkube.markerDatabase), weighed together. The marker holds only a
     database the cluster has shown to work (testkube.verifiedDatabase). The
     API decides once its rollout has completed, so a rolled-back release
     follows the API that runs. While a rollout is unfinished, for example a
     stalled PostgreSQL cutover while the old MongoDB pods still serve, the
     marker decides; when the two disagree the render fails and asks for
     global.database.type rather than guess. With no marker either (the first
     upgrade from a chart without markers, after a cutover that failed under
     --wait, so the marker hook never ran), nothing verified says which
     database the serving pods use, so the render fails and asks for
     global.database.type too: trusting the requested DSN could let a later
     upgrade remove MongoDB while MongoDB-backed pods still serve.
  3. Bundled engine workloads of this release by fixed name. MongoDB wins when
     both run: that is a migration in progress, and the data still lives in
     MongoDB. Workloads of another release are ignored.
  4. Fallback to the API's own configuration — this covers fresh installs and
     lookup-empty renders (helm template, Argo CD):
     - a DSN set in testkube-api.extraEnvVars (non-empty value or valueFrom)
       decides, PostgreSQL first as in the Go server, so the chart never adds a
       default DSN next to an explicit one;
     - otherwise the enabled flags. Both on is ambiguous and fails the render:
       on main both DSNs were emitted and the server preferred PostgreSQL,
       while an existing MongoDB installation upgraded with the new PostgreSQL
       default looks the same, so the operator must say which in
       global.database.type rather than have the chart guess;
     - MongoDB when only its flag is on, PostgreSQL otherwise, so a fresh
       install never lands on the deprecated MongoDB.

Usage: {{ include "testkube.effectiveDatabase" . | trim }}
*/}}
{{- define "testkube.effectiveDatabase" -}}
{{- $ns := .Release.Namespace -}}
{{- $release := .Release.Name -}}
{{- $result := include "testkube.databaseSelector" . -}}
{{- $discover := (include "testkube.databasePreserve" . | fromYaml).enabled -}}
{{/* 2. the deployed API server (this release only) and the marker */}}
{{- if and (not $result) $discover -}}
{{- $api := include "testkube.deployedApiDatabase" . | fromYaml -}}
{{- $depDb := $api.db -}}
{{- $markerDb := include "testkube.markerDatabase" . -}}
{{- if and $depDb $api.ready -}}
{{- $result = $depDb -}}
{{- else if and $depDb $markerDb (ne $depDb $markerDb) -}}
{{- fail (printf "\n\nTestkube cannot tell which database this release uses: the API Deployment requests %q but its rollout has not completed, and the last verified database is %q (ConfigMap %q).\nFinish or roll back that rollout (helm rollback), or set global.database.type to the database the API should use.\n" $depDb $markerDb (include "testkube.databaseMarkerName" .)) -}}
{{- else if $markerDb -}}
{{- $result = $markerDb -}}
{{- else if $depDb -}}
{{- fail (printf "\n\nTestkube cannot tell which database this release uses: the API Deployment requests %q but its rollout has not completed (or it is scaled to zero), and no verified database is recorded yet (ConfigMap %q).\nThe pods still serving may use another database. Finish or roll back that rollout (helm rollback), or set global.database.type to the database the API should use.\n" $depDb (include "testkube.databaseMarkerName" .)) -}}
{{- end -}}
{{- end -}}
{{/* 3. bundled engine workloads of this release (mongodb wins: a migration in progress) */}}
{{- if and (not $result) $discover -}}
{{- $owned := dict -}}
{{- range $engine := list "mongodb" "postgresql" -}}
{{- range $kind := list "StatefulSet" "Deployment" -}}
{{- $w := lookup "apps/v1" $kind $ns (printf "testkube-%s" $engine) -}}
{{- if $w -}}
{{- $annotations := $w.metadata.annotations | default dict -}}
{{- if eq (get $annotations "meta.helm.sh/release-name") $release -}}
{{- $_ := set $owned $engine true -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if hasKey $owned "mongodb" -}}
{{- $result = "mongodb" -}}
{{- else if hasKey $owned "postgresql" -}}
{{- $result = "postgresql" -}}
{{- end -}}
{{- end -}}
{{/* 4. fallback: DSNs set in extraEnvVars, then the API's enabled flags; both flags on is ambiguous */}}
{{- if not $result -}}
{{- $api := include "testkube.apiDatabaseValues" . | fromYaml -}}
{{- if $api.extraPostgres -}}
{{- $result = "postgresql" -}}
{{- else if $api.extraMongo -}}
{{- $result = "mongodb" -}}
{{- else if and $api.mongodb $api.postgresql -}}
{{- fail "\n\nTestkube cannot tell which database the API should use: both testkube-api.mongodb.enabled and testkube-api.postgresql.enabled are true, and global.database.type is not set (nor could the database in use be read from the cluster, as under helm template or Argo CD).\nSet global.database.type to postgresql or mongodb (deprecated), or turn off the flag of the database the API does not use.\n" -}}
{{- else if $api.mongodb -}}
{{- $result = "mongodb" -}}
{{- else -}}
{{- $result = "postgresql" -}}
{{- end -}}
{{- end -}}
{{- $result -}}
{{- end -}}
