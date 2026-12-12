// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package commands

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/controller"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
)

const testResourceID = "test-exec-db-0"

var podsResource = schema.GroupResource{Resource: "pods"}

// serviceUnavailable is the error a DELETE produces when the API server answers HTTP 503, which
// is what the reported incident carried.
func serviceUnavailable() error {
	return apierrors.NewGenericServerResponse(503, "delete", podsResource, "", "", 0, true)
}

func forbidden() error {
	return apierrors.NewForbidden(podsResource, "", errors.New("cannot deletecollection resource \"pods\""))
}

// fakeRetryClock is a retryClock whose time moves only when the command waits. The waits and the
// health deadline then come in the same order on each run, also on a machine under load.
type fakeRetryClock struct {
	now   time.Duration
	waits []time.Duration
}

// fakeDeadline is the deadline of a context from fakeRetryClock.withTimeout.
type fakeDeadline struct {
	at     time.Duration
	cancel context.CancelCauseFunc
}

type fakeDeadlineKey struct{}

func (c *fakeRetryClock) withTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	ctx = context.WithValue(ctx, fakeDeadlineKey{}, &fakeDeadline{at: c.now + d, cancel: cancel})
	return ctx, func() { cancel(context.Canceled) }
}

// wait moves the time by d. A wait that gets to the deadline of ctx ends at the deadline, and the
// deadline wins.
func (c *fakeRetryClock) wait(ctx context.Context, d time.Duration) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	c.waits = append(c.waits, d)
	if deadline, ok := ctx.Value(fakeDeadlineKey{}).(*fakeDeadline); ok && c.now+d >= deadline.at {
		c.now = deadline.at
		deadline.cancel(context.DeadlineExceeded)
		return context.DeadlineExceeded
	}
	c.now += d
	return nil
}

// captureStdout collects what the command prints, because the warnings are plain fmt.Printf.
// The pipe is drained concurrently: output larger than the pipe buffer would otherwise block the
// subject forever instead of failing the test.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	require.NoError(t, err)

	drained := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, copyErr := io.Copy(&buf, reader)
		if copyErr != nil {
			buf.WriteString("\n[capture error: " + copyErr.Error() + "]")
		}
		drained <- buf.String()
	}()

	previous := os.Stdout
	os.Stdout = writer
	// Restore on the way out whatever happens: a panic or a failed require inside fn would
	// otherwise leave every later test in the package writing into this pipe.
	defer func() {
		os.Stdout = previous
		_ = writer.Close()
		_ = reader.Close()
	}()

	fn()

	os.Stdout = previous
	require.NoError(t, writer.Close())
	return <-drained
}

func oneService() []executionworkertypes.ListResultItem {
	return []executionworkertypes.ListResultItem{{
		Resource:  testworkflowconfig.ResourceConfig{Id: testResourceID},
		Namespace: "testkube",
	}}
}

// healthyPod is a service pod with no termination or waiting problems.
func healthyPod() *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "svc-pod",
			Namespace: "testkube",
			Labels:    map[string]string{"testkube.io/resource": testResourceID},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:  "main",
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}},
		},
	}
}

// healthyClientSet holds a healthy service pod.
func healthyClientSet() kubernetes.Interface {
	return k8sfake.NewSimpleClientset(healthyPod())
}

