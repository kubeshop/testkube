package websocket

import (
	"net"
	"testing"
	"time"

	fastwebsocket "github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/websocket/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testTimeout = 10 * time.Second

func TestLoader_Add(t *testing.T) {
	t.Run("adds connection to websockets pool", func(t *testing.T) {
		l := NewWebsocketLoader()
		url, _ := serveLoader(t, l)

		first := connect(t, url)
		second := connect(t, url)

		ids := make([]string, 0, 2)
		for _, ws := range l.Listener.SnapshotWebsockets() {
			ids = append(ids, ws.Id)
		}
		assert.Equal(t, []string{first.id, second.id}, ids)
	})

	t.Run("should remove websocket on connection close", func(t *testing.T) {
		l := NewWebsocketLoader()
		url, ended := serveLoader(t, l)
		closed := connect(t, url)
		open := connect(t, url)

		require.NoError(t, closed.WriteControl(fastwebsocket.CloseMessage,
			fastwebsocket.FormatCloseMessage(fastwebsocket.CloseNormalClosure, ""), time.Now().Add(testTimeout)))

		select {
		case <-ended:
		case <-time.After(testTimeout):
			t.Fatal("the loader did not report the closed connection")
		}
		websockets := l.Listener.SnapshotWebsockets()
		require.Len(t, websockets, 1)
		assert.Equal(t, open.id, websockets[0].Id)
	})
}

type testClient struct {
	*fastwebsocket.Conn
	id string
}

// connect opens a connection and reads the greeting. The loader sends the greeting
// after it registers the connection, so the connection is in the pool on return.
func connect(t *testing.T, url string) testClient {
	t.Helper()

	dialer := fastwebsocket.Dialer{HandshakeTimeout: testTimeout}
	conn, resp, err := dialer.DialContext(t.Context(), url, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_ = resp.Body.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(testTimeout)))

	var greeting struct {
		Message string `json:"message"`
		Id      string `json:"id"`
	}
	require.NoError(t, conn.ReadJSON(&greeting))
	require.Equal(t, "connected to Testkube Events", greeting.Message)
	require.NotEmpty(t, greeting.Id)
	return testClient{Conn: conn, id: greeting.Id}
}

// serveLoader starts a server that adds each connection to the loader. The ended
// channel receives a value when the loader reports the end of a connection.
func serveLoader(t *testing.T, l *WebsocketLoader) (url string, ended <-chan bool) {
	t.Helper()

	ends := make(chan bool, 10)
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/", websocket.New(func(c *websocket.Conn) {
		end := l.Add(c)
		// The connection calls the close handler only while something reads from it.
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				break
			}
		}
		select {
		case v := <-end:
			ends <- v
		default:
		}
	}))

	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	served := make(chan error, 1)
	go func() { served <- app.Listener(listener) }()
	t.Cleanup(func() {
		_ = listener.Close()
		<-served
	})
	return "ws://" + listener.Addr().String() + "/", ends
}
