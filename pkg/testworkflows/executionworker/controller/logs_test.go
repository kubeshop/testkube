package controller

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"k8s.io/client-go/kubernetes"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/instructions"
)

const (
	testIdleTimeoutShort   = 50 * time.Millisecond
	testIdleTimeoutDefault = 500 * time.Millisecond
	testDeadlineShort      = 500 * time.Millisecond
	testDeadlineMedium     = 2 * time.Second
	testDeadlineLong       = 5 * time.Second
	testBufferSizeSmall    = 1
	testBufferSizeLarge    = 5
)

func Test_ReadTimestamp_UTC_Initial(t *testing.T) {
	reader := newTimestampReader()
	prefix := "2024-06-07T12:41:49.037275300Z "
	message := "some-message"
	buf := bufio.NewReader(bytes.NewBufferString(prefix + message))
	err := reader.Read(buf)
	rest, _ := io.ReadAll(buf)
	assert.NoError(t, err)
	assert.Equal(t, []byte(prefix), reader.Prefix())
	assert.Equal(t, []byte(message), rest)
	assert.Equal(t, time.Date(2024, 6, 7, 12, 41, 49, 37275300, time.UTC), reader.ts)
}

func Test_ReadTimestamp_NonUTC_Initial(t *testing.T) {
	reader := newTimestampReader()
	prefix := "2024-06-07T15:41:49.037275300+03:00 "
	message := "some-message"
	buf := bufio.NewReader(bytes.NewBufferString(prefix + message))
	err := reader.Read(buf)
	rest, _ := io.ReadAll(buf)
	assert.NoError(t, err)
	assert.Equal(t, []byte(prefix), reader.Prefix())
	assert.Equal(t, []byte(message), rest)
	assert.Equal(t, time.Date(2024, 6, 7, 12, 41, 49, 37275300, time.UTC), reader.ts)
}

func Test_ReadTimestamp_UTC_Recurring(t *testing.T) {
	reader := newTimestampReader()
	prefix := "2024-06-07T12:41:49.037275300Z "
	message := "some-message"
	buf := bufio.NewReader(bytes.NewBufferString(prefix + prefix + message))
	err1 := reader.Read(buf)
	err2 := reader.Read(buf)
	rest, _ := io.ReadAll(buf)
	assert.NoError(t, err1)
	assert.NoError(t, err2)
	assert.Equal(t, []byte(prefix), reader.Prefix())
	assert.Equal(t, []byte(message), rest)
	assert.Equal(t, time.Date(2024, 6, 7, 12, 41, 49, 37275300, time.UTC), reader.ts)
}

func Test_ReadTimestamp_NonUTC_Recurring(t *testing.T) {
	reader := newTimestampReader()
	prefix := "2024-06-07T15:41:49.037275300+03:00 "
	message := "some-message"
	buf := bufio.NewReader(bytes.NewBufferString(prefix + prefix + message))
	err1 := reader.Read(buf)
	err2 := reader.Read(buf)
	rest, _ := io.ReadAll(buf)
	assert.NoError(t, err1)
	assert.NoError(t, err2)
	assert.Equal(t, []byte(prefix), reader.Prefix())
	assert.Equal(t, []byte(message), rest)
	assert.Equal(t, time.Date(2024, 6, 7, 12, 41, 49, 37275300, time.UTC), reader.ts)
}

func TestBuildPodLogOptionsDefaultsToVerifiedKubeletBackend(t *testing.T) {
	t.Parallel()

	opts := buildPodLogOptions("container", func() bool { return false }, nil, ContainerLogOptions{})

	assert.Equal(t, "container", opts.Container)
	assert.True(t, opts.Follow)
	assert.True(t, opts.Timestamps)
	assert.Nil(t, opts.SinceTime)
	assert.False(t, opts.InsecureSkipTLSVerifyBackend)
}

func TestBuildPodLogOptionsCanSkipKubeletBackendTLSVerification(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 4, 27, 12, 30, 0, 0, time.UTC)
	opts := buildPodLogOptions("container", func() bool { return true }, &since, ContainerLogOptions{
		InsecureSkipTLSVerifyBackend: true,
	})

	assert.Equal(t, "container", opts.Container)
	assert.False(t, opts.Follow)
	assert.True(t, opts.Timestamps)
	assert.NotNil(t, opts.SinceTime)
	assert.True(t, since.Equal(opts.SinceTime.Time))
	assert.True(t, opts.InsecureSkipTLSVerifyBackend)
}