func TestIsTransientCleanupError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"service unavailable 503", serviceUnavailable(), true},
		{"too many requests 429", apierrors.NewTooManyRequests("slow down", 1), true},
		{"server timeout", apierrors.NewServerTimeout(podsResource, "delete", 1), true},
		{"request timeout", apierrors.NewTimeoutError("timed out", 1), true},
		{"connection refused", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}, true},
		// A 502 carries the InternalError reason, so it only matches by status code. It comes
		// from whatever fronts the API server, which a rolling control-plane upgrade produces.
		{"bad gateway 502", apierrors.NewGenericServerResponse(502, "delete", podsResource, "", "", 0, true), true},
		{"gateway timeout 504", apierrors.NewGenericServerResponse(504, "delete", podsResource, "", "", 0, true), true},
		{"forbidden 403", forbidden(), false},
		{"not found 404", apierrors.NewNotFound(podsResource, "svc-pod"), false},
		{"bad request 400", apierrors.NewBadRequest("malformed"), false},
		// Dropped from the transient set deliberately: a 409 cannot realistically come from a
		// label-selector DeleteCollection, and a 500 is usually a failing admission webhook,
		// which is persistent and must stay loud.
		{"conflict 409", apierrors.NewConflict(podsResource, "svc-pod", errors.New("conflict")), false},
		{"internal error 500", apierrors.NewInternalError(errors.New("webhook refused")), false},
		// These satisfy net.Error but name a broken endpoint the operator has to fix, so the
		// catch-all must not swallow them.
		{"dns name does not exist", &net.DNSError{Err: "no such host", IsNotFound: true}, false},
		{"untrusted certificate", &url.Error{Op: "Get", URL: "https://api", Err: x509.UnknownAuthorityError{}}, false},
		// Context errors mean the caller is going away, not that the server is briefly unwell.
		{"context canceled", context.Canceled, false},
		{"context deadline exceeded", context.DeadlineExceeded, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isTransientCleanupError(tt.err))
		})
	}
}

// The group cleanup joins the errors of its concurrent deletes, so neither verdict may depend on
// which of them happened to finish first. Retrying needs one transient branch to be worth it,
// while downgrading needs every branch to be transient. A mixed aggregate must stay fatal, or a
// permanent misconfiguration would only be reported when no blip co-occurred with it.
func TestCleanupErrorAggregates(t *testing.T) {
	notFound := apierrors.NewNotFound(podsResource, "svc-pod")

	tests := []struct {
		name          string
		err           error
		wantRetry     bool
		wantDowngrade bool
	}{
		{"single transient branch", errors.Join(serviceUnavailable()), true, true},
		{"every branch transient", errors.Join(serviceUnavailable(), serviceUnavailable()), true, true},
		{"permanent then transient", errors.Join(forbidden(), serviceUnavailable()), true, false},
		{"transient then permanent", errors.Join(serviceUnavailable(), forbidden()), true, false},
		{"no transient branch", errors.Join(forbidden(), notFound), false, false},
		{"nested mixed aggregate", errors.Join(errors.Join(forbidden()), errors.Join(serviceUnavailable())), true, false},
		{"nested all transient", errors.Join(errors.Join(serviceUnavailable()), errors.Join(serviceUnavailable())), true, true},
		{"transient plus cancellation", errors.Join(serviceUnavailable(), context.Canceled), true, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.wantRetry, shouldRetryCleanupError(tt.err), "retry decision")
			assert.Equal(t, tt.wantDowngrade, isFullyTransientCleanupError(tt.err), "downgrade decision")
		})
	}
}

// failures returns n errors that build makes, for a call that fails n times in a row.
func failures(n int, build func() error) []error {
	errs := make([]error, n)
	for i := range errs {
		errs[i] = build()
	}
	return errs
}

// linearWaits is the waits of the cleanup policy after n failed attempts.
func linearWaits(n int) []time.Duration {
	var waits []time.Duration
	for i := 1; i <= n; i++ {
		waits = append(waits, time.Duration(i)*cleanupRetryDelay)
	}
	return waits
}

