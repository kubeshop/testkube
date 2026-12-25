package v1

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fastwebsocket "github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/log"
	testworkflow2 "github.com/kubeshop/testkube/pkg/repository/testworkflow"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
)

func TestStreamableWorkflowNotificationsAppliesResumeCursorAndSequencing(t *testing.T) {
	watcher := executionworkertypes.NewNotificationsWatcher()
	go func() {
		watcher.Send(&testkube.TestWorkflowExecutionNotification{Log: "temporary", Temporary: true})
		watcher.Send(&testkube.TestWorkflowExecutionNotification{Log: "first"})
		watcher.Send(&testkube.TestWorkflowExecutionNotification{Result: &testkube.TestWorkflowResult{}})
		watcher.Close(nil)
	}()

	var notifications []testkube.TestWorkflowExecutionNotification
	for notification := range streamableWorkflowNotifications(watcher.Channel(), 1) {
		notifications = append(notifications, notification)
	}

	require.Len(t, notifications, 2)
	assert.Zero(t, notifications[0].SeqNo)
	assert.True(t, notifications[0].Temporary)
	assert.Equal(t, "log", notifications[0].EventType)
	assert.Equal(t, "temporary", notifications[0].Log)

	assert.Equal(t, int32(2), notifications[1].SeqNo)
	assert.Equal(t, "result", notifications[1].EventType)
	require.NotNil(t, notifications[1].Result)
}

func TestStreamableWorkflowNotificationsSendsHeartbeatWhileQuiet(t *testing.T) {
	done := make(chan struct{})
	defer close(done)
	source := make(chan *testkube.TestWorkflowExecutionNotification)

	notifications := streamableWorkflowNotificationsWithHeartbeat(done, source, 0, 5*time.Millisecond)

	select {
	case notification := <-notifications:
		assert.Equal(t, "heartbeat", notification.EventType)
		assert.Zero(t, notification.SeqNo)
		assert.Empty(t, notification.Log)
		assert.Nil(t, notification.Output)
		assert.Nil(t, notification.Result)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected heartbeat while workflow notification stream is quiet")
	}
}

func TestStreamableWorkflowNotificationsHeartbeatDoesNotAdvanceSeqNo(t *testing.T) {
	done := make(chan struct{})
	defer close(done)
	source := make(chan *testkube.TestWorkflowExecutionNotification, 1)

	notifications := streamableWorkflowNotificationsWithHeartbeat(done, source, 0, 5*time.Millisecond)

	select {
	case notification := <-notifications:
		require.Equal(t, "heartbeat", notification.EventType)
		assert.Zero(t, notification.SeqNo)
	case <-time.After(100 * time.Millisecond):
		t.Fatal("expected initial heartbeat")
	}

	source <- &testkube.TestWorkflowExecutionNotification{Log: "after quiet period"}

	timeout := time.After(100 * time.Millisecond)
	for {
		select {
		case notification := <-notifications:
			if notification.EventType == "heartbeat" {
				continue
			}
			assert.Equal(t, "log", notification.EventType)
			assert.Equal(t, int32(1), notification.SeqNo)
			assert.Equal(t, "after quiet period", notification.Log)
			return
		case <-timeout:
			t.Fatal("expected durable log notification after heartbeat")
		}
	}
}

func TestWorkflowNotificationEventType(t *testing.T) {
	assert.Equal(t, "log", workflowNotificationEventType(testkube.TestWorkflowExecutionNotification{Log: "hello"}))
	assert.Equal(t, "result", workflowNotificationEventType(testkube.TestWorkflowExecutionNotification{Result: &testkube.TestWorkflowResult{}}))
	assert.Equal(t, "output", workflowNotificationEventType(testkube.TestWorkflowExecutionNotification{Output: &testkube.TestWorkflowOutput{Name: "out"}}))
	assert.Equal(t, "", workflowNotificationEventType(testkube.TestWorkflowExecutionNotification{}))
}