func TestTLSRetryConfigDefaults(t *testing.T) {
	t.Parallel()

	cfg := TLSRetryConfig{}
	assert.Equal(t, LogTLSRetryMaxAttempts, cfg.maxAttempts())
	assert.Equal(t, LogTLSRetryInitialDelay, cfg.initialDelay())
	assert.Equal(t, LogTLSRetryMaxDelay, cfg.maxDelay())
}

func TestTLSRetryConfigCustom(t *testing.T) {
	t.Parallel()

	cfg := TLSRetryConfig{
		MaxAttempts:  50,
		InitialDelay: 1 * time.Second,
		MaxDelay:     60 * time.Second,
	}
	assert.Equal(t, 50, cfg.maxAttempts())
	assert.Equal(t, 1*time.Second, cfg.initialDelay())
	assert.Equal(t, 60*time.Second, cfg.maxDelay())
}

func TestTLSRetryConfigBackoffDelay(t *testing.T) {
	t.Parallel()

	cfg := TLSRetryConfig{
		InitialDelay: 500 * time.Millisecond,
		MaxDelay:     30 * time.Second,
	}

	// Verify exponential progression
	assert.Equal(t, 500*time.Millisecond, cfg.backoffDelay(1))
	assert.Equal(t, 1*time.Second, cfg.backoffDelay(2))
	assert.Equal(t, 2*time.Second, cfg.backoffDelay(3))
	assert.Equal(t, 4*time.Second, cfg.backoffDelay(4))
	assert.Equal(t, 8*time.Second, cfg.backoffDelay(5))
	assert.Equal(t, 16*time.Second, cfg.backoffDelay(6))
	// Capped at maxDelay
	assert.Equal(t, 30*time.Second, cfg.backoffDelay(7))
	assert.Equal(t, 30*time.Second, cfg.backoffDelay(10))
}

func TestTLSRetryConfigBackoffDelayOverflowProtection(t *testing.T) {
	t.Parallel()

	// Large initial delay that would overflow with many retries
	cfg := TLSRetryConfig{
		InitialDelay: 60 * time.Second,
		MaxDelay:     5 * time.Minute,
		MaxAttempts:  30,
	}

	// High shift values should clamp to maxDelay, not overflow to negative
	delay := cfg.backoffDelay(29)
	assert.True(t, delay > 0, "delay should be positive, got %v", delay)
	assert.Equal(t, 5*time.Minute, delay)

	// Extremely high shift (>= 63) should be safe
	delay = cfg.backoffDelay(64)
	assert.Equal(t, 5*time.Minute, delay)
}

func TestTLSRetryConfigBackoffDelayInitialExceedsMax(t *testing.T) {
	t.Parallel()

	// Misconfiguration: InitialDelay > MaxDelay should still be clamped
	cfg := TLSRetryConfig{
		InitialDelay: 5 * time.Minute,
		MaxDelay:     30 * time.Second,
		MaxAttempts:  10,
	}

	// First retry should be clamped to MaxDelay, not return InitialDelay
	assert.Equal(t, 30*time.Second, cfg.backoffDelay(1))
	assert.Equal(t, 30*time.Second, cfg.backoffDelay(2))
	assert.Equal(t, 30*time.Second, cfg.backoffDelay(5))
}

func TestGetContainerLogsStreamWithStreamerTLSRetry(t *testing.T) {
	t.Parallel()

	// Use small delays for fast testing
	cfg := TLSRetryConfig{
		MaxAttempts:  4,
		InitialDelay: 10 * time.Millisecond,
		MaxDelay:     80 * time.Millisecond,
	}
	opts := ContainerLogOptions{TLSRetry: cfg}

	var attempts int
	var timestamps []time.Time
	tlsErr := fmt.Errorf("Get \"https://10.0.0.1:10250/containerLogs/ns/pod/c\": remote error: tls: internal error")

	streamer := func(ctx context.Context) (io.ReadCloser, error) {
		attempts++
		timestamps = append(timestamps, time.Now())
		return nil, tlsErr
	}

	ctx := context.Background()
	_, err := getContainerLogsStreamWithStreamer(ctx, streamer, "pod", "container", func() bool { return false }, opts)

	// Should have exhausted all retries (1 initial + maxAttempts retries)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "tls: internal error")
	assert.Equal(t, cfg.MaxAttempts+1, attempts, "expected 1 initial attempt + MaxAttempts retries")

	// Verify exponential backoff delays between attempts
	// Expected: 10ms, 20ms, 40ms, 80ms (capped)
	for i := 1; i < len(timestamps); i++ {
		elapsed := timestamps[i].Sub(timestamps[i-1])
		expectedDelay := cfg.backoffDelay(i)
		// Allow 50% tolerance for timing jitter in CI
		minDelay := expectedDelay * 50 / 100
		assert.True(t, elapsed >= minDelay,
			"retry %d: elapsed %v should be >= %v (expected delay %v)", i, elapsed, minDelay, expectedDelay)
	}
}

