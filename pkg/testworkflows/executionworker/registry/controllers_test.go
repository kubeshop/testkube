package registry

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/controller"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
)

func TestControllersRegistry_Connect_CreatorLeaves(t *testing.T) {
	tests := []struct {
		name string
		// duringConnect is true when the creator leaves before the controller is ready.
		duringConnect  bool
		wantCreatorErr error
	}{
		{name: "after the connect, the other caller still gets updates"},
		{name: "during the connect, the other caller connects again", duringConnect: true, wantCreatorErr: context.Canceled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The bubble also fails when a watcher goroutine stays after the last release.
			synctest.Test(t, func(t *testing.T) {
				client := fake.NewSimpleClientset(newTestJob(), newTestPod(""))
				r := NewControllersRegistry(client, NewNamespacesRegistry(client, "ns", nil, 10), "", 10)

				creatorCtx, creatorLeaves := context.WithCancel(t.Context())
				t.Cleanup(creatorLeaves)
				// The controller reads its first state after a timer, so the connect waits until the clock moves.
				creator := connectInBackground(creatorCtx, r)
				synctest.Wait()
				other := connectInBackground(t.Context(), r)
				synctest.Wait()

				if tt.duringConnect {
					creatorLeaves()
				}
				creatorResult, otherResult := <-creator, <-other
				require.ErrorIs(t, creatorResult.err, tt.wantCreatorErr)
				require.NoError(t, otherResult.err)
				creatorLeaves()
				creatorResult.recycle()
				synctest.Wait()

				_, err := client.CoreV1().Pods("ns").Update(t.Context(), newTestPod("10.0.0.1"), metav1.UpdateOptions{})
				require.NoError(t, err)
				time.Sleep(2 * DeregisterDelay)
				synctest.Wait()
				podIP, err := otherResult.ctrl.PodIP()
				require.NoError(t, err)
				assert.Equal(t, "10.0.0.1", podIP)

				otherResult.recycle()
				time.Sleep(2 * DeregisterDelay)
				synctest.Wait()
				ctrl, _ := r.Get("exec-1")
				assert.Nil(t, ctrl, "the registry must drop the controller after the last release")
			})
		})
	}
}

type connectResult struct {
	ctrl    controller.Controller
	recycle func()
	err     error
}

func connectInBackground(ctx context.Context, r ControllersRegistry) <-chan connectResult {
	results := make(chan connectResult, 1)
	go func() {
		ctrl, recycle, err := r.Connect(ctx, "exec-1", executionworkertypes.Hints{Namespace: "ns"})
		results <- connectResult{ctrl: ctrl, recycle: recycle, err: err}
	}()
	return results
}

func newTestJob() *batchv1.Job {
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "exec-1", Namespace: "ns", ResourceVersion: "1"},
		Spec: batchv1.JobSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{
			Annotations: map[string]string{constants.SignatureAnnotationName: "[]"},
		}}},
	}
}

func newTestPod(ip string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "exec-1-pod", Namespace: "ns", ResourceVersion: "2", Labels: map[string]string{constants.ResourceIdLabelName: "exec-1"}},
		Status:     corev1.PodStatus{Phase: corev1.PodPending, PodIP: ip},
	}
}
