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
The API's database settings: the `testkube-api` block in the umbrella scope, the
chart's own values in the leaf scope. Returned as YAML; use with fromYaml.
Usage: {{ $api := include "testkube.apiDatabaseValues" . | fromYaml }}
*/}}
{{- define "testkube.apiDatabaseValues" -}}
{{- $api := index .Values "testkube-api" | default .Values -}}
{{- $mongo := $api.mongodb | default dict -}}
{{- $pg := $api.postgresql | default dict -}}
mongodb: {{ $mongo.enabled | default false }}
postgresql: {{ $pg.enabled | default false }}
{{- end -}}

{{/*
Resolve the effective database for this release: "mongodb" or "postgresql".

Priority:
  1. Explicit sentinel global.database.type ("mongodb" | "postgresql").
     The empty default lets us distinguish a real user choice from a chart
     default, and it is the only signal that works where `lookup` is empty
     (helm template / Argo CD).
  2. The DSN the deployed API server uses: any Deployment in the namespace whose
     containers set API_POSTGRES_DSN or API_MONGO_DSN (postgres wins, as in the
     Go server). Matching on the env vars rather than a name finds the API
     whatever fullnameOverride it was given. It comes before the marker so a
     rolled-back upgrade follows the API that actually runs.
  3. Persisted marker ConfigMap. It is written only after an install or upgrade
     succeeds (post-install / post-upgrade hook), so a failed migration never
     records a database the API did not move to. It matters when the API
     Deployment is gone, e.g. after a reinstall.
  4. Bundled engine workloads by fixed name. MongoDB wins when both run: that is
     a migration in progress, and the data still lives in MongoDB.
  5. Fallback to the API's enabled flags — this covers fresh installs and
     lookup-empty renders. MongoDB when testkube-api.mongodb.enabled is set, even
     next to PostgreSQL: with PostgreSQL now enabled by default, a values file
     that keeps MongoDB enabled belongs to an existing MongoDB installation, and
     picking PostgreSQL would move it onto an empty database. PostgreSQL
     otherwise, so a fresh install never lands on the deprecated MongoDB. A
     migration states its choice in global.database.type.

Usage: {{ include "testkube.effectiveDatabase" . | trim }}
*/}}
{{- define "testkube.effectiveDatabase" -}}
{{- $ns := .Release.Namespace -}}
{{- $global := .Values.global | default dict -}}
{{- $dbCfg := $global.database | default dict -}}
{{- $result := "" -}}
{{/* 1. explicit sentinel */}}
{{- $sentinel := $dbCfg.type | default "" -}}
{{- if or (eq $sentinel "mongodb") (eq $sentinel "postgresql") -}}
{{- $result = $sentinel -}}
{{- end -}}
{{/* 2. the deployed API server's DSN env (postgres wins) */}}
{{- if not $result -}}
{{- $hasPg := false -}}
{{- $hasMongo := false -}}
{{- $deployments := lookup "apps/v1" "Deployment" $ns "" | default dict -}}
{{- range $dep := $deployments.items | default list -}}
{{- range $c := $dep.spec.template.spec.containers | default list -}}
{{- range $e := $c.env | default list -}}
{{- if eq $e.name "API_POSTGRES_DSN" -}}{{- $hasPg = true -}}{{- end -}}
{{- if eq $e.name "API_MONGO_DSN" -}}{{- $hasMongo = true -}}{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if $hasPg -}}
{{- $result = "postgresql" -}}
{{- else if $hasMongo -}}
{{- $result = "mongodb" -}}
{{- end -}}
{{- end -}}
{{/* 3. persisted marker */}}
{{- if not $result -}}
{{- $marker := lookup "v1" "ConfigMap" $ns (include "testkube.databaseMarkerName" .) -}}
{{- if and $marker $marker.data -}}
{{- $stored := trim (default "" (get $marker.data "database")) -}}
{{- if or (eq $stored "mongodb") (eq $stored "postgresql") -}}
{{- $result = $stored -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{/* 4. bundled engine workloads (mongodb wins: a migration in progress) */}}
{{- if not $result -}}
{{- if or (lookup "apps/v1" "StatefulSet" $ns "testkube-mongodb") (lookup "apps/v1" "Deployment" $ns "testkube-mongodb") -}}
{{- $result = "mongodb" -}}
{{- else if or (lookup "apps/v1" "StatefulSet" $ns "testkube-postgresql") (lookup "apps/v1" "Deployment" $ns "testkube-postgresql") -}}
{{- $result = "postgresql" -}}
{{- end -}}
{{- end -}}
{{/* 5. fallback to the API's enabled flags (mongodb when enabled), defaulting to postgresql */}}
{{- if not $result -}}
{{- $api := include "testkube.apiDatabaseValues" . | fromYaml -}}
{{- if $api.mongodb -}}
{{- $result = "mongodb" -}}
{{- else -}}
{{- $result = "postgresql" -}}
{{- end -}}
{{- end -}}
{{- $result -}}
{{- end -}}
