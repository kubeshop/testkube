package websocket

import (
	"github.com/gofiber/websocket/v2"
	"github.com/google/uuid"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/event/kind/common"
)

func NewWebsocketLoader() *WebsocketLoader {
	return &WebsocketLoader{
		Listener: NewWebsocketListener(),
	}
}

type WebsocketLoader struct {
	Listener *WebsocketListener
}

func (l *WebsocketLoader) Kind() string {
	return "websocket"
}

func (l *WebsocketLoader) Load() (listeners common.Listeners, err error) {
	return common.Listeners{l.Listener}, nil
}

// Serve sends the events to the connection and blocks until the client disconnects.
func (l *WebsocketLoader) Serve(conn *websocket.Conn) {
	ws := &Websocket{Id: uuid.NewString(), Conn: conn, Events: testkube.AllEventTypes}
	l.Listener.AddWebsocket(ws)
	defer ws.close()
	defer l.Listener.RemoveWebsocket(ws.Id)

	_ = ws.SendJSON(map[string]string{"message": "connected to Testkube Events", "id": ws.Id})

	// The library reports a close frame or a closed connection only from a read.
	for {
		if _, _, err := conn.NextReader(); err != nil {
			return
		}
	}
}