func TestGetContainerLogsStreamWithStreamerTLSSucceedsAfterRetries(t *testing.T) {
	t.Parallel()

	cfg := TLSRetryConfig{
		MaxAttempts:  5,
		InitialDelay: 5 * time.Millisecond,
		MaxDelay:     50 * time.Millisecond,
	}
	opts := ContainerLogOptions{TLSRetry: cfg}

	var attempts int
	tlsErr := fmt.Errorf("remote error: tls: internal error")

	streamer := func(ctx context.Context) (io.ReadCloser, error) {
		attempts++
		if attempts <= 3 {
			return nil, tlsErr
		}
		return io.NopCloser(bytes.NewBufferString("success")), nil
	}

	ctx := context.Background()
	reader, err := getContainerLogsStreamWithStreamer(ctx, streamer, "pod", "container", func() bool { return false }, opts)

	assert.NoError(t, err)
	assert.Equal(t, 4, attempts, "expected 3 failed attempts + 1 successful")
	content, _ := io.ReadAll(reader)
	assert.Equal(t, "success", string(content))
}

func TestGetContainerLogsStreamWithStreamerContextCancellation(t *testing.T) {
	t.Parallel()

	cfg := TLSRetryConfig{
		MaxAttempts:  10,
		InitialDelay: 1 * time.Second, // Long delay to ensure context cancels first
		MaxDelay:     5 * time.Second,
	}
	opts := ContainerLogOptions{TLSRetry: cfg}

	var attempts int
	tlsErr := fmt.Errorf("remote error: tls: internal error")

	streamer := func(ctx context.Context) (io.ReadCloser, error) {
		attempts++
		return nil, tlsErr
	}

	ctx, cancel := context.WithCancel(context.Background())
	// Cancel after a short delay to interrupt the backoff wait
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	_, err := getContainerLogsStreamWithStreamer(ctx, streamer, "pod", "container", func() bool { return false }, opts)

	assert.Error(t, err)
	assert.Equal(t, context.Canceled, err)
	// Should have been interrupted before exhausting all retries
	assert.Less(t, attempts, cfg.MaxAttempts+1)
}

func TestTLSRetryErrorPropagation(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	// Verify that TLS errors from the stream opener propagate as errors through the channel.
	// The retry/backoff logic inside getContainerLogsStream is tested via
	// TestTLSRetryConfigBackoffDelay and TestTLSRetryConfigBackoffDelayOverflowProtection.
	ch := watchContainerLogsWithStream(
		ctx,
		func(streamCtx context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, _ *time.Time) (io.Reader, error) {
			return nil, fmt.Errorf("Get \"https://10.0.0.1:10250/containerLogs/ns/pod/c\": remote error: tls: internal error")
		},
		nil,
		"default",
		"pod",
		"container",
		testBufferSizeLarge,
		func() bool { return false },
		func(*instructions.Instruction) bool { return false },
		testIdleTimeoutDefault,
	)

	deadline := time.NewTimer(testDeadlineLong)
	defer deadline.Stop()

	var gotErr bool
	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				assert.True(t, gotErr, "expected TLS error before channel close")
				return
			}
			if msg.Error != nil {
				gotErr = true
				assert.Contains(t, msg.Error.Error(), "tls: internal error")
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for TLS error to propagate")
		}
	}
}

type blockingReader struct {
	ctx context.Context
}