func TestWorkflowNotificationResumableIgnoresTemporaryNotifications(t *testing.T) {
	assert.False(t, workflowNotificationResumable(testkube.TestWorkflowExecutionNotification{Log: "temporary", Temporary: true}))
	assert.True(t, workflowNotificationResumable(testkube.TestWorkflowExecutionNotification{Log: "durable", Ts: time.Now()}))
}

func TestWriteWorkflowNotificationEventWritesServerSentEvent(t *testing.T) {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)

	err := writeWorkflowNotificationEvent(w, json.NewEncoder(w), testkube.TestWorkflowExecutionNotification{SeqNo: 3, EventType: "log", Log: "line"})

	require.NoError(t, err)
	assert.Equal(t, "id: 3\nevent: log\ndata: {\"ts\":\"0001-01-01T00:00:00Z\",\"seqNo\":3,\"eventType\":\"log\",\"log\":\"line\"}\n\n", buf.String())
}

type closedConnWriter struct{}

func (closedConnWriter) Write([]byte) (int, error) { return 0, errors.New("connection closed") }

func TestWriteWorkflowNotificationEventReportsClosedStream(t *testing.T) {
	w := bufio.NewWriterSize(closedConnWriter{}, 16)

	err := writeWorkflowNotificationEvent(w, json.NewEncoder(w), testkube.TestWorkflowExecutionNotification{Log: "a line longer than the 16 byte buffer"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "connection closed")
}

// fakeNotificationsWatcher feeds notifications until the watch context is cancelled, counting what was sent.
type fakeNotificationsWatcher struct {
	ch   chan *testkube.TestWorkflowExecutionNotification
	sent atomic.Int32
}

func newFakeNotificationsWatcher(ctx context.Context, total int) *fakeNotificationsWatcher {
	f := &fakeNotificationsWatcher{ch: make(chan *testkube.TestWorkflowExecutionNotification)}
	go func() {
		defer close(f.ch)
		for i := 0; i < total; i++ {
			select {
			case f.ch <- &testkube.TestWorkflowExecutionNotification{Log: "line"}:
				f.sent.Add(1)
			case <-ctx.Done():
				return
			}
		}
	}()
	return f
}

func (f *fakeNotificationsWatcher) Channel() <-chan *testkube.TestWorkflowExecutionNotification {
	return f.ch
}
func (f *fakeNotificationsWatcher) All() ([]*testkube.TestWorkflowExecutionNotification, error) {
	return nil, nil
}
func (f *fakeNotificationsWatcher) Err() error { return nil }

func TestWriteNotificationStreamStopsAndReleasesWatcherWhenClientIsGone(t *testing.T) {
	s := &TestkubeAPI{Log: log.DefaultLogger}
	watchCtx, stop := context.WithCancel(context.Background())
	defer stop()
	const total = 1000
	source := newFakeNotificationsWatcher(watchCtx, total)

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.writeNotificationStream(bufio.NewWriter(closedConnWriter{}), watchCtx, stop, "id", source, 0, time.Hour)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream kept writing after the client was gone")
	}
	assert.Error(t, watchCtx.Err(), "watcher context should be cancelled")
	assert.Less(t, int(source.sent.Load()), total, "notifications should not be drained into a closed stream")
}

func TestWriteNotificationStreamWritesAllNotificationsAndReleasesWatcher(t *testing.T) {
	s := &TestkubeAPI{Log: log.DefaultLogger}
	watchCtx, stop := context.WithCancel(context.Background())
	defer stop()
	source := newFakeNotificationsWatcher(watchCtx, 3)
	var buf bytes.Buffer

	s.writeNotificationStream(bufio.NewWriter(&buf), watchCtx, stop, "id", source, 0, time.Hour)

	assert.Equal(t, 3, strings.Count(buf.String(), "data: "))
	assert.Error(t, watchCtx.Err(), "watcher context should be cancelled when the stream ends")
}

const notificationsWebSocketTestTimeout = 10 * time.Second