func TestRunKill(t *testing.T) {
	const oomMessage = `The service "exec-db" ran out of memory.`
	const teardownWarning = "warning: cleaning up resources"
	tests := []struct {
		name string
		// listErrs and destroyErrs are the errors of the calls in order. After them a call works.
		listErrs        []error
		destroyErrs     []error
		cancelOnDestroy bool
		// pod is the pod of the service, nil for none. Its first readFailures reads fail with readErr.
		pod          *corev1.Pod
		readFailures int
		readErr      error

		wantErr      []string
		wantOOM      bool
		wantLists    int
		wantDestroys int
		wantReads    int
		wantWaits    []time.Duration
		wantOut      []string
		wantNotOut   []string
	}{
		{
			name:         "passes when teardown succeeds",
			pod:          healthyPod(),
			wantLists:    1,
			wantDestroys: 1,
			wantReads:    1,
			wantNotOut:   []string{teardownWarning},
		},
		{
			name:         "recovers when a transient teardown error clears",
			destroyErrs:  failures(2, serviceUnavailable),
			pod:          healthyPod(),
			wantLists:    1,
			wantDestroys: 3,
			wantReads:    1,
			wantWaits:    linearWaits(2),
			wantNotOut:   []string{teardownWarning},
		},
		{
			// The steps passed, so an exhausted transient teardown must not take the run down with it.
			name:         "passes with a warning when a transient teardown error exhausts the budget",
			destroyErrs:  failures(cleanupRetryCount, serviceUnavailable),
			pod:          healthyPod(),
			wantLists:    1,
			wantDestroys: cleanupRetryCount,
			wantReads:    1,
			wantWaits:    linearWaits(cleanupRetryCount - 1),
			wantOut:      []string{teardownWarning, "the server is currently unable to handle the request"},
		},
		{
			name:         "fails fast on a permanent teardown error",
			destroyErrs:  failures(1, forbidden),
			pod:          healthyPod(),
			wantErr:      []string{"cleaning up resources"},
			wantLists:    1,
			wantDestroys: 1,
			wantReads:    1,
		},
		{
			// The group cleanup deletes each resource kind concurrently, so one permanent failure can
			// arrive joined with an unrelated blip. It is retried, because the blip might clear, but the
			// permanent branch still fails the step: otherwise a missing RBAC rule would be reported
			// only on the runs where nothing else happened to go wrong.
			name:         "fails when an aggregate mixes a permanent error with a transient one",
			destroyErrs:  failures(cleanupRetryCount, func() error { return errors.Join(forbidden(), serviceUnavailable()) }),
			pod:          healthyPod(),
			wantErr:      []string{"cleaning up resources"},
			wantLists:    1,
			wantDestroys: cleanupRetryCount,
			wantReads:    1,
			wantWaits:    linearWaits(cleanupRetryCount - 1),
			wantNotOut:   []string{teardownWarning},
		},
		{
			// A cancelled teardown is not a passed teardown: the step keeps failing as it did before.
			name:            "fails when the context is cancelled mid-teardown",
			destroyErrs:     failures(1, serviceUnavailable),
			cancelOnDestroy: true,
			pod:             healthyPod(),
			wantErr:         []string{"cleaning up resources"},
			wantLists:       1,
			wantDestroys:    1,
			wantReads:       1,
		},
		{
			name:         "fails when a service is unhealthy",
			pod:          oomKilledPod(),
			wantErr:      []string{oomMessage},
			wantOOM:      true,
			wantLists:    1,
			wantDestroys: 1,
			wantReads:    1,
		},
		{
			// The teardown downgrade must not swallow a health failure.
			name:         "reports the health failure even when teardown also exhausts",
			destroyErrs:  failures(cleanupRetryCount, serviceUnavailable),
			pod:          oomKilledPod(),
			wantErr:      []string{oomMessage},
			wantOOM:      true,
			wantLists:    1,
			wantDestroys: cleanupRetryCount,
			wantReads:    1,
			wantWaits:    linearWaits(cleanupRetryCount - 1),
			wantOut:      []string{teardownWarning},
		},
		{
			name:         "recovers when a transient list error clears",
			listErrs:     failures(2, serviceUnavailable),
			pod:          healthyPod(),
			wantLists:    3,
			wantDestroys: 1,
			wantReads:    1,
			wantWaits:    linearWaits(2),
		},
		{
			// A failed list leaves the namespace set and the per-service instructions unknown, so the
			// step cannot do its job at all and stays fatal.
			name:      "fails when the list never succeeds",
			listErrs:  failures(cleanupRetryCount, serviceUnavailable),
			pod:       healthyPod(),
			wantErr:   []string{"listing service instances"},
			wantLists: cleanupRetryCount,
			wantWaits: linearWaits(cleanupRetryCount - 1),
		},
		{
			// A single blip reading the pod must not skip the check, or an OOMKilled service passes.
			name:         "a blip in the health read does not hide an unhealthy service",
			pod:          oomKilledPod(),
			readFailures: 2,
			readErr:      serviceUnavailable(),
			wantErr:      []string{oomMessage},
			wantOOM:      true,
			wantLists:    1,
			wantDestroys: 1,
			wantReads:    3,
			wantWaits:    linearWaits(2),
		},
		{
			// A sustained outage leaves health unverified. That stays non-fatal on purpose, because failing
			// here would let an infrastructure problem overturn a passed test, but it must say so. The
			// retries of one service stay inside the health deadline.
			name:         "a sustained outage leaves health unverified and says so",
			pod:          oomKilledPod(),
			readFailures: 99,
			readErr:      serviceUnavailable(),
			wantLists:    1,
			wantDestroys: 1,
			wantReads:    cleanupRetryCount,
			wantWaits:    linearWaits(cleanupRetryCount - 1),
			wantOut:      []string{"service health not verified (transient)"},
			wantNotOut:   []string{"service health not verified (deadline)"},
		},
		{
			// A denied read disables the check on every run, so it must not burn the budget or read like a blip.
			name:         "a permanent health read error is not retried",
			pod:          oomKilledPod(),
			readFailures: 99,
			readErr:      forbidden(),
			wantLists:    1,
			wantDestroys: 1,
			wantReads:    1,
			wantOut:      []string{"service health not verified (permanent)"},
		},
		{
			// The pod may already be gone when the step runs, so the check fails open.
			name:         "a missing pod fails open",
			wantLists:    1,
			wantDestroys: 1,
			wantReads:    1,
			wantOut:      []string{"no pod found for service health check"},
			wantNotOut:   []string{"service health not verified"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := &fakeRetryClock{}
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			cs, reads := flakyHealthClientSet(tt.readFailures, tt.readErr, tt.pod)

			ctrl := gomock.NewController(t)
			worker := executionworkertypes.NewMockWorker(ctrl)
			lists, destroys := 0, 0
			worker.EXPECT().List(gomock.Any(), gomock.Any()).
				DoAndReturn(func(context.Context, executionworkertypes.ListOptions) ([]executionworkertypes.ListResultItem, error) {
					lists++
					if lists <= len(tt.listErrs) {
						return nil, tt.listErrs[lists-1]
					}
					return oneService(), nil
				}).AnyTimes()
			worker.EXPECT().DestroyGroup(gomock.Any(), "svc-group", gomock.Any()).
				DoAndReturn(func(context.Context, string, executionworkertypes.DestroyOptions) error {
					destroys++
					if tt.cancelOnDestroy {
						cancel()
					}
					if destroys <= len(tt.destroyErrs) {
						return tt.destroyErrs[destroys-1]
					}
					return nil
				}).AnyTimes()

			var err error
			out := captureStdout(t, func() {
				err = runKill(ctx, clock, worker, cs, "testkube", "ref", "svc-group", nil, nil)
			})

			if len(tt.wantErr) == 0 {
				assert.NoError(t, err)
			} else {
				require.Error(t, err)
				for _, part := range tt.wantErr {
					assert.Contains(t, err.Error(), part)
				}
			}
			if tt.wantOOM {
				assertOOMKilled(t, err)
			}
			assert.Equal(t, tt.wantLists, lists, "lists")
			assert.Equal(t, tt.wantDestroys, destroys, "destroys")
			assert.Equal(t, tt.wantReads, *reads, "health reads")
			assert.Equal(t, tt.wantWaits, clock.waits, "waits")
			for _, want := range tt.wantOut {
				assert.Contains(t, out, want)
			}
			for _, notWant := range tt.wantNotOut {
				assert.NotContains(t, out, notWant)
			}
		})
	}
}

