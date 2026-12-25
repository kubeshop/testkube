package watchers

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
)

// jobWithCondition returns a job with a deadline of 60 seconds and one true condition.
func jobWithCondition(conditionType batchv1.JobConditionType, reason string) *batchv1.Job {
	return &batchv1.Job{
		Spec: batchv1.JobSpec{ActiveDeadlineSeconds: common.Ptr(int64(60))},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{
			Type:   conditionType,
			Status: corev1.ConditionTrue,
			Reason: reason,
		}}},
	}
}

// listResponse is the answer of the API server to one list: an error, or a list with one object.
type listResponse struct {
	version       string
	objectVersion string
	err           error
}

// rejectingClient answers each list with the next response, and repeats the last one. It ends every watch at once:
// it closes the watch, or it first sends an error for a version that is too old.
type rejectingClient[T any] struct {
	t             *testing.T
	newList       func(version, objectVersion string) *T
	responses     []listResponse
	expired       bool
	listVersions  []string
	watchVersions []string
}

func (c *rejectingClient[T]) List(_ context.Context, opts metav1.ListOptions) (*T, error) {
	response := c.responses[min(len(c.listVersions), len(c.responses)-1)]
	c.listVersions = append(c.listVersions, opts.ResourceVersion)
	if response.err != nil {
		return nil, response.err
	}
	return c.newList(response.version, response.objectVersion), nil
}

// Watch fails the test when a watcher watches too many times, and then blocks each new watch.
// The clock of a synctest bubble moves only when all goroutines block, so a retry loop without a delay would never end.
func (c *rejectingClient[T]) Watch(ctx context.Context, opts metav1.ListOptions) (watch.Interface, error) {
	const limit = 100
	c.watchVersions = append(c.watchVersions, opts.ResourceVersion)
	if len(c.watchVersions) >= limit {
		c.t.Errorf("the watcher watched %d times, so it retries without a delay", limit)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if !c.expired {
		return watch.NewEmptyWatch(), nil
	}
	watcher := watch.NewFakeWithChanSize(1, false)
	watcher.Error(&apierrors.NewResourceExpired("too old resource version").ErrStatus)
	return watcher, nil
}

// testWatcherRetry checks the retry contract that the job watcher and the pod watcher share.
func testWatcherRetry[T any](
	t *testing.T,
	newList func(version, objectVersion string) *T,
	start func(ctx context.Context, client kubernetesClient[T, any], opts metav1.ListOptions) interface{ Err() error },
) {
	const rejected = "500"
	tests := []struct {
		name      string
		responses []listResponse
		// expired sends an error for a version that is too old into each watch, instead of a close.
		expired           bool
		wantWatchVersions []string
	}{
		{
			name:              "a watch that closes is retried from a new list after a delay",
			responses:         []listResponse{{version: "1000", objectVersion: "1000"}},
			wantWatchVersions: []string{"1000", "1000", "1000"},
		},
		{
			name:              "a version that is too old is retried from a new list after a delay",
			responses:         []listResponse{{version: "1000", objectVersion: "1000"}},
			expired:           true,
			wantWatchVersions: []string{"1000", "1000", "1000"},
		},
		{
			name: "an object that did not change is watched from the version of the list",
			responses: []listResponse{
				{version: "9001", objectVersion: rejected},
				{version: "9002", objectVersion: rejected},
				{version: "9003", objectVersion: rejected},
			},
			expired:           true,
			wantWatchVersions: []string{"9001", "9002", "9003"},
		},
		{
			name: "a temporary list failure does not end the watcher",
			responses: []listResponse{
				{version: "1000", objectVersion: "1000"},
				{err: apierrors.NewServiceUnavailable("the server is currently unable to handle the request")},
				{version: "1000", objectVersion: "1000"},
			},
			wantWatchVersions: []string{"1000", "1000", "1000"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := &rejectingClient[T]{t: t, newList: newList, responses: tt.responses, expired: tt.expired}
				watcher := start(t.Context(), client, metav1.ListOptions{ResourceVersion: rejected})

				// The delay doubles from one second, so the retries come after one second and after three seconds.
				time.Sleep(4 * time.Second)
				synctest.Wait()

				assert.NoError(t, watcher.Err(), "the watcher ended instead of a retry")
				assert.Equal(t, []string{"", "", ""}, client.listVersions, "each list asks for the latest version")
				assert.Equal(t, tt.wantWatchVersions, client.watchVersions)
			})
		})
	}
}

