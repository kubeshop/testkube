package websocket

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

func TestWebsocketListener(t *testing.T) {
	// given
	loader := NewWebsocketLoader()
	url, _ := serveLoader(t, loader)
	clients := []testClient{connect(t, url), connect(t, url)}
	event := testkube.NewEventStartTestWorkflow(testkube.NewQueuedExecution(), "")
	event.Id = "event-1"

	// when
	result := loader.Listener.Notify(event)

	// then
	assert.Equal(t, "", result.Error_)
	for _, client := range clients {
		var received testkube.Event
		require.NoError(t, client.ReadJSON(&received))
		assert.Equal(t, event.Id, received.Id)
		assert.Equal(t, event.Type(), received.Type())
	}
}

func TestWebsocketListenerNoClients(t *testing.T) {
	// given - no websocket clients connected
	l := NewWebsocketListener()

	// when
	result := l.Notify(testkube.NewEventStartTestWorkflow(testkube.NewQueuedExecution(), ""))

	// then - not an error when no clients are connected
	assert.Equal(t, "", result.Error_)
}