// flakyHealthClientSet fails the pod List with err for the first failures reads, then serves the
// seeded pod, or no pod when pod is nil. It reports how many reads were attempted.
func flakyHealthClientSet(failures int, err error, pod *corev1.Pod) (kubernetes.Interface, *int) {
	var objects []runtime.Object
	if pod != nil {
		objects = append(objects, pod)
	}
	cs := k8sfake.NewSimpleClientset(objects...)
	attempts := 0
	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		attempts++
		if attempts <= failures {
			return true, nil, err
		}
		return false, nil, nil
	})
	return cs, &attempts
}

func oomKilledPod() *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "svc-pod",
			Namespace: "testkube",
			Labels:    map[string]string{"testkube.io/resource": testResourceID},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name: "main",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
					Reason: "OOMKilled",
				}},
			}},
		},
	}
}

// A connection cut mid-response carries no status at all. client-go wraps it as "unexpected
// error when reading response body. Please retry." A draining sidecar at the end of a run
// produces exactly this, so it has to count as transient or the reported bug survives in a
// shape the status-based cases never reach.
func TestIsTransientCleanupErrorOnSeveredConnections(t *testing.T) {
	clientGoWrapped := func(cause error) error {
		return fmt.Errorf("unexpected error when reading response body. Please retry. Original error: %w", cause)
	}

	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"unexpected eof mid-body", clientGoWrapped(io.ErrUnexpectedEOF), true},
		{"plain eof", clientGoWrapped(io.EOF), true},
		{"connection reset by peer", clientGoWrapped(errors.New("read tcp 10.0.0.1:443: connection reset by peer")), true},
		{"http2 goaway", clientGoWrapped(errors.New("http2: server sent GOAWAY and closed the connection")), true},
		{"use of closed network connection", clientGoWrapped(errors.New("use of closed network connection")), true},
		// Still permanent: the body read is irrelevant when the endpoint itself is misconfigured.
		{"untrusted certificate while reading", clientGoWrapped(x509.UnknownAuthorityError{}), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isTransientCleanupError(tt.err))
			// The verdict must survive the join the group cleanup wraps everything in.
			assert.Equal(t, tt.want, isFullyTransientCleanupError(errors.Join(tt.err)))
		})
	}
}