func (r *blockingReader) Read(p []byte) (int, error) {
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

// errReader fails every read with a non-EOF error, standing in for a connection
// reset, an idle-timed-out socket, or a load balancer cutting a long-lived stream.
type errReader struct {
	err error
}

func (r *errReader) Read(p []byte) (int, error) {
	return 0, r.err
}

func TestWatchContainerLogsIdleTimeoutCancelsWhenDoneWithoutError(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	ch := watchContainerLogsWithStream(
		ctx,
		func(ctx context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, _ *time.Time) (io.Reader, error) {
			return &blockingReader{ctx: ctx}, nil
		},
		nil,
		"default",
		"pod",
		"container",
		testBufferSizeSmall,
		func() bool { return true },
		func(*instructions.Instruction) bool { return false },
		testIdleTimeoutShort,
	)

	deadline := time.NewTimer(testDeadlineShort)
	defer deadline.Stop()

	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if msg.Error != nil {
				t.Fatalf("unexpected error from logs channel: %v", msg.Error)
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for idle timeout to close the channel")
		}
	}
}

func TestWatchContainerLogsIdleTimeoutCancelsWhileOpeningDoneStream(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	openerEntered := make(chan struct{})
	ch := watchContainerLogsWithStream(
		ctx,
		func(ctx context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, _ *time.Time) (io.Reader, error) {
			select {
			case <-openerEntered:
			default:
				close(openerEntered)
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
		nil,
		"default",
		"pod",
		"container",
		testBufferSizeSmall,
		func() bool { return true },
		func(*instructions.Instruction) bool { return false },
		testIdleTimeoutShort,
	)

	select {
	case <-openerEntered:
	case <-time.After(testDeadlineShort):
		t.Fatal("timed out waiting for log stream opener to start")
	}

	deadline := time.NewTimer(testDeadlineShort)
	defer deadline.Stop()

	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if msg.Error != nil {
				t.Fatalf("unexpected error from logs channel: %v", msg.Error)
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for idle timeout to cancel stream opener")
		}
	}
}

func TestWatchContainerLogsTerminalIdleReopensAndDrains(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	var calls int32
	var sinceMu sync.Mutex
	var sinces []*time.Time
	ch := watchContainerLogsWithStream(
		ctx,
		func(ctx context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, since *time.Time) (io.Reader, error) {
			call := atomic.AddInt32(&calls, 1)
			// The opener runs on the watch goroutine and is called again for every later reopen,
			// so the sinces are recorded here and asserted once the watch has finished.
			sinceMu.Lock()
			sinces = append(sinces, since)
			sinceMu.Unlock()
			if call == 1 {
				return &blockingReader{ctx: ctx}, nil
			}
			line := fmt.Sprintf("%s drained\n", time.Now().UTC().Format(time.RFC3339Nano))
			return bytes.NewBufferString(line), nil
		},
		nil,
		"default",
		"pod",
		"container",
		testBufferSizeLarge,
		func() bool { return true },
		func(*instructions.Instruction) bool { return false },
		testIdleTimeoutShort,
	)

	deadline := time.NewTimer(testDeadlineMedium)
	defer deadline.Stop()

	var gotDrainedLog bool
	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				assert.True(t, gotDrainedLog, "expected drain log after terminal idle reopen")
				assert.GreaterOrEqual(t, atomic.LoadInt32(&calls), int32(2))
				sinceMu.Lock()
				defer sinceMu.Unlock()
				assert.Nil(t, sinces[0], "the first open reads from the beginning")
				// The first stream delivered nothing, so the drain has no position to resume from
				// and reads from the beginning too. Resuming from the time the watch attached would
				// skip whatever the container wrote before, which is the only copy of it. Later
				// reopens may carry a position, because by then the drain has delivered a line.
				assert.Nil(t, sinces[1], "a drain that received no content must read from the beginning")
				return
			}
			if msg.Error != nil {
				t.Fatalf("unexpected error from logs channel: %v", msg.Error)
			}
			if bytes.Contains(msg.Value.Log, []byte("drained")) {
				gotDrainedLog = true
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for terminal idle stream to reopen and drain")
		}
	}
}

func TestWatchContainerLogsDoesNotCancelQuietRunningStream(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	ch := watchContainerLogsWithStream(
		ctx,
		func(ctx context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, _ *time.Time) (io.Reader, error) {
			return &blockingReader{ctx: ctx}, nil
		},
		nil,
		"default",
		"pod",
		"container",
		testBufferSizeSmall,
		func() bool { return false },
		func(*instructions.Instruction) bool { return false },
		testIdleTimeoutShort,
	)

	select {
	case msg, ok := <-ch:
		if !ok {
			t.Fatal("quiet running stream closed before parent context was canceled")
		}
		if msg.Error != nil {
			t.Fatalf("unexpected error from quiet running stream: %v", msg.Error)
		}
	case <-time.After(3 * testIdleTimeoutShort):
	}

	cancel()

	select {
	case <-ch:
	case <-time.After(testDeadlineShort):
		t.Fatal("timed out waiting for stream to close after parent context cancellation")
	}
}

