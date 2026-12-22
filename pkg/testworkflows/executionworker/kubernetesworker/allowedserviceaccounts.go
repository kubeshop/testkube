package kubernetesworker

import "strings"

// AnyServiceAccount in an allow list lets a workflow use any service account of the namespace.
const AnyServiceAccount = "*"

// ParseAllowedServiceAccounts reads the service account allow lists of the runner.
//
// defaultList holds the comma-separated names for the default execution namespace (JOB_ALLOWED_SERVICE_ACCOUNTS).
// namespacedList holds entries in the form <namespace>=<sa1>|<sa2>, separated by commas
// (TESTKUBE_EXECUTION_ALLOWED_SERVICE_ACCOUNTS). An entry for the default namespace adds to defaultList.
// Empty names and malformed entries are skipped.
func ParseAllowedServiceAccounts(defaultNamespace, defaultList, namespacedList string) map[string][]string {
	result := map[string][]string{}
	add := func(namespace string, names []string) {
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			result[namespace] = append(result[namespace], name)
		}
	}
	add(defaultNamespace, strings.Split(defaultList, ","))
	for _, entry := range strings.Split(namespacedList, ",") {
		namespace, names, ok := strings.Cut(entry, "=")
		namespace = strings.TrimSpace(namespace)
		if !ok || namespace == "" {
			continue
		}
		add(namespace, strings.Split(names, "|"))
	}
	return result
}
