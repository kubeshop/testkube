package watchers

import (
	"context"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestJobWatcher_Retry(t *testing.T) {
	testWatcherRetry(t,
		func(version, objectVersion string) *batchv1.JobList {
			return &batchv1.JobList{
				ListMeta: metav1.ListMeta{ResourceVersion: version},
				Items:    []batchv1.Job{{ObjectMeta: metav1.ObjectMeta{Name: "job-1", ResourceVersion: objectVersion}}},
			}
		},
		func(ctx context.Context, client kubernetesClient[batchv1.JobList, any], opts metav1.ListOptions) interface{ Err() error } {
			return NewJobWatcher(ctx, client, opts, func(*batchv1.Job) {})
		},
	)
}