// limitOpens fails the test when the watch opens the stream too many times, and then blocks each new open.
// The clock of a synctest bubble moves only when all goroutines block, so a reopen loop without a delay would never end.
func limitOpens(t *testing.T, opener logStreamOpener) logStreamOpener {
	const limit = 100
	var opens atomic.Int32
	return func(ctx context.Context, clientSet kubernetes.Interface, namespace, podName, containerName string, isDone func() bool, since *time.Time) (io.Reader, error) {
		n := opens.Add(1)
		if n < limit {
			return opener(ctx, clientSet, namespace, podName, containerName, isDone, since)
		}
		if n == limit {
			t.Errorf("the watch opened the stream %d times, so it reopens without a delay", limit)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
}

func TestWatchContainerLogsReopensOnEOF(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		var calls int32
		line := "2024-06-07T12:41:49.037275300Z hello\n"
		ch := watchContainerLogsWithStream(
			ctx,
			limitOpens(t, func(_ context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, _ *time.Time) (io.Reader, error) {
				if atomic.AddInt32(&calls, 1) == 1 {
					return bytes.NewBufferString(line), nil
				}
				// Every reopen after the first returns a contentless EOF.
				return bytes.NewBuffer(nil), nil
			}),
			nil,
			"default",
			"pod",
			"container",
			testBufferSizeLarge,
			func() bool { return false }, // container still running
			func(*instructions.Instruction) bool { return false },
			testIdleTimeoutDefault,
		)

		// A contentless EOF while the container is still running is an idle timeout, not
		// end of logs, so the source must re-follow instead of closing. Consume frames
		// for a window: the channel must not close, and the opener must be called
		// repeatedly (each re-follow reopens the stream).
		deadline := time.After(testDeadlineMedium)
		for {
			select {
			case msg, ok := <-ch:
				if !ok {
					t.Fatal("source ended on a contentless EOF while the container was still running")
				}
				if msg.Error != nil {
					t.Fatalf("unexpected error from logs channel: %v", msg.Error)
				}
			case <-deadline:
				assert.GreaterOrEqual(t, atomic.LoadInt32(&calls), int32(3),
					"expected repeated re-follows on a contentless EOF while running")
				return
			}
		}
	})
}

func TestWatchContainerLogsReopensOnNonEOFError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		var calls int32
		ch := watchContainerLogsWithStream(
			ctx,
			limitOpens(t, func(_ context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, _ *time.Time) (io.Reader, error) {
				atomic.AddInt32(&calls, 1)
				// A broken read that is neither EOF nor GOAWAY, e.g. a connection reset.
				return &errReader{err: fmt.Errorf("read tcp 10.0.0.1:443: connection reset by peer")}, nil
			}),
			nil,
			"default",
			"pod",
			"container",
			testBufferSizeLarge,
			func() bool { return false }, // container still running
			func(*instructions.Instruction) bool { return false },
			testIdleTimeoutDefault,
		)

		// A broken read while the container is still running must reopen and keep tailing
		// regardless of the error cause, not surface the error or close the source.
		deadline := time.After(testDeadlineMedium)
		for {
			select {
			case msg, ok := <-ch:
				if !ok {
					t.Fatal("source ended on a non-EOF read error while the container was still running")
				}
				if msg.Error != nil {
					t.Fatalf("unexpected error surfaced instead of reconnecting: %v", msg.Error)
				}
			case <-deadline:
				assert.GreaterOrEqual(t, atomic.LoadInt32(&calls), int32(3),
					"expected repeated reopens on a non-EOF read error while running")
				return
			}
		}
	})
}

func TestWatchContainerLogsEndsOnContentlessEOFWhenDone(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	var calls int32
	line := "2024-06-07T12:41:49.037275300Z hello\n"
	ch := watchContainerLogsWithStream(
		ctx,
		func(_ context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, _ *time.Time) (io.Reader, error) {
			if atomic.AddInt32(&calls, 1) == 1 {
				return bytes.NewBufferString(line), nil
			}
			return bytes.NewBuffer(nil), nil
		},
		nil,
		"default",
		"pod",
		"container",
		testBufferSizeLarge,
		func() bool { return true }, // container already done
		func(*instructions.Instruction) bool { return false },
		testIdleTimeoutDefault,
	)

	// With the container done, a contentless EOF after the drained content is a real
	// end of logs and must close the source.
	deadline := time.NewTimer(testDeadlineMedium)
	defer deadline.Stop()
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline.C:
			t.Fatal("source did not end on a contentless EOF while the container was done")
		}
	}
}

