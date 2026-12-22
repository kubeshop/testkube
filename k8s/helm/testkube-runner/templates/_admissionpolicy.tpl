{{- /*
ValidatingAdmissionPolicy for the Jobs that the job service accounts create.
Every workflow pod holds the token of its service account, which may create Jobs for parallel steps and services. RBAC
cannot restrict the pod template of a Job, so this policy applies the runner gate at admission: the service account
allow list, privileged containers and the other baseline Pod Security fields, hostPath and the host namespaces. It also
keeps the Secrets with the credentials of this release out of those Jobs.
It cannot tell whether another Secret is used on purpose, so a Job may still mount any other Secret of its namespace.
.entries: list of dicts {namespace, serviceAccount (the job SA, may be empty), allowed (list)}.
.agentNamespace, .agentServiceAccount: the agent, which "*" never covers.
.secrets: names of the Secrets of this release, in .agentNamespace.
*/ -}}
{{- define "testkube-runner.executionAdmissionPolicy" -}}
{{- $root := .root -}}
{{- $agent := printf "system:serviceaccount:%s:%s" .agentNamespace .agentServiceAccount -}}
{{- $name := printf "testkube-exec-%s-%s" $root.Release.Name $root.Release.Namespace -}}
{{- if gt (len $name) 63 }}{{ $name = printf "%s-%s" ($name | trunc 54 | trimSuffix "-") ($name | sha256sum | trunc 8) }}{{ end -}}
{{- $usernames := list -}}
{{- $wildcardNamespaces := list -}}
{{- $allowed := dict -}}
{{- $secrets := without (uniq (default (list) .secrets)) "" -}}
{{- range .entries -}}
{{- $ns := .namespace -}}
{{- $list := default (list) .allowed -}}
{{- if .serviceAccount }}{{ $usernames = append $usernames (printf "system:serviceaccount:%s:%s" $ns .serviceAccount) }}{{ end -}}
{{- range $list }}{{ if ne . "*" }}{{ $usernames = append $usernames (printf "system:serviceaccount:%s:%s" $ns .) }}{{ end }}{{ end -}}
{{- if has "*" $list }}{{ $wildcardNamespaces = append $wildcardNamespaces $ns }}{{ end -}}
{{- $_ := set $allowed $ns (concat (list (default "default" .serviceAccount)) $list | uniq) -}}
{{- end -}}
{{- $usernames = without (uniq $usernames) $agent -}}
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
      ({{ toJson $wildcardNamespaces }}.exists(n, request.userInfo.username.startsWith("system:serviceaccount:" + n + ":")) &&
      request.userInfo.username != {{ toJson $agent }})
  variables:
  - name: pod
    expression: 'object.spec.template.spec'
  - name: allowed
    expression: '{{ toJson $allowed }}'
  - name: serviceAccount
    expression: 'has(variables.pod.serviceAccountName) && variables.pod.serviceAccountName != "" ? variables.pod.serviceAccountName : "default"'
  - name: containers
    expression: 'variables.pod.containers + (has(variables.pod.initContainers) ? variables.pod.initContainers : [])'
  validations:
  - expression: >-
      request.namespace in variables.allowed &&
      (variables.serviceAccount in variables.allowed[request.namespace] ||
      ("*" in variables.allowed[request.namespace] &&
      !(request.namespace == {{ toJson .agentNamespace }} && variables.serviceAccount == {{ toJson .agentServiceAccount }})))
    message: "Testkube: the service account of this Job is not in the allowed service accounts of the runner"
  {{- if $secrets }}
  - expression: >-
      request.namespace != {{ toJson .agentNamespace }} || (
      variables.containers.all(c,
      (!has(c.env) || c.env.all(e, !has(e.valueFrom) || !has(e.valueFrom.secretKeyRef) || !(e.valueFrom.secretKeyRef.name in {{ toJson $secrets }}))) &&
      (!has(c.envFrom) || c.envFrom.all(f, !has(f.secretRef) || !(f.secretRef.name in {{ toJson $secrets }})))) &&
      (!has(variables.pod.volumes) || variables.pod.volumes.all(v,
      (!has(v.secret) || !(v.secret.secretName in {{ toJson $secrets }})) &&
      (!has(v.projected) || !has(v.projected.sources) || v.projected.sources.all(s, !has(s.secret) || !(s.secret.name in {{ toJson $secrets }}))))))
    message: "Testkube: a Job of a job service account may not use the Secrets of the Testkube release"
  {{- end }}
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
