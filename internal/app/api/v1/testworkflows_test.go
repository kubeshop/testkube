package v1

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/yaml"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/app/api/metrics"
	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/newclients/testworkflowclient"
	repoConfig "github.com/kubeshop/testkube/pkg/repository/config"
	"github.com/kubeshop/testkube/pkg/secretmanager"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowexecutor"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowresolver"
)

func TestCreateTestWorkflowHandlerExecutionNamespace(t *testing.T) {
	tests := []struct {
		name          string
		namespace     string
		credential    bool
		wantStatus    int
		wantSecretsIn string
	}{
		{
			name:       "a template namespace with a credential is refused",
			namespace:  "{{ config.namespace }}",
			credential: true,
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "a template namespace without a credential passes",
			namespace:  "{{ config.namespace }}",
			wantStatus: http.StatusOK,
		},
		{
			name:          "a static namespace with a credential stores the secret there",
			namespace:     "ephemeral-test",
			credential:    true,
			wantStatus:    http.StatusOK,
			wantSecretsIn: "ephemeral-test",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			client := testworkflowclient.NewMockTestWorkflowClient(ctrl)
			configMap := repoConfig.NewMockRepository(ctrl)
			clientSet := fake.NewSimpleClientset()

			if tt.wantStatus == http.StatusOK {
				client.EXPECT().Create(gomock.Any(), "test-env", gomock.Any()).Return(nil)
				client.EXPECT().GetKubernetesObjectUID(gomock.Any(), "test-env", "wf").Return(types.UID(""), nil).AnyTimes()
				configMap.EXPECT().GetTelemetryEnabled(gomock.Any()).Return(false, nil)
			}

			testAPI := &TestkubeAPI{
				TestWorkflowsClient: client,
				SecretManager:       secretmanager.New(clientSet, testkube.SecretConfig{AutoCreate: true}),
				ConfigMap:           configMap,
				Namespace:           "testkube",
				Metrics:             metrics.NewMetrics(),
				Log:                 log.DefaultLogger,
				proContext:          &config.ProContext{EnvID: "test-env"},
			}
			app := fiber.New()
			app.Post("/test-workflows", testAPI.CreateTestWorkflowHandler())

			wf := testworkflowsv1.TestWorkflow{
				TypeMeta:   metav1.TypeMeta{Kind: "TestWorkflow", APIVersion: testworkflowsv1.GroupVersion.String()},
				ObjectMeta: metav1.ObjectMeta{Name: "wf"},
				Spec: testworkflowsv1.TestWorkflowSpec{
					TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
						Job:     &testworkflowsv1.JobConfig{Namespace: tt.namespace},
						Content: &testworkflowsv1.Content{Git: &testworkflowsv1.ContentGit{Uri: "https://example.com/repo.git"}},
					},
				},
			}
			if tt.credential {
				wf.Spec.Content.Git.TokenFrom = &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: testworkflowresolver.ComputedKeyword},
					Key:                  "some-token",
				}}
			}
			body, err := yaml.Marshal(wf)
			require.NoError(t, err)

			req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/test-workflows", bytes.NewReader(body))
			req.Header.Set("Content-Type", mediaTypeYAML)
			resp, err := app.Test(req)
			require.NoError(t, err)
			respBody, _ := io.ReadAll(resp.Body)

			assert.Equal(t, tt.wantStatus, resp.StatusCode, string(respBody))
			if tt.wantStatus == http.StatusBadRequest {
				assert.Contains(t, string(respBody), "only at execution time")
			}
			secrets, err := clientSet.Tracker().List(corev1.SchemeGroupVersion.WithResource("secrets"), corev1.SchemeGroupVersion.WithKind("Secret"), "")
			require.NoError(t, err)
			items := secrets.(*corev1.SecretList).Items
			if tt.wantSecretsIn == "" {
				assert.Empty(t, items)
			} else {
				require.Len(t, items, 1)
				assert.Equal(t, tt.wantSecretsIn, items[0].Namespace)
			}
		})
	}
}

func TestExecuteTestWorkflowHandlerExecutionName(t *testing.T) {
	executor := testworkflowexecutor.NewMockTestWorkflowExecutor(gomock.NewController(t))
	var scheduled *cloud.ScheduleRequest
	executor.EXPECT().Execute(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, request *cloud.ScheduleRequest) ([]testkube.TestWorkflowExecution, error) {
			scheduled = request
			return []testkube.TestWorkflowExecution{{Name: "release-42"}}, nil
		})
	api := TestkubeAPI{Log: log.DefaultLogger, testWorkflowExecutor: executor}
	app := fiber.New()
	app.Post("/executions", api.ExecuteTestWorkflowHandler())
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/executions?selector=env%3Dprod",
		bytes.NewBufferString(`{"name":"release-42"}`))
	req.Header.Set("Content-Type", fiber.MIMEApplicationJSON)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Len(t, scheduled.Executions, 1)
	assert.Equal(t, "release-42", scheduled.Executions[0].ExecutionName)
}
