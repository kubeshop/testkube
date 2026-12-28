package runner

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/controlplaneclient"
)

type failingExecutionLogsWriter struct {
	enabled    bool
	saveErr    error
	saved      bool
	saveCalled bool
}

func (w *failingExecutionLogsWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

func (w *failingExecutionLogsWriter) WriteStart(string) error {
	return nil
}

func (w *failingExecutionLogsWriter) Save(context.Context) error {
	w.saveCalled = true
	if w.saveErr != nil {
		return w.saveErr
	}
	w.saved = true
	return nil
}

func (w *failingExecutionLogsWriter) Saved() bool {
	return w.saved
}

func (w *failingExecutionLogsWriter) Enabled() bool {
	return w.enabled
}

func (w *failingExecutionLogsWriter) Cleanup() {}

func (w *failingExecutionLogsWriter) Reset() error {
	w.saved = false
	return nil
}

func TestExecutionSaverEnd_SkipsLogSaveWhenArchiveIsNotRequired(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := controlplaneclient.NewMockClient(ctrl)
	logs := &failingExecutionLogsWriter{}
	saver, err := NewExecutionSaver(context.Background(), client, "execution-id", "org-id", "env-id", "runner-id", logs)
	require.NoError(t, err)

	status := testkube.PASSED_TestWorkflowStatus
	result := testkube.TestWorkflowResult{Status: &status}

	client.EXPECT().
		FinishExecutionResult(gomock.Any(), "env-id", "execution-id", gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, got *testkube.TestWorkflowResult) error {
			require.Same(t, &status, got.Status)
			return nil
		})

	err = saver.End(context.Background(), result)
	require.NoError(t, err)
	require.False(t, logs.saveCalled)
}

func TestExecutionSaverEnd_LogSaveFailureBlocksFinalizationWhenArchiveIsRequired(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := controlplaneclient.NewMockClient(ctrl)
	logs := &failingExecutionLogsWriter{enabled: true, saveErr: errors.New("object storage unavailable")}
	saver, err := NewExecutionSaver(context.Background(), client, "execution-id", "org-id", "env-id", "runner-id", logs)
	require.NoError(t, err)

	status := testkube.PASSED_TestWorkflowStatus
	result := testkube.TestWorkflowResult{Status: &status}

	err = saver.End(context.Background(), result)
	require.ErrorContains(t, err, "object storage unavailable")
	require.True(t, logs.saveCalled)
}

func TestExecutionSaverEnd_OutputSaveFailureBlocksFinalization(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := controlplaneclient.NewMockClient(ctrl)
	logs := &failingExecutionLogsWriter{}
	saver, err := NewExecutionSaver(context.Background(), client, "execution-id", "org-id", "env-id", "runner-id", logs)
	require.NoError(t, err)

	saver.AppendOutput(testkube.TestWorkflowOutput{Name: "artifact"})
	status := testkube.PASSED_TestWorkflowStatus
	result := testkube.TestWorkflowResult{Status: &status}

	client.EXPECT().
		UpdateExecutionOutput(gomock.Any(), "env-id", "execution-id", []testkube.TestWorkflowOutput{{Name: "artifact"}}).
		Return(errors.New("database unavailable"))

	err = saver.End(context.Background(), result)
	require.ErrorContains(t, err, "database unavailable")
}

func TestExecutionSaverEnd_SavesOutputAppendedDuringSave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := controlplaneclient.NewMockClient(gomock.NewController(t))
		saver, err := NewExecutionSaver(t.Context(), client, "execution-id", "org-id", "env-id", "runner-id", &failingExecutionLogsWriter{})
		require.NoError(t, err)
		synctest.Wait() // the saver waits for updates

		first := testkube.TestWorkflowOutput{Name: "first"}
		second := testkube.TestWorkflowOutput{Name: "second"}
		release := make(chan struct{})
		gomock.InOrder(
			client.EXPECT().UpdateExecutionResult(gomock.Any(), "env-id", "execution-id", gomock.Any()).Return(nil),
			client.EXPECT().UpdateExecutionOutput(gomock.Any(), "env-id", "execution-id", []testkube.TestWorkflowOutput{first}).
				DoAndReturn(func(context.Context, string, string, []testkube.TestWorkflowOutput) error {
					<-release
					return nil
				}),
			client.EXPECT().UpdateExecutionOutput(gomock.Any(), "env-id", "execution-id", []testkube.TestWorkflowOutput{first, second}).Return(nil),
			client.EXPECT().FinishExecutionResult(gomock.Any(), "env-id", "execution-id", gomock.Any()).Return(nil),
		)

		saver.AppendOutput(first)
		saver.UpdateResult(testkube.TestWorkflowResult{})
		synctest.Wait() // the save of the first output is running
		saver.AppendOutput(second)
		close(release)
		synctest.Wait() // the save of the first output is done

		require.NoError(t, saver.End(t.Context(), testkube.TestWorkflowResult{}))
	})
}

func TestExecutionSaverEnd_SavesOutputOfCanceledSave(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := controlplaneclient.NewMockClient(gomock.NewController(t))
		saver, err := NewExecutionSaver(t.Context(), client, "execution-id", "org-id", "env-id", "runner-id", &failingExecutionLogsWriter{})
		require.NoError(t, err)
		synctest.Wait() // the saver waits for updates

		output := testkube.TestWorkflowOutput{Name: "artifact"}
		gomock.InOrder(
			client.EXPECT().UpdateExecutionResult(gomock.Any(), "env-id", "execution-id", gomock.Any()).Return(nil),
			client.EXPECT().UpdateExecutionOutput(gomock.Any(), "env-id", "execution-id", []testkube.TestWorkflowOutput{output}).
				DoAndReturn(func(ctx context.Context, _, _ string, _ []testkube.TestWorkflowOutput) error {
					<-ctx.Done()
					return ctx.Err()
				}),
			client.EXPECT().UpdateExecutionOutput(gomock.Any(), "env-id", "execution-id", []testkube.TestWorkflowOutput{output}).Return(nil),
			client.EXPECT().FinishExecutionResult(gomock.Any(), "env-id", "execution-id", gomock.Any()).Return(nil),
		)

		saver.AppendOutput(output)
		saver.UpdateResult(testkube.TestWorkflowResult{})
		synctest.Wait() // the save is running, and End cancels it

		require.NoError(t, saver.End(t.Context(), testkube.TestWorkflowResult{}))
	})
}
