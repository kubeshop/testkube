package runner

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/registry"
)

// Requirement: a start sent again for an execution that runs here is told apart from a new one.
func TestRunnerExists(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		want    bool
		wantErr bool
	}{
		{name: "running here", want: true},
		{name: "unknown here", err: registry.ErrResourceNotFound},
		{name: "cannot tell", err: errors.New("kubernetes unavailable"), wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			worker := executionworkertypes.NewMockWorker(gomock.NewController(t))
			var res *executionworkertypes.SummaryResult
			if c.err == nil {
				res = &executionworkertypes.SummaryResult{}
			}
			worker.EXPECT().Summary(gomock.Any(), "exec-1", gomock.Any()).Return(res, c.err)

			exists, err := (&runner{worker: worker}).Exists(context.Background(), "exec-1")
			if c.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, exists)
		})
	}
}
