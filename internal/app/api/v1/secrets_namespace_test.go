package v1

import (
	"testing"

	"github.com/stretchr/testify/assert"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
)

func TestSecretsNamespace(t *testing.T) {
	tests := []struct {
		name       string
		job        *testworkflowsv1.JobConfig
		hasSecrets bool
		want       string
		wantErr    bool
	}{
		{name: "no job uses the namespace of the resource", hasSecrets: true, want: "testkube"},
		{name: "an empty job namespace uses the namespace of the resource", job: &testworkflowsv1.JobConfig{}, hasSecrets: true, want: "testkube"},
		{name: "a static job namespace with secrets", job: &testworkflowsv1.JobConfig{Namespace: "ephemeral-test"}, hasSecrets: true, want: "ephemeral-test"},
		{name: "a static job namespace without secrets", job: &testworkflowsv1.JobConfig{Namespace: "ephemeral-test"}, want: "ephemeral-test"},
		{name: "a template job namespace without secrets", job: &testworkflowsv1.JobConfig{Namespace: "{{ config.namespace }}"}, want: "{{ config.namespace }}"},
		{name: "a template job namespace with secrets", job: &testworkflowsv1.JobConfig{Namespace: "{{ config.namespace }}"}, hasSecrets: true, wantErr: true},
		{name: "a partial template job namespace with secrets", job: &testworkflowsv1.JobConfig{Namespace: "pr-{{ config.pr }}"}, hasSecrets: true, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := secretsNamespace("testkube", tt.job, tt.hasSecrets)
			if tt.wantErr {
				assert.ErrorContains(t, err, "resolves only at execution time")
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