// notificationsWebSocketRoutes lists the websocket routes with the resource ID that each one watches.
var notificationsWebSocketRoutes = map[string]struct {
	path    string
	watchID string
}{
	"execution":     {path: "/exec-1/stream", watchID: "exec-1"},
	"service":       {path: "/exec-1/stream/services/db/0", watchID: "exec-1-db-0"},
	"parallel step": {path: "/exec-1/stream/parallel-steps/shard/0", watchID: "exec-1-shard-0"},
}

func TestTestkubeAPI_NotificationsWebSocketHandlers_ClientDisconnects(t *testing.T) {
	disconnects := map[string]func(t *testing.T, client *fastwebsocket.Conn){
		"with a close frame": func(t *testing.T, client *fastwebsocket.Conn) {
			message := fastwebsocket.FormatCloseMessage(fastwebsocket.CloseNormalClosure, "")
			require.NoError(t, client.WriteControl(fastwebsocket.CloseMessage, message, time.Now().Add(notificationsWebSocketTestTimeout)))
		},
		"without a close frame": func(t *testing.T, client *fastwebsocket.Conn) {
			require.NoError(t, client.NetConn().Close())
		},
	}

	for routeName, route := range notificationsWebSocketRoutes {
		for disconnectName, disconnect := range disconnects {
			t.Run(routeName+": stream is open, client leaves "+disconnectName, func(t *testing.T) {
				server := newNotificationsWebSocketServer(t)
				server.results.EXPECT().Get(gomock.Any(), "exec-1").Return(notificationsWebSocketExecution(), nil)
				watches := server.expectWatch(executionworkertypes.NewNotificationsWatcher())

				client := server.dial(t, route.path)
				watch := receiveWithin(t, watches, "the handler did not watch the notifications")
				assert.Equal(t, route.watchID, watch.id)
				disconnect(t, client)

				receiveWithin(t, watch.ctx.Done(), "the watch was not cancelled")
				receiveWithin(t, server.closed, "the handler did not return")
			})

			t.Run(routeName+": execution is loading, client leaves "+disconnectName, func(t *testing.T) {
				server := newNotificationsWebSocketServer(t)
				loading := make(chan struct{})
				server.results.EXPECT().Get(gomock.Any(), "exec-1").DoAndReturn(func(ctx context.Context, _ string) (testkube.TestWorkflowExecution, error) {
					close(loading)
					<-ctx.Done()
					return testkube.TestWorkflowExecution{}, ctx.Err()
				})

				client := server.dial(t, route.path)
				receiveWithin(t, loading, "the handler did not load the execution")
				disconnect(t, client)

				receiveWithin(t, server.closed, "the handler did not return")
			})
		}
	}
}

func TestTestkubeAPI_NotificationsWebSocketHandlers_StreamEnds(t *testing.T) {
	const total = 100

	for routeName, route := range notificationsWebSocketRoutes {
		t.Run(routeName, func(t *testing.T) {
			server := newNotificationsWebSocketServer(t)
			server.results.EXPECT().Get(gomock.Any(), "exec-1").Return(notificationsWebSocketExecution(), nil)
			watcher := executionworkertypes.NewNotificationsWatcher()
			watches := server.expectWatch(watcher)

			client := server.dial(t, route.path)
			watch := receiveWithin(t, watches, "the handler did not watch the notifications")

			// The second half waits for the pong. The stream must continue after the server
			// reads the messages of the client.
			pong := make(chan struct{})
			client.SetPongHandler(func(string) error {
				close(pong)
				return nil
			})
			go func() {
				defer watcher.Close(nil)
				for i := range total {
					if i == total/2 {
						select {
						case <-pong:
						case <-watch.ctx.Done():
							return
						}
					}
					if !watcher.SendWithContext(watch.ctx, &testkube.TestWorkflowExecutionNotification{SeqNo: int32(i + 1)}) {
						return
					}
				}
			}()
			require.NoError(t, client.WriteMessage(fastwebsocket.TextMessage, []byte("ignored")))
			require.NoError(t, client.WriteControl(fastwebsocket.PingMessage, nil, time.Now().Add(notificationsWebSocketTestTimeout)))

			for i := range total {
				var notification testkube.TestWorkflowExecutionNotification
				require.NoError(t, client.ReadJSON(&notification))
				require.Equal(t, int32(i+1), notification.SeqNo)
			}
			receiveWithin(t, server.closed, "the handler did not return")
			assert.ErrorIs(t, watch.ctx.Err(), context.Canceled)
		})
	}
}

