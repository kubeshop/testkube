package testworkflowconfig

import (
	"encoding/json"
	"reflect"
	"strings"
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

// An older init or toolkit image decodes the config without knowing a newer field. Go
// matches JSON keys case-insensitively, so a new key must not equal any other key of the
// same struct under case folding, or an older binary decodes it into the wrong field.
func TestExecutionConfig_GlobalPodKeyDoesNotCollideCaseInsensitively(t *testing.T) {
	typ := reflect.TypeOf(ExecutionConfig{})
	f, ok := typ.FieldByName("GlobalPod")
	require.True(t, ok)
	key := strings.Split(f.Tag.Get("json"), ",")[0]
	for i := 0; i < typ.NumField(); i++ {
		other := typ.Field(i)
		if other.Name == f.Name {
			continue
		}
		otherKey := strings.Split(other.Tag.Get("json"), ",")[0]
		assert.False(t, strings.EqualFold(key, otherKey), "json key %q of GlobalPod collides with %q of %s", key, otherKey, other.Name)
	}
}
