{{- define "testkube-runner.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "testkube-runner.fullname" -}}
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

{{- define "testkube-runner.runnerName" -}}
{{- default (include "testkube-runner.fullname" .) .Values.runner.name -}}
{{- end }}

{{- define "testkube-runner.selectorLabels" -}}
app.kubernetes.io/name: {{ include "testkube-runner.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "testkube-runner.labels" -}}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{ include "global.labels.standard" . }}
{{ include "testkube-runner.selectorLabels" . }}
{{- end }}

{{/*
Monitoring labels
*/}}
{{- define "testkube-runner.monitoring" -}}
app: prometheus
{{- end }}

{{- define "testkube-runner.agent.image" -}}
{{- $registryName := .Values.images.agent.registry -}}
{{- $repositoryName := .Values.images.agent.repository -}}
{{- $tag := default .Chart.AppVersion .Values.images.agent.tag | toString -}}
{{- $tagSuffix := .Values.images.agent.tagSuffix -}}
{{- $separator := ":" -}}
{{- if .Values.images.agent.digest }}
    {{- $separator = "@" -}}
    {{- $tag = .Values.images.agent.digest | toString -}}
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
{{- end }}

{{- define "testkube-runner.toolkit.image" -}}
{{- $registryName := .Values.images.toolkit.registry -}}
{{- $repositoryName := .Values.images.toolkit.repository -}}
{{- $tag := default .Chart.AppVersion .Values.images.toolkit.tag | toString -}}
{{- $tagSuffix := .Values.images.toolkit.tagSuffix -}}
{{- $separator := ":" -}}
{{- if .Values.images.toolkit.digest }}
    {{- $separator = "@" -}}
    {{- $tag = .Values.images.toolkit.digest | toString -}}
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
{{- end }}

{{- define "testkube-runner.init.image" -}}
{{- $registryName := .Values.images.init.registry -}}
{{- $repositoryName := .Values.images.init.repository -}}
{{- $tag := default .Chart.AppVersion .Values.images.init.tag | toString -}}
{{- $tagSuffix := .Values.images.init.tagSuffix -}}
{{- $separator := ":" -}}
{{- if .Values.images.init.digest }}
    {{- $separator = "@" -}}
    {{- $tag = .Values.images.init.digest | toString -}}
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
{{- end }}

{{- define "testkube-runner.containerSecurityContext" -}}
{{- if .Values.global.containerSecurityContext }}
{{- toYaml .Values.global.containerSecurityContext }}
{{- else }}
{{- toYaml .Values.pod.containerSecurityContext }}
{{- end }}
{{- end }}

{{- define "testkube-runner.podSecurityContext" -}}
{{- if .Values.global.podSecurityContext }}
{{ toYaml .Values.global.podSecurityContext }}
{{- else }}
{{ toYaml .Values.pod.securityContext }}
{{- end }}
{{- end }}

{{- define "testkube-runner.eventLabels" -}}
{{- $yamlString := toYaml .Values.listener.eventLabels }}
{{- $lines := split "\n" (trim $yamlString) }}
{{- $processedLines := list }}
{{- range $line := $lines }}
{{- $processedLines = append $processedLines (regexReplaceAll ": " $line ":") }}
{{- end }}
{{- join "," $processedLines -}}
{{- end }}

{{/*
Define TESTKUBE_WATCHER_NAMESPACES variable
*/}}
{{- define "testkube-runner.watcher-namespaces" -}}
{{- if .Values.listener.watchAllNamespaces -}}
{{- "" -}}
{{- else -}}
{{- $additional := default (list) .Values.listener.additionalNamespaces -}}
{{ join "," (concat (list .Release.Namespace) $additional) }}
{{- end -}}
{{- end }}

{{/*
Value of GITOPS_NAMESPACES. Each entry is a namespace, a namespace=<Environment id>, or * for all namespaces.
The * goes first, so the Environment ids of a map still apply to their namespaces when all namespaces are watched.
*/}}
{{- define "testkube-runner.gitops.namespaces" -}}
{{- $entries := list -}}
{{- if .Values.gitops.watchAllNamespaces -}}
{{- $entries = append $entries "*" -}}
{{- end -}}
{{- $namespaces := default (list) .Values.gitops.namespaces -}}
{{- if kindIs "map" $namespaces -}}
{{- range $name := keys $namespaces | sortAlpha -}}
{{- $env := get $namespaces $name | default "" | toString -}}
{{- if $env -}}
{{- $entries = append $entries (printf "%s=%s" $name $env) -}}
{{- else -}}
{{- $entries = append $entries $name -}}
{{- end -}}
{{- end -}}
{{- else -}}
{{- range $name := $namespaces -}}
{{- $entries = append $entries (toString $name) -}}
{{- end -}}
{{- end -}}
{{- join "," $entries -}}
{{- end }}

{{- define "testkube-runner.gitops.namespaceNames" -}}
{{- if .Values.gitops.enabled -}}
{{- $namespaces := default (list) .Values.gitops.namespaces -}}
{{- if kindIs "map" $namespaces -}}
{{- join "," (keys $namespaces | sortAlpha) -}}
{{- else -}}
{{- join "," $namespaces -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
Whether the GitOps runner syncs the Control Plane resources: "true", or empty. Values reused from a
release made before gitops.controlPlaneResources existed (helm upgrade --reuse-values) lack it, so
it is read with a default rather than directly.
*/}}
{{- define "testkube-runner.gitops.controlPlaneResources" -}}
{{- if and .Values.gitops.enabled (get (default dict .Values.gitops.controlPlaneResources) "enabled") -}}
true
{{- end -}}
{{- end }}

{{- define "testkube-runner.listener.watchers.rules" -}}
rules:
  - apiGroups:
      - ""
    resources:
      - pods
      - services
      - events
      - namespaces
      - configmaps
    verbs:
      - get
      - list
      - watch
  - apiGroups:
      - "apps"
    resources:
      - deployments
      - daemonsets
      - statefulsets
    verbs:
      - get
      - list
      - watch
  - apiGroups:
      - "networking.k8s.io"
      - "extensions"
    resources:
      - ingresses
    verbs:
      - get
      - list
      - watch
  - apiGroups:
      - "tests.testkube.io"
    resources:
      - testtriggers
    verbs:
      - get
      - list
      - watch
  - apiGroups:
      - "executor.testkube.io"
    resources:
      - webhooks
      - webhooktemplates
    verbs:
      - get
      - list
      - watch
  - apiGroups:
      - "testworkflows.testkube.io"
    resources:
      - testworkflows
      - testworkflowtemplates
      - workflowtriggers
    verbs:
      - get
      - list
      - watch
  {{- if include "testkube-runner.gitops.controlPlaneResources" . }}
  # Control Plane resources (Insights Boards, AI Agents, MCP servers, LLM providers, Skills and
  # Quality Gates), which the GitOps runner syncs to the Control Plane. It only reads them, and the
  # ConfigMaps above that a Skill's skillFrom reads its SKILL.md from.
  - apiGroups:
      - "insights.testkube.io"
    resources:
      - boards
    verbs:
      - get
      - list
      - watch
  - apiGroups:
      - "ai.testkube.io"
    resources:
      - aiagents
      - mcpservers
      - llmproviders
      - skills
    verbs:
      - get
      - list
      - watch
  - apiGroups:
      - "qualitygates.testkube.io"
    resources:
      - qualitygates
    verbs:
      - get
      - list
      - watch
  {{- end }}
  {{- with .Values.listener.extraWatchedResources }}
  # User-declared GVKs for TestTrigger / WorkflowTrigger `resourceRef` targets
  # that aren't covered by the built-in resource list above.
  {{- range . }}
  - apiGroups: {{ toYaml .apiGroups | nindent 6 }}
    resources: {{ toYaml .resources | nindent 6 }}
    verbs: {{ .verbs | default (list "get" "list" "watch") | toYaml | nindent 6 }}
  {{- end }}
  {{- end }}
{{- end }}

{{/*
The service account of the agent. Empty means that the pod names none and runs as "default".
*/}}
{{- define "testkube-runner.agentServiceAccountName" -}}
{{- if .Values.pod.serviceAccount.name -}}
{{ .Values.pod.serviceAccount.name }}
{{- else if .Values.pod.serviceAccount.autoCreate -}}
agent-sa-{{ .Release.Name }}
{{- end -}}
{{- end }}

{{/*
The default service account of the workflow pods. Same as JOB_SERVICE_ACCOUNT_NAME in deployment.yaml, empty means "default".
*/}}
{{- define "testkube-runner.jobServiceAccountName" -}}
{{- if .Values.execution.default.serviceAccount.name -}}
{{ .Values.execution.default.serviceAccount.name }}
{{- else if .Values.execution.default.serviceAccount.autoCreate -}}
exec-sa-{{ .Release.Name }}
{{- end -}}
{{- end }}

{{/*
The default namespace of the workflow pods
*/}}
{{- define "testkube-runner.jobNamespace" -}}
{{- default .Release.Namespace .Values.execution.default.namespace -}}
{{- end }}

{{/*
Name of the Secret that holds the credentials given as plain values
*/}}
{{- define "testkube-runner.credentials.name" -}}
{{- printf "%s-agent-credentials" (include "testkube-runner.fullname" .) -}}
{{- end -}}

{{/*
Whether the credential . goes into that Secret. An empty value has nothing to keep, and Kubernetes expands $(VAR)
only in a plain value, so both stay in the environment.
*/}}
{{- define "testkube-runner.credentials.keep" -}}
{{- if and . (not (contains "$(" (toString .))) -}}true{{- end -}}
{{- end -}}

{{/*
Kubernetes reduces $$ to $ in a plain value of the environment, but not in a Secret, so do it here
*/}}
{{- define "testkube-runner.credentials.unescape" -}}
{{- replace "$$" "$" (toString .) -}}
{{- end -}}

{{/*
The credentials given as plain values, as JSON: environment variable name to value
*/}}
{{- define "testkube-runner.credentials" -}}
{{- $all := dict -}}
{{- $register := or .Values.runner.register.token .Values.runner.register.tokenSecret.name -}}
{{- if not (or $register .Values.runner.secretRef.name) }}{{ $_ := set $all "TESTKUBE_PRO_API_KEY" .Values.runner.secret }}{{ end -}}
{{- $_ := set $all "TESTKUBE_PRO_AGENT_REGISTRATION_TOKEN" .Values.runner.register.token -}}
{{- $kept := dict -}}
{{- range $name, $value := $all -}}
{{- if include "testkube-runner.credentials.keep" $value }}{{ $_ := set $kept $name (include "testkube-runner.credentials.unescape" $value) }}{{ end -}}
{{- end -}}
{{- toJson $kept -}}
{{- end -}}

{{/*
Environment variable with a credential given as a plain value (.root, .name, .value)
*/}}
{{- define "testkube-runner.credentials.env" -}}
- name: {{ .name }}
  {{- if include "testkube-runner.credentials.keep" .value }}
  valueFrom:
    secretKeyRef:
      name: {{ include "testkube-runner.credentials.name" .root }}
      key: {{ .name }}
  {{- else }}
  value: {{ default "" .value | toString | quote }}
  {{- end }}
{{- end -}}

{{/*
Pod annotation that restarts the pod when a credential changes. It is a slow hash, since pods are easier to read
than Secrets. It covers the values as Helm sees them: with a tool that fills in placeholders after rendering, a changed
credential does not restart the pod.
*/}}
{{- define "testkube-runner.credentials.checksum" -}}
{{- $credentials := include "testkube-runner.credentials" . -}}
{{- if ne $credentials "{}" -}}
checksum/credentials: {{ derivePassword 1 "maximum" $credentials .Release.Name .Release.Namespace | sha256sum }}
{{- end -}}
{{- end -}}
