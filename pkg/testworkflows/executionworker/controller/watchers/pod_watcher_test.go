package watchers

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestPodWatcher_Retry(t *testing.T) {
	testWatcherRetry(t,
		func(version, objectVersion string) *corev1.PodList {
			return &corev1.PodList{
				ListMeta: metav1.ListMeta{ResourceVersion: version},
				Items:    []corev1.Pod{{ObjectMeta: metav1.ObjectMeta{Name: "pod-1", ResourceVersion: objectVersion}}},
			}
		},
		func(ctx context.Context, client kubernetesClient[corev1.PodList, any], opts metav1.ListOptions) interface{ Err() error } {
			return NewPodWatcher(ctx, client, opts, func(*corev1.Pod) {})
		},
	)
}