// The per-service reads share one deadline, so a many-service suite cannot multiply the retry
// allowance by the service count and outlive the pod's grace period.
func TestRunKillHealthSharesOneRetryBudget(t *testing.T) {
	clock := &fakeRetryClock{}
	ctrl := gomock.NewController(t)
	worker := executionworkertypes.NewMockWorker(ctrl)

	items := []executionworkertypes.ListResultItem{
		{Resource: testworkflowconfig.ResourceConfig{Id: "test-exec-db-0"}, Namespace: "testkube"},
		{Resource: testworkflowconfig.ResourceConfig{Id: "test-exec-db-1"}, Namespace: "testkube"},
		{Resource: testworkflowconfig.ResourceConfig{Id: "test-exec-db-2"}, Namespace: "testkube"},
		{Resource: testworkflowconfig.ResourceConfig{Id: "test-exec-db-3"}, Namespace: "testkube"},
	}
	worker.EXPECT().List(gomock.Any(), gomock.Any()).Return(items, nil).Times(1)
	worker.EXPECT().DestroyGroup(gomock.Any(), "svc-group", gomock.Any()).Return(nil).Times(1)

	cs, reads := flakyHealthClientSet(99, serviceUnavailable(), oomKilledPod())

	var err error
	out := captureStdout(t, func() {
		err = runKill(context.Background(), clock, worker, cs, "testkube", "ref", "svc-group", nil, nil)
	})

	// The first service uses all its reads and half of the deadline. The second service gets to
	// the deadline in its last wait, so it reads 4 times. The other services read nothing.
	assert.NoError(t, err)
	assert.Equal(t, cleanupRetryCount+cleanupRetryCount-1, *reads,
		"the shared deadline must stop every service from re-arming the whole budget")
	assert.Equal(t, 1, strings.Count(out, "service health not verified (transient)"))
	assert.Equal(t, len(items)-1, strings.Count(out, "service health not verified (deadline)"))
}

