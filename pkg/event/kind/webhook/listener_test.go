package webhook

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	executorv1 "github.com/kubeshop/testkube/api/executor/v1"
	v1 "github.com/kubeshop/testkube/internal/app/api/metrics"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	cloudwebhook "github.com/kubeshop/testkube/pkg/cloud/data/webhook"
	"github.com/kubeshop/testkube/pkg/repository/testworkflow"
	"github.com/kubeshop/testkube/pkg/secret"
)

const executionID = "id-1"

var testEventTypes = []testkube.EventType{testkube.EventType("")}

func TestWebhookListener_Notify(t *testing.T) {
	t.Run("send event success response", func(t *testing.T) {
		// given
		testHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var event testkube.Event
			err := json.NewDecoder(r.Body).Decode(&event)
			// then
			assert.NoError(t, err)
			assert.Equal(t, executionID, event.TestWorkflowExecution.Id)
		})

		svr := httptest.NewServer(testHandler)
		defer svr.Close()

		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()
		mockWebhookRepository := cloudwebhook.NewMockWebhookRepository(mockCtrl)
		mockWebhookRepository.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", "", http.StatusOK).AnyTimes()
		l := NewWebhookListener("l1", svr.URL, "", testEventTypes, "", "", nil, false, nil, nil, listenerWithMetrics(v1.NewMetrics()), listenerWithWebhookResultsRepository(mockWebhookRepository))

		// when
		r := l.Notify(testkube.Event{
			Type_:                 testkube.EventStartTestWorkflow,
			TestWorkflowExecution: exampleExecution(),
		})

		assert.Equal(t, "", r.Error())

	})

	t.Run("send event failed response", func(t *testing.T) {
		// given
		testHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		})

		svr := httptest.NewServer(testHandler)
		defer svr.Close()

		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()
		mockWebhookRepository := cloudwebhook.NewMockWebhookRepository(mockCtrl)
		mockWebhookRepository.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", gomock.Any(), http.StatusBadGateway).AnyTimes()
		l := NewWebhookListener("l1", svr.URL, "", testEventTypes, "", "", nil, false, nil, nil, listenerWithMetrics(v1.NewMetrics()), listenerWithWebhookResultsRepository(mockWebhookRepository))
		l.sendRetryBaseDelay = time.Millisecond

		// when
		r := l.Notify(testkube.Event{
			Type_:                 testkube.EventStartTestWorkflow,
			TestWorkflowExecution: exampleExecution(),
		})

		// then
		assert.NotEqual(t, "", r.Error())

	})

	t.Run("send event bad uri", func(t *testing.T) {
		// given

		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()
		mockWebhookRepository := cloudwebhook.NewMockWebhookRepository(mockCtrl)
		mockWebhookRepository.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", gomock.Any(), 0).AnyTimes()
		s := NewWebhookListener("l1", "http://baduri.badbadbad", "", testEventTypes, "", "", nil, false, nil, nil, listenerWithMetrics(v1.NewMetrics()), listenerWithWebhookResultsRepository(mockWebhookRepository))
		s.sendRetryBaseDelay = time.Millisecond

		// when
		r := s.Notify(testkube.Event{
			Type_:                 testkube.EventStartTestWorkflow,
			TestWorkflowExecution: exampleExecution(),
		})

		// then
		assert.NotEqual(t, "", r.Error())
	})

	t.Run("send event success response using payload field", func(t *testing.T) {
		// given
		testHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body := bytes.NewBuffer([]byte{})
			err := json.NewEncoder(body).Encode(testkube.Event{
				Type_:                 testkube.EventStartTestWorkflow,
				TestWorkflowExecution: exampleExecution(),
			})
			assert.NoError(t, err)

			data := make(map[string]string, 0)
			err = json.NewDecoder(r.Body).Decode(&data)
			// then
			assert.NoError(t, err)
			assert.Equal(t, body.String(), data["field"])
		})

		svr := httptest.NewServer(testHandler)
		defer svr.Close()

		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()
		mockWebhookRepository := cloudwebhook.NewMockWebhookRepository(mockCtrl)
		mockWebhookRepository.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", "", http.StatusOK).AnyTimes()
		l := NewWebhookListener("l1", svr.URL, "", testEventTypes, "field", "", nil, false, nil, nil, listenerWithMetrics(v1.NewMetrics()), listenerWithWebhookResultsRepository(mockWebhookRepository))

		// when
		r := l.Notify(testkube.Event{
			Type_:                 testkube.EventStartTestWorkflow,
			TestWorkflowExecution: exampleExecution(),
		})

		assert.Equal(t, "", r.Error())

	})

	t.Run("send event success response using payload template", func(t *testing.T) {
		// given
		testHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)

			// then
			assert.Equal(t, "{\"id\": \"12345\"}", string(body))
		})

		svr := httptest.NewServer(testHandler)
		defer svr.Close()

		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()
		mockWebhookRepository := cloudwebhook.NewMockWebhookRepository(mockCtrl)
		mockWebhookRepository.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", "", http.StatusOK).AnyTimes()
		l := NewWebhookListener("l1", svr.URL, "", testEventTypes, "", "{\"id\": \"{{ .Id }}\"}",
			map[string]string{"Content-Type": "application/json"}, false, nil, nil, listenerWithMetrics(v1.NewMetrics()), listenerWithWebhookResultsRepository(mockWebhookRepository))

		// when
		r := l.Notify(testkube.Event{
			Id:                    "12345",
			Type_:                 testkube.EventStartTestWorkflow,
			TestWorkflowExecution: exampleExecution(),
		})

		assert.Equal(t, "", r.Error())

	})

	t.Run("send event disabled webhook", func(t *testing.T) {
		// given

		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()
		mockWebhookRepository := cloudwebhook.NewMockWebhookRepository(mockCtrl)
		mockWebhookRepository.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", "", 0).AnyTimes()
		s := NewWebhookListener("l1", "http://baduri.badbadbad", "", testEventTypes, "", "", nil, true, nil, nil, listenerWithMetrics(v1.NewMetrics()), listenerWithWebhookResultsRepository(mockWebhookRepository))

		// when
		match := s.Match(testkube.Event{
			Type_:                 testkube.EventStartTestWorkflow,
			TestWorkflowExecution: exampleExecution(),
		})

		// then
		assert.False(t, match)
	})

	t.Run("become event - state did not change - webhook should not execute", func(t *testing.T) {
		// given
		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()

		// Mock repository to return previous status as PASSED
		mockTestWorkflowRepo := testworkflow.NewMockRepository(mockCtrl)
		mockTestWorkflowRepo.EXPECT().
			GetPreviousFinishedState(gomock.Any(), "test-workflow", gomock.Any(), testworkflow.GetPreviousFinishedStateOptions{SkipSilentWebhookExecutions: true}).
			Return(testkube.PASSED_TestWorkflowStatus, nil).
			Times(1)

		// Mock webhook repository - should NOT be called since webhook won't execute
		mockWebhookRepository := cloudwebhook.NewMockWebhookRepository(mockCtrl)
		// No expectation set - if it's called, the test will fail

		// Create a webhook that will never be called
		callCount := 0
		testHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			callCount++
			w.WriteHeader(http.StatusOK)
		})
		svr := httptest.NewServer(testHandler)
		defer svr.Close()

		// Setup listener with become event
		becomeUpEvent := testkube.BECOME_TESTWORKFLOW_UP_EventType
		l := NewWebhookListener("l1", svr.URL, "", []testkube.EventType{becomeUpEvent}, "", "", nil, false, nil, nil,
			listenerWithMetrics(v1.NewMetrics()),
			listenerWithWebhookResultsRepository(mockWebhookRepository),
			listenerWithTestWorkflowResultsRepository(mockTestWorkflowRepo))

		// Current execution is PASSED, previous was also PASSED
		currentStatus := testkube.PASSED_TestWorkflowStatus
		execution := exampleFinishedExecution(currentStatus)

		// when - notify with become-testworkflow-up event
		result := l.Notify(testkube.Event{
			Type_:                 &becomeUpEvent,
			TestWorkflowExecution: execution,
		})

		// then
		// Webhook should return success but NOT execute the HTTP call
		assert.Equal(t, "", result.Error(), "Expected no error")
		assert.Equal(t, "webhook is set to become state only; state has not become", result.Result, "Expected skip message")
		assert.Equal(t, 0, callCount, "Webhook HTTP handler should not have been called")
	})

	t.Run("become event - state changed from failed to passed - webhook should execute", func(t *testing.T) {
		// given
		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()

		// Mock repository to return previous status as FAILED
		mockTestWorkflowRepo := testworkflow.NewMockRepository(mockCtrl)
		mockTestWorkflowRepo.EXPECT().
			GetPreviousFinishedState(gomock.Any(), "test-workflow", gomock.Any(), testworkflow.GetPreviousFinishedStateOptions{SkipSilentWebhookExecutions: true}).
			Return(testkube.FAILED_TestWorkflowStatus, nil).
			Times(1)

		// Mock webhook repository - expecting HTTP 200 since webhook should execute
		mockWebhookRepository := cloudwebhook.NewMockWebhookRepository(mockCtrl)
		mockWebhookRepository.EXPECT().
			CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", "", http.StatusOK).
			Times(1)

		// Create webhook endpoint
		callCount := 0
		testHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			callCount++
			w.WriteHeader(http.StatusOK)
		})
		svr := httptest.NewServer(testHandler)
		defer svr.Close()

		// Setup listener with become event
		becomeUpEvent := testkube.BECOME_TESTWORKFLOW_UP_EventType
		l := NewWebhookListener("l1", svr.URL, "", []testkube.EventType{becomeUpEvent}, "", "", nil, false, nil, nil,
			listenerWithMetrics(v1.NewMetrics()),
			listenerWithWebhookResultsRepository(mockWebhookRepository),
			listenerWithTestWorkflowResultsRepository(mockTestWorkflowRepo))

		// Current execution is PASSED, previous was FAILED
		currentStatus := testkube.PASSED_TestWorkflowStatus
		execution := exampleFinishedExecution(currentStatus)

		// when - notify with become-testworkflow-up event
		result := l.Notify(testkube.Event{
			Type_:                 &becomeUpEvent,
			TestWorkflowExecution: execution,
		})

		// then
		// Webhook SHOULD execute the HTTP call
		assert.Equal(t, "", result.Error(), "Expected no error")
		assert.Equal(t, 1, callCount, "Webhook HTTP handler should have been called exactly once")
	})
}