func TestWatchContainerLogsProxyErrorPropagates(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	ch := watchContainerLogsWithStream(
		ctx,
		func(_ context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, _ *time.Time) (io.Reader, error) {
			return nil, fmt.Errorf("proxy error from 127.0.0.1:9345, code 502: Bad Gateway")
		},
		nil,
		"default",
		"pod",
		"container",
		testBufferSizeLarge,
		func() bool { return false },
		func(*instructions.Instruction) bool { return false },
		testIdleTimeoutDefault,
	)

	deadline := time.NewTimer(testDeadlineLong)
	defer deadline.Stop()

	var gotErr bool
	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				assert.True(t, gotErr, "expected proxy error before channel close")
				return
			}
			if msg.Error != nil {
				gotErr = true
				assert.Contains(t, msg.Error.Error(), "proxy error")
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for proxy error to propagate")
		}
	}
}

func TestWatchContainerLogsDoneWithNoLogsCloses(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	ch := watchContainerLogsWithStream(
		ctx,
		func(_ context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, _ *time.Time) (io.Reader, error) {
			return bytes.NewBuffer(nil), nil
		},
		nil,
		"default",
		"pod",
		"container",
		testBufferSizeSmall,
		func() bool { return true },
		func(*instructions.Instruction) bool { return false },
		testIdleTimeoutDefault,
	)

	deadline := time.NewTimer(testDeadlineShort)
	defer deadline.Stop()

	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if msg.Error != nil {
				t.Fatalf("unexpected error from logs channel: %v", msg.Error)
			}
		case <-deadline.C:
			t.Fatal("timed out waiting for log stream to close")
		}
	}
}

// brokenReader fails on the first read, like a stream that is cut before any content arrives.
type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, errors.New("connection reset by peer") }

// TestWatchContainerLogsKeepsPrefixAfterContentlessBreak covers a stream that breaks before it
// delivers anything. The reopen must read from the beginning: nothing was delivered, so nothing
// can be duplicated, and the lines the container wrote before the watch attached are the only
// copy of the early instructions.
func TestWatchContainerLogsKeepsPrefixAfterContentlessBreak(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	// The container wrote this before the watch attached, so its timestamp is older than now.
	early := "2020-01-01T00:00:00.000000000Z written before the watch attached\n"

	var mu sync.Mutex
	var sinces []*time.Time
	var calls int

	ch := watchContainerLogsWithStream(
		ctx,
		func(_ context.Context, _ kubernetes.Interface, _, _, _ string, _ func() bool, since *time.Time) (io.Reader, error) {
			mu.Lock()
			calls++
			n := calls
			sinces = append(sinces, since)
			mu.Unlock()
			if n == 1 {
				return brokenReader{}, nil
			}
			return bytes.NewBufferString(early), nil
		},
		nil, "default", "pod", "container", testBufferSizeLarge,
		func() bool { return false },
		func(*instructions.Instruction) bool { return false },
		testIdleTimeoutDefault,
	)

	var got string
	deadline := time.After(testDeadlineLong)
read:
	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				break read
			}
			if msg.Error == nil {
				got += string(msg.Value.Log)
			}
			if bytes.Contains([]byte(got), []byte("written before the watch attached")) {
				break read
			}
		case <-deadline:
			break read
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if assert.Greater(t, calls, 1, "the broken stream must be reopened") {
		assert.Nil(t, sinces[1],
			"a reopen that delivered nothing must read from the beginning, not from the time it attached")
	}
	assert.Contains(t, got, "written before the watch attached",
		"the lines written before the watch attached must survive a contentless break")
	// Once that line has been delivered the stream has a position, so any further reopen continues
	// after it instead of reading the same line again.
	if calls > 2 {
		if assert.NotNil(t, sinces[2], "a reopen that delivered content must resume from it") {
			assert.True(t, sinces[2].After(time.Date(2019, 12, 31, 0, 0, 0, 0, time.UTC)),
				"the resume point comes from the delivered line, not from the time the watch attached")
		}
		assert.Equal(t, 1, strings.Count(got, "written before the watch attached"),
			"a resumed reopen must not deliver the same line twice")
	}
}