// assertOOMKilled checks that the error of the step gives the code of a service killed for its memory.
func assertOOMKilled(t *testing.T, err error) {
	t.Helper()
	var unhealthy *UnhealthyServicesError
	require.ErrorAs(t, err, &unhealthy)
	assert.Equal(t, testkube.StopReasonOOMKilled, unhealthy.Reason())
}

func terminated(reason string) *corev1.ContainerStateTerminated {
	return &corev1.ContainerStateTerminated{Reason: reason}
}

func TestGetServiceHealth(t *testing.T) {
	tests := []struct {
		name   string
		status corev1.PodStatus
		want   []string
	}{
		{
			name: "a healthy pod has no issues",
			status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
				{Name: "2", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}},
			}},
		},
		{
			name: "a restart after an out-of-memory kill names each reason one time",
			status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:                 "2",
					LastTerminationState: corev1.ContainerState{Terminated: terminated("OOMKilled")},
					State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
				},
			}},
			want: []string{"OOMKilled", "CrashLoopBackOff"},
		},
		{
			name: "the same reason before and after a restart shows one time",
			status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:                 "2",
					LastTerminationState: corev1.ContainerState{Terminated: terminated("OOMKilled")},
					State:                corev1.ContainerState{Terminated: terminated("OOMKilled")},
				},
			}},
			want: []string{"OOMKilled"},
		},
		{
			name: "a failed pod without a reason gets words",
			status: corev1.PodStatus{Phase: corev1.PodFailed, ContainerStatuses: []corev1.ContainerStatus{
				{Name: "2", State: corev1.ContainerState{Terminated: terminated("Error")}},
			}},
			want: []string{"Error", "the pod failed"},
		},
		{
			name: "a container that completed is healthy",
			status: corev1.PodStatus{Phase: corev1.PodSucceeded, ContainerStatuses: []corev1.ContainerStatus{
				{Name: "2", State: corev1.ContainerState{Terminated: terminated("Completed")}},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clientSet := k8sfake.NewClientset(&corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: "svc-pod", Namespace: "ns", Labels: map[string]string{"testkube.io/resource": "exec-ref-svc-0"}},
				Status:     tt.status,
			})

			assert.Equal(t, tt.want, getServiceHealth(context.Background(), &fakeRetryClock{}, clientSet, "ref", "ns", "exec-ref-svc-0"))
		})
	}
}

func TestUnhealthyServicesError(t *testing.T) {
	type instance struct {
		name   string
		issues []string
	}
	tests := []struct {
		name       string
		instances  []instance
		want       string
		wantReason testkube.StopReason
	}{
		{
			name:       "a service killed for its memory",
			instances:  []instance{{"db", []string{"OOMKilled"}}},
			want:       `The service "db" ran out of memory.`,
			wantReason: testkube.StopReasonOOMKilled,
		},
		{
			name:       "a service killed for its memory that kept restarting",
			instances:  []instance{{"db", []string{"OOMKilled", "CrashLoopBackOff"}}},
			want:       `The service "db" ran out of memory and kept restarting.`,
			wantReason: testkube.StopReasonOOMKilled,
		},
		{
			name:       "a reason without words keeps the text of Kubernetes",
			instances:  []instance{{"api/1", []string{"Error", "the pod failed"}}, {"api/2", []string{"Evicted"}}},
			want:       `The service "api/1" stopped with an error and is not healthy: the pod failed. The service "api/2" is not healthy: Evicted.`,
			wantReason: testkube.StopReasonServiceNotReady,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := &UnhealthyServicesError{}
			for _, i := range tt.instances {
				err.add(i.name, i.issues)
			}

			assert.Equal(t, tt.want, err.Error())
			assert.Equal(t, tt.wantReason, err.Reason())
		})
	}
}

