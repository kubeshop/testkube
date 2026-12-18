package testworkflowprocessor

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/executioncache/volume"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/stage"
)

func TestStepCacheVolume_NotAttached(t *testing.T) {
	claim := &testworkflowconfig.StepCacheVolumeConfig{ClaimName: "shared-cache", ID: "vol"}
	tests := map[string]struct {
		cfg    *testworkflowconfig.StepCacheVolumeConfig
		rootID string
	}{
		"no volume":            {cfg: nil, rootID: "exec"},
		"no claim":             {cfg: &testworkflowconfig.StepCacheVolumeConfig{ID: "vol"}, rootID: "exec"},
		"no root to name from": {cfg: claim, rootID: ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			layer := NewIntermediate("").AppendStepCacheVolume(tt.cfg, tt.rootID)
			_, ok := layer.StepCacheVolumeMount("/cache", "", true)
			assert.False(t, ok)
			assert.Empty(t, layer.StepCacheVolumeID())
			assert.Empty(t, layer.StepCacheInboxName())
			assert.Empty(t, layer.Volumes())
		})
	}
}

func TestStepCacheVolume_OneVolumeForEveryMount(t *testing.T) {
	layer := NewIntermediate("").
		AppendStepCacheVolume(&testworkflowconfig.StepCacheVolumeConfig{ClaimName: "shared-cache", ID: "vol"}, "exec")
	assert.Equal(t, "vol", layer.StepCacheVolumeID())
	assert.Equal(t, volume.InboxFor("exec"), layer.StepCacheInboxName())

	store, ok := layer.StepCacheVolumeMount("/store", "", true)
	require.True(t, ok)
	inbox, ok := layer.StepCacheVolumeMount("/inbox", layer.StepCacheInboxName(), false)
	require.True(t, ok)

	require.Len(t, layer.Volumes(), 1)
	require.NotNil(t, layer.Volumes()[0].PersistentVolumeClaim)
	assert.Equal(t, "shared-cache", layer.Volumes()[0].PersistentVolumeClaim.ClaimName)
	name := layer.Volumes()[0].Name
	assert.Equal(t, corev1.VolumeMount{Name: name, MountPath: "/store", ReadOnly: true}, store)
	assert.Equal(t, corev1.VolumeMount{Name: name, MountPath: "/inbox", SubPath: volume.InboxFor("exec")}, inbox)
}

func findMount(mounts []corev1.VolumeMount, path string) *corev1.VolumeMount {
	for i := range mounts {
		if mounts[i].MountPath == path {
			return &mounts[i]
		}
	}
	return nil
}

func TestProcessCache_SharedVolume(t *testing.T) {
	step := testworkflowsv1.Step{}
	step.Cache = &testworkflowsv1.StepCache{Key: "deps", Paths: []string{"/deps"}}
	layer := NewIntermediate("").
		AppendStepCacheVolume(&testworkflowconfig.StepCacheVolumeConfig{ClaimName: "shared-cache", ID: "vol"}, "exec")
	container := layer.ContainerDefaults().CreateChild()

	restore, err := ProcessCacheRestore(nil, layer, container, step)
	require.NoError(t, err)
	restored := restore.(stage.ContainerStage).Container()
	store := findMount(restored.VolumeMounts(), cacheVolumePath)
	require.NotNil(t, store)
	assert.True(t, store.ReadOnly, "a restore reads what any execution saved, so it must not be able to change it")
	assert.Contains(t, restored.Env(), testworkflowsv1.EnvVar{EnvVar: corev1.EnvVar{Name: volume.EnvStorePath, Value: cacheVolumePath}})
	assert.Contains(t, restored.Env(), testworkflowsv1.EnvVar{EnvVar: corev1.EnvVar{Name: volume.EnvVolumeID, Value: "vol"}})

	save, err := ProcessCacheSave(nil, layer, container, step)
	require.NoError(t, err)
	saved := save.(stage.ContainerStage).Container()
	inbox := findMount(saved.VolumeMounts(), cacheInboxPath)
	require.NotNil(t, inbox)
	assert.False(t, inbox.ReadOnly)
	assert.Equal(t, volume.InboxFor("exec"), inbox.SubPath, "a save may only write its own execution's directory")
	assert.Nil(t, findMount(saved.VolumeMounts(), cacheVolumePath))
	assert.Contains(t, saved.Env(), testworkflowsv1.EnvVar{EnvVar: corev1.EnvVar{Name: volume.EnvInboxPath, Value: cacheInboxPath}})
	assert.Contains(t, saved.Env(), testworkflowsv1.EnvVar{EnvVar: corev1.EnvVar{Name: volume.EnvInboxName, Value: volume.InboxFor("exec")}})
	assert.Contains(t, saved.Env(), testworkflowsv1.EnvVar{EnvVar: corev1.EnvVar{Name: volume.EnvVolumeID, Value: "vol"}})
}
