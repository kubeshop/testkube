package credentials

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kubeshop/testkube/pkg/controlplaneclient"
	"github.com/kubeshop/testkube/pkg/expressions"
)

type fakeIdentityTokenRepository struct {
	tokens    map[string]string
	err       error
	audiences []string
}

func (f *fakeIdentityTokenRepository) Get(_ context.Context, audience string) (string, error) {
	f.audiences = append(f.audiences, audience)
	if f.err != nil {
		return "", f.err
	}
	return f.tokens[audience], nil
}

func TestIdentityTokenMachine(t *testing.T) {
	tests := []struct {
		name          string
		template      string
		err           error
		want          string
		wantErr       string
		wantAudiences []string
	}{
		{
			name:          "returns the token for the audience",
			template:      `{{ identity_token("sts.amazonaws.com") }}`,
			want:          "aws-token",
			wantAudiences: []string{"sts.amazonaws.com"},
		},
		{
			name:     "requires one argument",
			template: `{{ identity_token() }}`,
			wantErr:  "expects 1 argument, 0 provided",
		},
		{
			name:     "requires a string audience",
			template: `{{ identity_token(5) }}`,
			wantErr:  "expects the audience to be a string",
		},
		{
			name:     "requires a non-empty audience",
			template: `{{ identity_token("") }}`,
			wantErr:  "expects a non-empty audience",
		},
		{
			name:          "returns the Control Plane error",
			template:      `{{ identity_token("sts.amazonaws.com") }}`,
			err:           errors.New("not supported"),
			wantErr:       "not supported",
			wantAudiences: []string{"sts.amazonaws.com"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repository := &fakeIdentityTokenRepository{
				tokens: map[string]string{"sts.amazonaws.com": "aws-token"},
				err:    tt.err,
			}
			var observed []string
			machine := NewIdentityTokenMachine(context.Background(), repository, func(_ string, token string) {
				observed = append(observed, token)
			})

			got, err := expressions.EvalTemplate(tt.template, machine)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Empty(t, observed)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.want, got)
				assert.Equal(t, []string{tt.want}, observed)
			}
			assert.Equal(t, tt.wantAudiences, repository.audiences)
		})
	}
}

// A Control Plane that accepts the request and never answers must not hold the step: the environment is
// resolved before the step's timeout starts, so the repository deadline and the execution context are the
// only things that can end the call.
func TestIdentityTokenRepository_UnresponsiveControlPlane(t *testing.T) {
	const timeout = 50 * time.Millisecond

	tests := []struct {
		name    string
		ctx     func(t *testing.T) context.Context
		wantErr error
	}{
		{
			name:    "fails after the deadline",
			ctx:     func(*testing.T) context.Context { return context.Background() },
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "fails when the execution is cancelled",
			ctx: func(t *testing.T) context.Context {
				ctx, cancel := context.WithCancel(context.Background())
				t.Cleanup(cancel)
				time.AfterFunc(timeout/5, cancel)
				return ctx
			},
			wantErr: context.Canceled,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			client := controlplaneclient.NewMockClient(ctrl)
			// Like a gRPC call to a handler that never replies, it returns only once the context ends.
			client.EXPECT().
				GetIdentityToken(gomock.Any(), "env-id", "exec-id", "sts.amazonaws.com").
				DoAndReturn(func(ctx context.Context, _, _, _ string) (string, error) {
					<-ctx.Done()
					return "", ctx.Err()
				})

			repository := &identityTokenRepository{
				getClient:     func() controlplaneclient.Client { return client },
				environmentId: "env-id",
				executionId:   "exec-id",
				timeout:       timeout,
			}
			machine := NewIdentityTokenMachine(tt.ctx(t), repository)

			type result struct {
				err     error
				elapsed time.Duration
			}
			done := make(chan result, 1)
			go func() {
				start := time.Now()
				_, err := expressions.EvalTemplate(`{{ identity_token("sts.amazonaws.com") }}`, machine)
				done <- result{err: err, elapsed: time.Since(start)}
			}()

			select {
			case r := <-done:
				require.Error(t, r.err)
				assert.ErrorIs(t, r.err, tt.wantErr)
				assert.Less(t, r.elapsed, 10*timeout)
			case <-time.After(5 * time.Second):
				t.Fatal("identity_token() is still waiting for the Control Plane")
			}
		})
	}
}

func TestNewIdentityTokenRepository_DefaultTimeout(t *testing.T) {
	repository := NewIdentityTokenRepository(nil, "env-id", "exec-id").(*identityTokenRepository)
	assert.Equal(t, IdentityTokenTimeout, repository.timeout)
}