// stubAPIServer answers DeleteCollection with a per-resource status, so the cleanup error is
// produced by real client-go from a real HTTP response rather than hand-constructed.
func stubAPIServer(t *testing.T, statusByResource map[string]int, bareBody bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resource := ""
		for _, candidate := range []string{"pods", "secrets", "configmaps", "persistentvolumeclaims", "jobs"} {
			if strings.Contains(r.URL.Path, "/"+candidate) {
				resource = candidate
				break
			}
		}
		code, ok := statusByResource[resource]
		if !ok {
			code = http.StatusOK
		}
		if code == http.StatusOK {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","status":"Success","code":200}`)
			return
		}
		if bareBody {
			// What a load balancer in front of kube-apiserver sends: not a k8s Status at all.
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(code)
			fmt.Fprint(w, "<html><body>502 Bad Gateway</body></html>")
			return
		}
		reason := map[int]string{503: "ServiceUnavailable", 403: "Forbidden", 500: "InternalError", 429: "TooManyRequests"}[code]
		message := map[int]string{
			503: "the server is currently unable to handle the request",
			403: fmt.Sprintf("%s is forbidden: User \"system:serviceaccount:tk-dev:tests-job\" cannot deletecollection resource %q", resource, resource),
			500: "Internal error occurred: failed calling webhook \"validate.example.com\"",
			429: "too many requests",
		}[code]
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":%q,"reason":%q,"details":{"group":"","kind":%q},"code":%d}`, message, reason, resource, code)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func realClientSet(t *testing.T, host string) kubernetes.Interface {
	t.Helper()
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: host})
	if err != nil {
		t.Fatalf("clientset: %v", err)
	}
	return cs
}

