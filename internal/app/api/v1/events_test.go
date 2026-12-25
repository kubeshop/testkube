package v1

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	fastwebsocket "github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v2"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	ws "github.com/kubeshop/testkube/pkg/event/kind/websocket"
	"github.com/kubeshop/testkube/pkg/log"
)

const eventsStreamTestTimeout = 10 * time.Second

func TestTestkubeAPI_EventsStreamHandler(t *testing.T) {
	tests := map[string]struct {
		disconnect func(t *testing.T, client *fastwebsocket.Conn)
	}{
		"client sends a close frame": {
			disconnect: func(t *testing.T, client *fastwebsocket.Conn) {
				message := fastwebsocket.FormatCloseMessage(fastwebsocket.CloseNormalClosure, "")
				require.NoError(t, client.WriteControl(fastwebsocket.CloseMessage, message, time.Now().Add(eventsStreamTestTimeout)))
			},
		},
		"client closes the TCP connection without a close frame": {
			disconnect: func(t *testing.T, client *fastwebsocket.Conn) {
				require.NoError(t, client.NetConn().Close())
			},
		},
		"client sends an invalid frame": {
			disconnect: func(t *testing.T, client *fastwebsocket.Conn) {
				_, err := client.NetConn().Write([]byte{0xff, 0xff})
				require.NoError(t, err)
			},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			loader := ws.NewWebsocketLoader()
			s := &TestkubeAPI{Log: log.DefaultLogger, WebsocketLoader: loader}
			app := fiber.New(fiber.Config{DisableStartupMessage: true})
			app.Get("/events/stream", s.EventsStreamHandler())
			url, closed := serveWebsockets(t, app)

			client, resp, err := fastwebsocket.DefaultDialer.DialContext(t.Context(), url+"/events/stream", nil)
			require.NoError(t, err)
			t.Cleanup(func() { _ = client.Close() })
			_ = resp.Body.Close()
			var greeting map[string]string
			require.NoError(t, client.SetReadDeadline(time.Now().Add(eventsStreamTestTimeout)))
			require.NoError(t, client.ReadJSON(&greeting))
			require.Len(t, loader.Listener.SnapshotWebsockets(), 1)

			tt.disconnect(t, client)

			select {
			case <-closed:
			case <-time.After(eventsStreamTestTimeout):
				t.Errorf("the handler did not return after the client disconnected")
			}
			assert.Empty(t, loader.Listener.SnapshotWebsockets())
		})
	}
}

// closeSignalListener reports when the server closes a connection. The server closes
// an upgraded connection only after the websocket handler returns.
type closeSignalListener struct {
	net.Listener
	closed chan struct{}
}

func (l closeSignalListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return closeSignalConn{Conn: conn, closed: l.closed}, nil
}

type closeSignalConn struct {
	net.Conn
	closed chan struct{}
}

func (c closeSignalConn) Close() error {
	select {
	case c.closed <- struct{}{}:
	default:
	}
	return c.Conn.Close()
}

func serveWebsockets(t *testing.T, app *fiber.App) (url string, closed <-chan struct{}) {
	t.Helper()

	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	signal := make(chan struct{}, 1)
	served := make(chan error, 1)
	go func() { served <- app.Listener(closeSignalListener{Listener: listener, closed: signal}) }()
	t.Cleanup(func() {
		_ = listener.Close()
		<-served
	})
	return "ws://" + listener.Addr().String(), signal
}

func TestTestkubeAPI_FluxEventHandler(t *testing.T) {
	// bootstrap api server fiber app
	app := fiber.New()
	s := &TestkubeAPI{
		Log: log.DefaultLogger,
	}
	app.Post("/events/flux", s.FluxEventHandler())

	t.Run("test flux event", func(t *testing.T) {
		// given
		eventString := `{"involvedObject":{"kind":"Deployment","namespace":"my-ns","name":"my-deployment"},"severity":"info","timestamp":"2022-06-27T08:42:25Z","message":"some message","reason":"change","reportingController":"fluxcd"}`
		req := httptest.NewRequestWithContext(context.Background(), "POST", "/events/flux", strings.NewReader(eventString))

		// when
		resp, err := app.Test(req)

		// then
		assert.NoError(t, err)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	})

}
