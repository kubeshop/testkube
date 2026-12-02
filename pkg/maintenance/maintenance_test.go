package maintenance

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/kubeshop/testkube/pkg/cloud"
)

func TestParse(t *testing.T) {
	cases := []struct {
		in      string
		want    Mode
		wantErr bool
	}{
		{in: "", want: None},
		{in: "none", want: None},
		{in: "drain", want: Drain},
		{in: " Drain ", want: Drain},
		{in: "read-only", want: ReadOnly},
		{in: "readonly", want: ReadOnly},
		{in: "read_only", want: ReadOnly},
		{in: "off", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			got, err := Parse(c.in)
			if c.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
			roundTrip, err := Parse(got.String())
			require.NoError(t, err)
			assert.Equal(t, got, roundTrip)
		})
	}
}

func TestModePermissions(t *testing.T) {
	cases := []struct {
		mode     Mode
		newWork  bool
		writes   bool
		protoVal cloud.MaintenanceMode
	}{
		{mode: None, newWork: true, writes: true, protoVal: cloud.MaintenanceMode_MAINTENANCE_MODE_NONE},
		{mode: Drain, newWork: false, writes: true, protoVal: cloud.MaintenanceMode_MAINTENANCE_MODE_DRAIN},
		{mode: ReadOnly, newWork: false, writes: false, protoVal: cloud.MaintenanceMode_MAINTENANCE_MODE_READ_ONLY},
	}
	for _, c := range cases {
		t.Run(c.mode.String(), func(t *testing.T) {
			assert.Equal(t, c.newWork, c.mode.AllowsNewWork())
			assert.Equal(t, c.writes, c.mode.AllowsWrites())
			assert.Equal(t, c.protoVal, c.mode.ToProto())
			assert.Equal(t, c.mode, FromProto(c.protoVal))
			assert.Equal(t, c.newWork, CheckNewWork(Static(c.mode)) == nil)
		})
	}
}

func TestFromProtoUnknownIsReadOnly(t *testing.T) {
	assert.Equal(t, ReadOnly, FromProto(cloud.MaintenanceMode(42)))
}

func TestMax(t *testing.T) {
	assert.Equal(t, None, Max())
	assert.Equal(t, Drain, Max(None, Drain))
	assert.Equal(t, ReadOnly, Max(ReadOnly, Drain))
}

func TestNilState(t *testing.T) {
	assert.True(t, AllowsNewWork(nil))
	assert.True(t, AllowsWrites(nil))
	assert.NoError(t, CheckNewWork(nil))
}

func TestCheckNewWorkWrapsErrMaintenance(t *testing.T) {
	err := CheckNewWork(Static(Drain))
	assert.ErrorIs(t, err, ErrMaintenance)
}

type fakeSource struct {
	controlPlane, runner Mode
	err                  error
}

func (f *fakeSource) Modes(context.Context) (Mode, Mode, error) {
	return f.controlPlane, f.runner, f.err
}

func TestWatcherRefresh(t *testing.T) {
	source := &fakeSource{}
	w := NewWatcher(source, Drain, time.Hour, zap.NewNop().Sugar())
	assert.Equal(t, Drain, w.Mode(), "starts in the initial mode")

	require.NoError(t, w.Refresh(context.Background()))
	assert.Equal(t, None, w.Mode())

	source.runner = Drain
	require.NoError(t, w.Refresh(context.Background()))
	assert.Equal(t, Drain, w.Mode(), "the runner mode applies")

	source.controlPlane = ReadOnly
	require.NoError(t, w.Refresh(context.Background()))
	assert.Equal(t, ReadOnly, w.Mode(), "the stricter mode wins")

	source.err = errors.New("unavailable")
	source.controlPlane, source.runner = None, None
	assert.Error(t, w.Refresh(context.Background()))
	assert.Equal(t, ReadOnly, w.Mode(), "a failed refresh keeps the last known mode")
}

func TestWatcherRunStopsWithContext(t *testing.T) {
	source := &fakeSource{runner: Drain}
	w := NewWatcher(source, None, time.Millisecond, zap.NewNop().Sugar())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- w.Run(ctx) }()
	assert.Eventually(t, func() bool { return w.Mode() == Drain }, time.Second, time.Millisecond)
	cancel()
	assert.NoError(t, <-done)
}

// Requirement: MAINTENANCE_POLL_INTERVAL=0s or a negative value must not crash the agent; the
// watcher runs on the default interval instead.
func TestWatcherRunWithNonPositiveInterval(t *testing.T) {
	for _, interval := range []time.Duration{0, -time.Second} {
		t.Run(interval.String(), func(t *testing.T) {
			w := NewWatcher(&fakeSource{}, None, interval, zap.NewNop().Sugar())
			assert.Equal(t, DefaultPollInterval, w.interval)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error)
			go func() { done <- w.Run(ctx) }()
			cancel()
			assert.NoError(t, <-done)
		})
	}
}

type fakeProContextGetter struct {
	res *cloud.ProContextResponse
	md  metadata.MD
}

func (f *fakeProContextGetter) GetProContext(ctx context.Context, _ *emptypb.Empty, _ ...grpc.CallOption) (*cloud.ProContextResponse, error) {
	f.md, _ = metadata.FromOutgoingContext(ctx)
	return f.res, nil
}

func TestProContextSource(t *testing.T) {
	getter := &fakeProContextGetter{res: &cloud.ProContextResponse{
		MaintenanceMode: cloud.MaintenanceMode_MAINTENANCE_MODE_DRAIN,
		Agent:           &cloud.ProContextAgent{MaintenanceMode: cloud.MaintenanceMode_MAINTENANCE_MODE_READ_ONLY},
	}}
	source := NewProContextSource(getter, metadata.Pairs("api-key", "key"))

	controlPlane, runner, err := source.Modes(context.Background())
	require.NoError(t, err)
	assert.Equal(t, Drain, controlPlane)
	assert.Equal(t, ReadOnly, runner)
	assert.Equal(t, []string{"key"}, getter.md.Get("api-key"))
}

func TestModesFromOlderControlPlane(t *testing.T) {
	controlPlane, runner := ModesFromProContext(&cloud.ProContextResponse{})
	assert.Equal(t, None, controlPlane)
	assert.Equal(t, None, runner)
}

func TestIsError(t *testing.T) {
	local := CheckNewWork(Static(Drain))
	assert.True(t, IsError(local))
	assert.True(t, IsError(GRPCError(local)), "the Control Plane's gRPC form")
	assert.True(t, IsError(fmt.Errorf("schedule: %w", GRPCError(local))))
	assert.False(t, IsError(nil))
	assert.False(t, IsError(errors.New("boom")))
	assert.False(t, IsError(status.Error(codes.Unavailable, "connection refused")))
}
