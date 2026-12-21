{{- /*
ValidatingAdmissionPolicy for the Jobs that the execution service accounts create (TKC-8236).
The toolkit containers of parallel steps and services hold the execution service account token and create Jobs.
RBAC cannot restrict the pod template of a Job, so this policy applies the same gate as the runner: the service
account allow list, privileged containers, capabilities, procMount, hostPath, host namespaces and the token mount.
$entries: list of dicts {namespace, serviceAccount, allowed (list)}.
*/ -}}
{{- define "testkube-runner.executionAdmissionPolicy" -}}
{{- $root := .root -}}
{{- $entries := .entries -}}
{{- $name := printf "testkube-exec-%s-%s" $root.Release.Name $root.Release.Namespace | trunc 63 | trimSuffix "-" -}}
{{- $usernames := list -}}
{{- $allowed := dict -}}
{{- range $entries -}}
{{- $sa := default "default" .serviceAccount -}}
{{- $usernames = append $usernames (printf "system:serviceaccount:%s:%s" .namespace $sa) -}}
{{- $_ := set $allowed .namespace (concat (list $sa) (default (list) .allowed) | uniq) -}}
{{- end -}}
{{- $low := $root.Values.allowLowSecurityFields -}}
{{- $baseline := list "AUDIT_WRITE" "CHOWN" "DAC_OVERRIDE" "FOWNER" "FSETID" "KILL" "MKNOD" "NET_BIND_SERVICE" "SETFCAP" "SETGID" "SETPCAP" "SETUID" "SYS_CHROOT" -}}
{{- $caps := list -}}
{{- range $baseline }}{{ $caps = append $caps . }}{{ $caps = append $caps (printf "CAP_%s" .) }}{{ end -}}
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
    expression: 'request.userInfo.username in {{ toJson (uniq $usernames) }}'
  variables:
  - name: pod
    expression: 'object.spec.template.spec'
  - name: allowed
    expression: '{{ toJson $allowed }}'
  - name: containers
    expression: 'variables.pod.containers + (has(variables.pod.initContainers) ? variables.pod.initContainers : [])'
  validations:
  - expression: >-
      request.namespace in variables.allowed &&
      ("*" in variables.allowed[request.namespace] ||
      (has(variables.pod.serviceAccountName) && variables.pod.serviceAccountName != "" ? variables.pod.serviceAccountName : "default") in variables.allowed[request.namespace])
    message: "Testkube: the service account of this Job is not in the allowed service accounts of the runner"
  {{- if not $root.Values.allowStepServiceAccountToken }}
  - expression: 'has(variables.pod.automountServiceAccountToken) && !variables.pod.automountServiceAccountToken'
    message: "Testkube: Jobs of the execution service account must set automountServiceAccountToken: false"
  {{- end }}
  {{- if not (or $low $root.Values.allowPrivilegedContainers) }}
  - expression: >-
      variables.containers.all(c, !has(c.securityContext) || (
      (!has(c.securityContext.privileged) || !c.securityContext.privileged) &&
      (!has(c.securityContext.capabilities) || !has(c.securityContext.capabilities.add) ||
      c.securityContext.capabilities.add.all(x, x in {{ toJson $caps }})) &&
      (!has(c.securityContext.procMount) || c.securityContext.procMount != "Unmasked")))
    message: "Testkube: privileged containers, extra capabilities and an unmasked /proc are not allowed (allowPrivilegedContainers)"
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
