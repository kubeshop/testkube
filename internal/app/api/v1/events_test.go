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

func TestTestkubeAPI_EventsStreamHandler(t *testing.T) {
	const timeout = 10 * time.Second

	loader := ws.NewWebsocketLoader()
	s := &TestkubeAPI{Log: log.DefaultLogger, WebsocketLoader: loader}
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/events/stream", s.EventsStreamHandler())
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	served := make(chan error, 1)
	go func() { served <- app.Listener(listener) }()
	t.Cleanup(func() {
		_ = listener.Close()
		<-served
	})

	client, resp, err := fastwebsocket.DefaultDialer.DialContext(t.Context(), "ws://"+listener.Addr().String()+"/events/stream", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	_ = resp.Body.Close()
	var greeting map[string]string
	require.NoError(t, client.SetReadDeadline(time.Now().Add(timeout)))
	require.NoError(t, client.ReadJSON(&greeting))
	require.Len(t, loader.Listener.SnapshotWebsockets(), 1)

	require.NoError(t, client.NetConn().Close())
	require.Eventually(t, func() bool { return len(loader.Listener.SnapshotWebsockets()) == 0 }, timeout, 5*time.Millisecond)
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
