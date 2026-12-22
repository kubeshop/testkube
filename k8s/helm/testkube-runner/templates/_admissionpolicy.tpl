{{- /*
Whether the execution admission policy is installed: "installed", "disabled" by the values, or "missing" because the
cluster (or helm template without --api-versions) does not serve the API. "shared-account" means installed, but the agent
and the workflow pods of the release namespace share a service account, so it cannot check the Jobs of those pods.
The agent gets it as EXECUTION_ADMISSION_POLICY.
Values reused from an older release (helm upgrade --reuse-values) have no executionAdmissionPolicy, which means enabled.
*/ -}}
{{- define "testkube-runner.executionAdmissionPolicy.status" -}}
{{- if eq (toString (get (default dict .Values.executionAdmissionPolicy) "enabled")) "false" -}}
disabled
{{- else if .Capabilities.APIVersions.Has "admissionregistration.k8s.io/v1/ValidatingAdmissionPolicy" -}}
{{- if and (eq (include "testkube-runner.jobNamespace" .) .Release.Namespace) (eq (default "default" (include "testkube-runner.jobServiceAccountName" .)) (default "default" (include "testkube-runner.agentServiceAccountName" .))) -}}
shared-account
{{- else -}}
installed
{{- end -}}
{{- else -}}
missing
{{- end -}}
{{- end -}}

{{- /*
CEL condition: the Secret name in the expression . is one that a Job may not use.
*/ -}}
{{- define "testkube-runner.executionAdmissionPolicy.protected" -}}
({{ . }}.startsWith("sh.helm.release.v1.") || (request.namespace == variables.agentNamespace && {{ . }} in variables.secrets))
{{- end -}}

{{- /*
ValidatingAdmissionPolicy for the Jobs that the job service accounts create.
The job service account may create Jobs for parallel steps and services. RBAC cannot restrict the pod template of a Job,
so this policy applies the runner gate at admission: the service account allow list, privileged containers and the other
baseline Pod Security fields, hostPath and the host namespaces. It also keeps the Secrets of this release and of Helm
out of those Jobs. It cannot tell whether another Secret is used on purpose, so it does not restrict the others.
The Jobs of an account that only an allow list names are checked in the execution namespaces; RBAC governs the rest.
.entries: list of dicts {namespace, serviceAccount (the job SA, empty means "default"), allowed (list)}.
.agentNamespace, .agentServiceAccount: the agent, which "*" never covers.
.secrets: names of the Secrets that the values of this release name, in .agentNamespace.
executionAdmissionPolicy.protectedSecrets adds names, executionAdmissionPolicy.sharedSecrets takes names out.
*/ -}}
{{- define "testkube-runner.executionAdmissionPolicy" -}}
{{- $root := .root -}}
{{- $agent := printf "system:serviceaccount:%s:%s" .agentNamespace .agentServiceAccount -}}
{{- /* The hash keeps apart releases whose name and namespace join to the same text */ -}}
{{- $hash := printf "%s/%s" $root.Release.Namespace $root.Release.Name | sha256sum | trunc 8 -}}
{{- $name := printf "%s-%s" (printf "testkube-exec-%s-%s" $root.Release.Name $root.Release.Namespace | trunc 54 | trimSuffix "-") $hash -}}
{{- $usernames := list -}}
{{- $allowedUsernames := list -}}
{{- $wildcardNamespaces := list -}}
{{- $allowed := dict -}}
{{- $config := default dict $root.Values.executionAdmissionPolicy -}}
{{- $shared := default (list) (get $config "sharedSecrets") -}}
{{- $secrets := list -}}
{{- range uniq (concat (default (list) .secrets) (default (list) (get $config "protectedSecrets"))) -}}
{{- if and . (not (has . $shared)) }}{{ $secrets = append $secrets . }}{{ end -}}
{{- end -}}
{{- range .entries -}}
{{- $ns := .namespace -}}
{{- $list := default (list) .allowed -}}
{{- $jobSA := default "default" .serviceAccount -}}
{{- $usernames = append $usernames (printf "system:serviceaccount:%s:%s" $ns $jobSA) -}}
{{- range $list }}{{ if ne . "*" }}{{ $allowedUsernames = append $allowedUsernames (printf "system:serviceaccount:%s:%s" $ns .) }}{{ end }}{{ end -}}
{{- if has "*" $list }}{{ $wildcardNamespaces = append $wildcardNamespaces $ns }}{{ end -}}
{{- $_ := set $allowed $ns (concat (default (list) (get $allowed $ns)) (list $jobSA) $list | uniq) -}}
{{- end -}}
{{- $usernames = without (uniq $usernames) $agent -}}
{{- $allowedUsernames = without (uniq $allowedUsernames) $agent -}}
{{- $low := $root.Values.allowLowSecurityFields -}}
{{- $privileged := or $low $root.Values.allowPrivilegedContainers -}}
{{- $baseline := list "AUDIT_WRITE" "CHOWN" "DAC_OVERRIDE" "FOWNER" "FSETID" "KILL" "MKNOD" "NET_BIND_SERVICE" "SETFCAP" "SETGID" "SETPCAP" "SETUID" "SYS_CHROOT" -}}
{{- $caps := list -}}
{{- range $baseline }}{{ $caps = append $caps . }}{{ $caps = append $caps (printf "CAP_%s" .) }}{{ end -}}
{{- $seLinuxTypes := list "" "container_t" "container_init_t" "container_kvm_t" "container_engine_t" -}}
{{- $sysctls := list "kernel.shm_rmid_forced" "net.ipv4.ip_local_port_range" "net.ipv4.ip_unprivileged_port_start" "net.ipv4.tcp_syncookies" "net.ipv4.ping_group_range" "net.ipv4.ip_local_reserved_ports" "net.ipv4.tcp_keepalive_time" "net.ipv4.tcp_fin_timeout" "net.ipv4.tcp_keepalive_intvl" "net.ipv4.tcp_keepalive_probes" -}}
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicy
metadata:
  name: {{ $name }}
  {{- with $root.Values.global.labels }}
  labels:
    {{- toYaml . | nindent 4 }}
  {{- end }}
