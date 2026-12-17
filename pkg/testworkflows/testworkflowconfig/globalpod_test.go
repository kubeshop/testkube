package testworkflowconfig

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
)

func TestExecutionConfig_GlobalPodRoundTrip(t *testing.T) {
	in := ExecutionConfig{Id: "e1", ParentIds: "p1", GlobalPod: &testworkflowsv1.PodConfig{Annotations: map[string]string{"a": "b"}}}
	raw, err := json.Marshal(in)
	require.NoError(t, err)

	var out ExecutionConfig
	require.NoError(t, json.Unmarshal(raw, &out))
	assert.Equal(t, in, out)
}

// An older init or toolkit image decodes the config without knowing GlobalPod. Go matches
// JSON keys case-insensitively, so the key must not collide with any existing one.
func TestExecutionConfig_GlobalPodIsIgnoredByOlderBinaries(t *testing.T) {
	type olderExecutionConfig struct {
		Id        string                   `json:"i,omitempty"`
		GroupId   string                   `json:"g,omitempty"`
		ParentIds string                   `json:"p,omitempty"`
		GlobalEnv []testworkflowsv1.EnvVar `json:"G,omitempty"`
	}
	raw, err := json.Marshal(ExecutionConfig{Id: "e1", ParentIds: "p1", GlobalPod: &testworkflowsv1.PodConfig{Labels: map[string]string{"a": "b"}}})
	require.NoError(t, err)

	var out olderExecutionConfig
	require.NoError(t, json.Unmarshal(raw, &out))
	assert.Equal(t, "p1", out.ParentIds)
}