func TestGetJobError(t *testing.T) {
	deleted := metav1.NewTime(time.Now())
	tests := []struct {
		name string
		job  *batchv1.Job
		want string
	}{
		{
			name: "actor and reason token",
			job: &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				constants.AnnotationTerminationActor:  string(testkube.StopActorRunner),
				constants.AnnotationTerminationReason: string(testkube.StopReasonExecutionStuck),
			}}},
			want: "by the runner: the execution is stuck in the running state",
		},
		{
			name: "actor, reason token, and detail",
			job: &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				constants.AnnotationTerminationActor:  string(testkube.StopActorRunner),
				constants.AnnotationTerminationReason: string(testkube.StopReasonWorkerResumeFailed),
				constants.AnnotationTerminationDetail: "pod not found",
			}}},
			want: "by the runner: the parallel worker could not be resumed: pod not found",
		},
		{
			name: "actor without a reason",
			job: &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				constants.AnnotationTerminationActor: string(testkube.StopActorUser),
			}}},
			want: "by the user",
		},
		{
			name: "token without words yet keeps its raw text",
			job: &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				constants.AnnotationTerminationActor:  string(testkube.StopActorControlPlane),
				constants.AnnotationTerminationReason: "later-added",
			}}},
			want: "by the control plane: later-added",
		},
		{
			name: "free text without an actor, as an older worker writes it",
			job: &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				constants.AnnotationTerminationReason: "Job has been aborted by the system",
			}}},
			want: "Job has been aborted by the system",
		},
		{
			name: "deleted job with no annotation",
			job:  &batchv1.Job{ObjectMeta: metav1.ObjectMeta{DeletionTimestamp: &deleted}},
			want: "by the system",
		},
		{
			name: "job that still runs",
			job:  &batchv1.Job{},
			want: "",
		},
		{
			name: "job that failed on its deadline",
			job:  jobWithCondition(batchv1.JobFailed, ReasonDeadlineExceeded),
			want: "Job timed out after 60 seconds",
		},
		{
			name: "a deadline of one second uses the singular",
			job: func() *batchv1.Job {
				job := jobWithCondition(batchv1.JobFailed, ReasonDeadlineExceeded)
				job.Spec.ActiveDeadlineSeconds = common.Ptr(int64(1))
				return job
			}(),
			want: "Job timed out after 1 second",
		},
		{
			name: "job that is about to fail on its deadline",
			job:  jobWithCondition(batchv1.JobFailureTarget, ReasonDeadlineExceeded),
			want: "Job timed out after 60 seconds",
		},
		{
			name: "job that is about to fail for another reason",
			job:  jobWithCondition(batchv1.JobFailureTarget, "BackoffLimitExceeded"),
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, GetJobError(tt.job))
		})
	}
}

func TestGetJobStop(t *testing.T) {
	deleted := metav1.NewTime(time.Now())
	aborted := string(testkube.ABORTED_TestWorkflowStatus)
	tests := []struct {
		name string
		job  *batchv1.Job
		want testkube.Stop
	}{
		{
			name: "reads the four annotations",
			job: &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{
				constants.AnnotationTerminationCode:   string(testkube.CANCELED_TestWorkflowStatus),
				constants.AnnotationTerminationActor:  string(testkube.StopActorUser),
				constants.AnnotationTerminationReason: string(testkube.StopReasonAbortAll),
				constants.AnnotationTerminationDetail: "the whole workflow",
			}}},
			want: testkube.Stop{
				Code:   string(testkube.CANCELED_TestWorkflowStatus),
				Actor:  testkube.StopActorUser,
				Reason: testkube.StopReasonAbortAll,
				Detail: "the whole workflow",
			},
		},
		{
			name: "names the system for a deleted job without annotations",
			job:  &batchv1.Job{ObjectMeta: metav1.ObjectMeta{DeletionTimestamp: &deleted}},
			want: testkube.Stop{Code: aborted, Actor: testkube.StopActorSystem},
		},
		{
			name: "keeps the annotated actor of a deleted job",
			job: &batchv1.Job{ObjectMeta: metav1.ObjectMeta{
				DeletionTimestamp: &deleted,
				Annotations:       map[string]string{constants.AnnotationTerminationActor: string(testkube.StopActorTrigger)},
			}},
			want: testkube.Stop{Code: aborted, Actor: testkube.StopActorTrigger},
		},
		{
			name: "reports the code only for a job that still runs",
			job:  &batchv1.Job{},
			want: testkube.Stop{Code: aborted},
		},
		{
			name: "reports the default code without a job",
			want: testkube.Stop{Code: aborted},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, GetJobStop(tt.job))
		})
	}
}
