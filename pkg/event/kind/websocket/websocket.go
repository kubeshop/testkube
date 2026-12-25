package websocket

import (
	"net"
	"sync"

	"github.com/gofiber/websocket/v2"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

type Websocket struct {
	Id       string
	Conn     *websocket.Conn
	Selector string
	Events   []testkube.EventType
	mu       sync.Mutex
	closed   bool
}

func (w *Websocket) SendJSON(v any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return net.ErrClosed
	}
	return w.Conn.WriteJSON(v)
}

// close stops the writes to the connection. The library reuses the connection object for
// another client after the handler returns, and a snapshot of the listener can still hold it.
func (w *Websocket) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
}
