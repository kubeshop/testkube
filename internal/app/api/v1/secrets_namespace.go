package v1

import (
	"fmt"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/expressions"
)

// secretsNamespace returns the namespace in which the API creates the secrets of a workflow or a template.
// That is spec.job.namespace when it is set, and the namespace of the resource otherwise.
// A spec.job.namespace with an expression resolves only at execution time, so it fails when there are secrets to create.
func secretsNamespace(namespace string, job *testworkflowsv1.JobConfig, hasSecrets bool) (string, error) {
	if job == nil || job.Namespace == "" {
		return namespace, nil
	}
	if hasSecrets && !expressions.IsTemplateStringWithoutExpressions(job.Namespace) {
		return "", fmt.Errorf("spec.job.namespace %q resolves only at execution time, so the API cannot create the secrets of the inline credentials in it: use a static namespace or a reference to an existing secret", job.Namespace)
	}
	return job.Namespace, nil
}