// The group cleanup always returns an errors.Join aggregate, even when a single delete failed, so
// the classifier's tree walk is the normal path rather than an edge case. These cases drive real
// client-go against a stub API server: the errors are produced from real HTTP responses, which is
// what the mock-based tests above cannot establish.
func TestRunKillOverTheWire(t *testing.T) {
	everyKind := map[string]int{"pods": 503, "secrets": 503, "configmaps": 503, "persistentvolumeclaims": 503, "jobs": 503}

	tests := []struct {
		name         string
		statuses     map[string]int
		bareBody     bool
		wantAttempts int
		wantWarning  bool
		wantErr      bool
		wantErrParts []string
	}{
		{
			name:     "every delete returns 503: retried, downgraded, step passes",
			statuses: everyKind, wantAttempts: cleanupRetryCount, wantWarning: true,
		},
		{
			name:     "one delete returns 503: retried, downgraded, step passes",
			statuses: map[string]int{"pods": 503}, wantAttempts: cleanupRetryCount, wantWarning: true,
		},
		{
			// A load balancer in front of the API server answers with HTML, not a k8s Status. The
			// reason-based helpers cannot see it, so it is matched by status code.
			name:     "bare 502 from a load balancer: retried, downgraded, step passes",
			statuses: map[string]int{"pods": 502}, bareBody: true,
			wantAttempts: cleanupRetryCount, wantWarning: true,
		},
		{
			// The reported incident's shape: a draining Envoy sidecar answers 503 with its own
			// body rather than a k8s Status. client-go renders this as the exact message the
			// customer saw, "the server is currently unable to handle the request (delete pods)".
			name:     "bare 503 from a draining sidecar: retried, downgraded, step passes",
			statuses: map[string]int{"pods": 503}, bareBody: true,
			wantAttempts: cleanupRetryCount, wantWarning: true,
		},
		{
			name:     "403 is permanent: one attempt, step fails",
			statuses: map[string]int{"pods": 403}, wantAttempts: 1, wantErr: true,
			wantErrParts: []string{"cleaning up resources", "is forbidden"},
		},
		{
			// A failing admission webhook surfaces as a 500 and recurs on every run.
			name:     "500 from a webhook is permanent: one attempt, step fails",
			statuses: map[string]int{"pods": 500}, wantAttempts: 1, wantErr: true,
			wantErrParts: []string{"cleaning up resources", "failed calling webhook"},
		},
		{
			// The decisive case: the transient branch earns the retries, but the permanent branch
			// still fails the step. Downgrading here would report a missing RBAC rule only on the
			// runs where no blip happened to co-occur with it.
			name:         "mixed 503 and 403: retried, still fails, both causes reported",
			statuses:     map[string]int{"pods": 503, "secrets": 403},
			wantAttempts: cleanupRetryCount, wantErr: true,
			wantErrParts: []string{"the server is currently unable to handle the request", "secrets is forbidden"},
		},
		{
			name:     "everything deletes: one attempt, step passes",
			statuses: map[string]int{}, wantAttempts: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := &fakeRetryClock{}
			srv := stubAPIServer(t, tt.statuses, tt.bareBody)
			cs := realClientSet(t, srv.URL)

			ctrl := gomock.NewController(t)
			worker := executionworkertypes.NewMockWorker(ctrl)
			worker.EXPECT().List(gomock.Any(), gomock.Any()).Return(oneService(), nil).Times(1)

			attempts := 0
			worker.EXPECT().DestroyGroup(gomock.Any(), "svc-group", gomock.Any()).
				DoAndReturn(func(c context.Context, groupID string, _ executionworkertypes.DestroyOptions) error {
					attempts++
					return controller.CleanupGroup(c, cs, "tk-dev", groupID)
				}).AnyTimes()

			var err error
			out := captureStdout(t, func() {
				err = runKill(context.Background(), clock, worker, healthyClientSet(), "tk-dev", "ref", "svc-group", nil, nil)
			})

			assert.Equal(t, tt.wantAttempts, attempts, "attempts")
			assert.Equal(t, tt.wantWarning, strings.Contains(out, "warning: cleaning up resources"), "warning emitted")
			if tt.wantErr {
				require.Error(t, err)
				for _, part := range tt.wantErrParts {
					assert.Contains(t, err.Error(), part)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// Once the sidecar is gone there is nothing to answer at all, so the delete never reaches the API
// server. That is still the test's result rather than its verdict.
func TestRunKillWhenTheSidecarIsGone(t *testing.T) {
	clock := &fakeRetryClock{}

	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()
	cs := realClientSet(t, url)

	ctrl := gomock.NewController(t)
	worker := executionworkertypes.NewMockWorker(ctrl)
	worker.EXPECT().List(gomock.Any(), gomock.Any()).Return(oneService(), nil).Times(1)

	attempts := 0
	worker.EXPECT().DestroyGroup(gomock.Any(), "svc-group", gomock.Any()).
		DoAndReturn(func(c context.Context, groupID string, _ executionworkertypes.DestroyOptions) error {
			attempts++
			return controller.CleanupGroup(c, cs, "tk-dev", groupID)
		}).AnyTimes()

	var err error
	out := captureStdout(t, func() {
		err = runKill(context.Background(), clock, worker, healthyClientSet(), "tk-dev", "ref", "svc-group", nil, nil)
	})

	assert.NoError(t, err)
	assert.Equal(t, cleanupRetryCount, attempts)
	assert.Contains(t, out, "warning: cleaning up resources")
	assert.Contains(t, out, "connection refused")
}
