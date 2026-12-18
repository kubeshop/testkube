package kubernetesworker

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/paralleldata"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor"
)

func TestWorker_ExecutePassesTheParallelGroupsToThePod(t *testing.T) {
	groups := map[string]paralleldata.Group{"seed": {Count: 1, Workers: []paralleldata.Worker{{Outputs: map[string]string{"value": "1"}}}}}

	var got testworkflowprocessor.BundleOptions
	processor := testworkflowprocessor.NewMockProcessor(gomock.NewController(t))
	processor.EXPECT().Bundle(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ *testworkflowsv1.TestWorkflow, options testworkflowprocessor.BundleOptions, _ ...interface{}) (*testworkflowprocessor.Bundle, error) {
			got = options
			return &testworkflowprocessor.Bundle{Job: batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Namespace: "ns"}}}, nil
		})
	w := NewWorker(fake.NewSimpleClientset(), processor, Config{
		Cluster: ClusterConfig{DefaultNamespace: "ns", Namespaces: map[string]NamespaceConfig{"ns": {}}},
	})

	_, err := w.Execute(context.Background(), executionworkertypes.ExecuteRequest{
		ResourceId:     "worker-1",
		Execution:      testworkflowconfig.ExecutionConfig{Id: "exec-1"},
		ParallelGroups: groups,
	})
	require.NoError(t, err)
	assert.Equal(t, groups, got.Config.ParallelGroups)
}