func exampleExecution() *testkube.TestWorkflowExecution {
	execution := testkube.NewQueuedExecution()
	execution.Id = executionID
	return execution
}

func exampleFinishedExecution(status testkube.TestWorkflowStatus) *testkube.TestWorkflowExecution {
	execution := testkube.NewQueuedExecution()
	execution.Id = executionID
	execution.Workflow = &testkube.TestWorkflow{Name: "test-workflow"}
	execution.Result = &testkube.TestWorkflowResult{
		Status: &status,
	}
	return execution
}

// A cache serving the wrong value fails silently here, since the webhook still delivers, so the
// value is asserted on the real path rather than on the cache in isolation.
func TestWebhookListener_Notify_SecretConfig(t *testing.T) {
	const (
		namespace   = "testkube"
		secretName  = "webhook-token"
		secretKey   = "token"
		secretValue = "s3cr3t-value"
	)

	tests := map[string]struct {
		ttl time.Duration
		// wantSecretGets is how often the Kubernetes API is read across two notifications.
		// A notification reads the secret once for all of its templated fields.
		wantSecretGets int32
	}{
		"a cache resolves the secret once for repeated notifications": {
			ttl:            30 * time.Second,
			wantSecretGets: 1,
		},
		"a disabled cache resolves the secret once for each notification": {
			ttl:            0,
			wantSecretGets: 2,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var delivered atomic.Value
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				delivered.Store(string(body))
			}))
			defer server.Close()

			var secretGets atomic.Int32
			clientset := fake.NewClientset(&corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: secretName},
				Data:       map[string][]byte{secretKey: []byte(secretValue)},
			})
			clientset.PrependReactor("get", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
				secretGets.Add(1)
				return false, nil, nil
			})

			mockCtrl := gomock.NewController(t)
			defer mockCtrl.Finish()
			mockWebhookRepository := cloudwebhook.NewMockWebhookRepository(mockCtrl)
			mockWebhookRepository.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", gomock.Any(), gomock.Any()).AnyTimes()

			secretClient := secret.NewCachedGetter(secret.NewClientFor(clientset, namespace), namespace, tt.ttl)
			listener := NewWebhookListener("l1", server.URL, "", testEventTypes, "", "{{ .Config.token }}", map[string]string{"X-Token": "{{ .Config.token }}"}, false,
				map[string]executorv1.WebhookConfigValue{
					secretKey: {Secret: &executorv1.SecretRef{Name: secretName, Key: secretKey}},
				},
				nil,
				listenerWithMetrics(v1.NewMetrics()),
				listenerWithWebhookResultsRepository(mockWebhookRepository),
				listenerWithSecretClient(secretClient))

			for range 2 {
				result := listener.Notify(testkube.Event{
					Type_:                 testkube.EventStartTestWorkflow,
					TestWorkflowExecution: exampleExecution(),
				})
				require.Equal(t, "", result.Error())
				assert.Equal(t, secretValue, delivered.Load(), "the webhook must receive the secret value")
			}

			assert.Equal(t, tt.wantSecretGets, secretGets.Load())
		})
	}
}