func notificationsWebSocketExecution() testkube.TestWorkflowExecution {
	return testkube.TestWorkflowExecution{
		Id: "exec-1",
		Workflow: &testkube.TestWorkflow{Spec: &testkube.TestWorkflowSpec{
			Services: map[string]testkube.TestWorkflowServiceSpec{"db": {}},
		}},
		Signature: []testkube.TestWorkflowSignature{{Ref: "shard", Category: "Run in parallel"}},
	}
}

type notificationsWatch struct {
	ctx context.Context
	id  string
}

type notificationsWebSocketServer struct {
	results *testworkflow2.MockRepository
	worker  *executionworkertypes.MockWorker
	url     string
	// closed is closed when the server closes the client connection, which it does only
	// after the websocket handler returns.
	closed <-chan struct{}
}

func newNotificationsWebSocketServer(t *testing.T) *notificationsWebSocketServer {
	t.Helper()

	ctrl := gomock.NewController(t)
	results := testworkflow2.NewMockRepository(ctrl)
	worker := executionworkertypes.NewMockWorker(ctrl)
	s := &TestkubeAPI{Log: log.DefaultLogger, TestWorkflowResults: results, ExecutionWorkerClient: worker}

	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/:executionID/stream", s.StreamTestWorkflowExecutionNotificationsWebSocketHandler())
	app.Get("/:executionID/stream/services/:serviceName/:serviceIndex<int>", s.StreamTestWorkflowExecutionServiceNotificationsWebSocketHandler())
	app.Get("/:executionID/stream/parallel-steps/:ref/:workerIndex<int>", s.StreamTestWorkflowExecutionParallelStepNotificationsWebSocketHandler())

	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closed := make(chan struct{})
	served := make(chan error, 1)
	go func() {
		served <- app.Listener(connCloseListener{Listener: listener, onClose: sync.OnceFunc(func() { close(closed) })})
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-served
	})
	return &notificationsWebSocketServer{results: results, worker: worker, url: "ws://" + listener.Addr().String(), closed: closed}
}

func (s *notificationsWebSocketServer) expectWatch(watcher executionworkertypes.NotificationsWatcher) <-chan notificationsWatch {
	watches := make(chan notificationsWatch, 1)
	s.worker.EXPECT().Notifications(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, id string, _ executionworkertypes.NotificationsOptions) executionworkertypes.NotificationsWatcher {
			watches <- notificationsWatch{ctx: ctx, id: id}
			return watcher
		})
	return watches
}

func (s *notificationsWebSocketServer) dial(t *testing.T, path string) *fastwebsocket.Conn {
	t.Helper()

	client, resp, err := fastwebsocket.DefaultDialer.DialContext(t.Context(), s.url+path, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	_ = resp.Body.Close()
	require.NoError(t, client.SetReadDeadline(time.Now().Add(notificationsWebSocketTestTimeout)))
	return client
}

type connCloseListener struct {
	net.Listener
	onClose func()
}

func (l connCloseListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &connCloseNotifier{Conn: conn, onClose: l.onClose}, nil
}

type connCloseNotifier struct {
	net.Conn
	onClose func()
}

func (c *connCloseNotifier) Close() error {
	c.onClose()
	return c.Conn.Close()
}

func receiveWithin[T any](t *testing.T, ch <-chan T, message string) T {
	t.Helper()

	select {
	case value := <-ch:
		return value
	case <-time.After(notificationsWebSocketTestTimeout):
		require.FailNow(t, message)
		panic("unreachable")
	}
}