spec:
  failurePolicy: Fail
  matchConstraints:
    resourceRules:
    - apiGroups: ["batch"]
      apiVersions: ["v1"]
      operations: ["CREATE", "UPDATE"]
      resources: ["jobs"]
  matchConditions:
  - name: created-by-execution-service-account
    expression: >-
      request.userInfo.username in {{ toJson $usernames }} ||
      (request.namespace in {{ keys $allowed | sortAlpha | toJson }} && request.userInfo.username != {{ toJson $agent }} &&
      (request.userInfo.username in {{ toJson $allowedUsernames }} ||
      {{ toJson (uniq $wildcardNamespaces) }}.exists(n, request.userInfo.username.startsWith("system:serviceaccount:" + n + ":"))))
  variables:
  - name: pod
    expression: 'object.spec.template.spec'
  - name: allowed
    expression: '{{ toJson $allowed }}'
  - name: serviceAccount
    expression: 'has(variables.pod.serviceAccountName) && variables.pod.serviceAccountName != "" ? variables.pod.serviceAccountName : "default"'
  - name: agentNamespace
    expression: '{{ toJson .agentNamespace }}'
  - name: secrets
    expression: '{{ toJson $secrets }}'
  - name: containers
    expression: 'variables.pod.containers + (has(variables.pod.initContainers) ? variables.pod.initContainers : [])'
  validations:
  - expression: 'request.namespace in variables.allowed'
    message: "Testkube: a job service account may create Jobs only in the execution namespaces of the runner"
  - expression: >-
      !(request.namespace in variables.allowed) ||
      variables.serviceAccount in variables.allowed[request.namespace] ||
      ("*" in variables.allowed[request.namespace] &&
      !(request.namespace == variables.agentNamespace && variables.serviceAccount == {{ toJson .agentServiceAccount }}))
    message: "Testkube: the service account of this Job is not in the allowed service accounts of the runner"
  - expression: >-
      variables.containers.all(c,
      (!has(c.env) || c.env.all(e, !has(e.valueFrom) || !has(e.valueFrom.secretKeyRef) || !{{ include "testkube-runner.executionAdmissionPolicy.protected" "e.valueFrom.secretKeyRef.name" }})) &&
      (!has(c.envFrom) || c.envFrom.all(f, !has(f.secretRef) || !{{ include "testkube-runner.executionAdmissionPolicy.protected" "f.secretRef.name" }}))) &&
      (!has(variables.pod.imagePullSecrets) || variables.pod.imagePullSecrets.all(s, !has(s.name) || !{{ include "testkube-runner.executionAdmissionPolicy.protected" "s.name" }})) &&
      (!has(variables.pod.volumes) || variables.pod.volumes.all(v,
      (!has(v.secret) || !{{ include "testkube-runner.executionAdmissionPolicy.protected" "v.secret.secretName" }}) &&
      (!has(v.projected) || !has(v.projected.sources) || v.projected.sources.all(s, !has(s.secret) || !{{ include "testkube-runner.executionAdmissionPolicy.protected" "s.secret.name" }}))))
    message: "Testkube: a Job of a job service account may not use the Secrets of the Testkube release or of Helm"
  - expression: '!has(variables.pod.ephemeralContainers) || size(variables.pod.ephemeralContainers) == 0'
    message: "Testkube: a Job may not have ephemeral containers"
  {{- if not $privileged }}
  - expression: >-
      variables.containers.all(c, !has(c.securityContext) || (
      (!has(c.securityContext.privileged) || !c.securityContext.privileged) &&
      (!has(c.securityContext.capabilities) || !has(c.securityContext.capabilities.add) ||
      c.securityContext.capabilities.add.all(x, x in {{ toJson $caps }})) &&
      (!has(c.securityContext.procMount) || c.securityContext.procMount != "Unmasked") &&
      (!has(c.securityContext.seLinuxOptions) || ((!has(c.securityContext.seLinuxOptions.type) || c.securityContext.seLinuxOptions.type in {{ toJson $seLinuxTypes }}) &&
      !has(c.securityContext.seLinuxOptions.user) && !has(c.securityContext.seLinuxOptions.role))) &&
      (!has(c.securityContext.seccompProfile) || c.securityContext.seccompProfile.type != "Unconfined") &&
      (!has(c.securityContext.appArmorProfile) || c.securityContext.appArmorProfile.type != "Unconfined")))
    message: "Testkube: privileged containers, extra capabilities, unmasked /proc, SELinux overrides and Unconfined profiles are not allowed (allowPrivilegedContainers)"
  - expression: >-
      !has(variables.pod.securityContext) || (
      (!has(variables.pod.securityContext.seLinuxOptions) || ((!has(variables.pod.securityContext.seLinuxOptions.type) ||
      variables.pod.securityContext.seLinuxOptions.type in {{ toJson $seLinuxTypes }}) &&
      !has(variables.pod.securityContext.seLinuxOptions.user) && !has(variables.pod.securityContext.seLinuxOptions.role))) &&
      (!has(variables.pod.securityContext.seccompProfile) || variables.pod.securityContext.seccompProfile.type != "Unconfined") &&
      (!has(variables.pod.securityContext.appArmorProfile) || variables.pod.securityContext.appArmorProfile.type != "Unconfined") &&
      (!has(variables.pod.securityContext.sysctls) || variables.pod.securityContext.sysctls.all(s, s.name in {{ toJson $sysctls }})))
    message: "Testkube: SELinux overrides, Unconfined profiles and unsafe sysctls are not allowed (allowPrivilegedContainers)"
  - expression: >-
      variables.containers.all(c, !has(c.ports) || c.ports.all(p, !has(p.hostPort) || p.hostPort == 0)) &&
      (!has(object.spec.template.metadata) || !has(object.spec.template.metadata.annotations) ||
      object.spec.template.metadata.annotations.all(k, !k.startsWith("container.apparmor.security.beta.kubernetes.io/") ||
      object.spec.template.metadata.annotations[k] != "unconfined"))
    message: "Testkube: host ports and unconfined AppArmor annotations are not allowed (allowPrivilegedContainers)"
  {{- end }}
  {{- if not (or $low $root.Values.allowHostPathVolumes) }}
  - expression: '!has(variables.pod.volumes) || variables.pod.volumes.all(v, !has(v.hostPath))'
    message: "Testkube: hostPath volumes are not allowed (allowHostPathVolumes)"
  {{- end }}
  {{- if not $low }}
  - expression: >-
      !(has(variables.pod.hostPID) && variables.pod.hostPID) &&
      !(has(variables.pod.hostNetwork) && variables.pod.hostNetwork) &&
      !(has(variables.pod.hostIPC) && variables.pod.hostIPC)
    message: "Testkube: host namespaces are not allowed (allowLowSecurityFields)"
  {{- end }}
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata:
  name: {{ $name }}
  {{- with $root.Values.global.labels }}
  labels:
    {{- toYaml . | nindent 4 }}
  {{- end }}
spec:
  policyName: {{ $name }}
  validationActions: [Deny]
{{- end -}}
