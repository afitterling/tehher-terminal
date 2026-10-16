package share

import (
	"context"
	"sync"

	"github.com/coder/websocket"
)

// hub fans PTY output out to every attached phone. A share has exactly one PTY
// (the local terminal), so unlike the agent's per-connection model the same
// bytes go to all subscribers at once.
type hub struct {
	mu      sync.Mutex
	clients map[*client]struct{}
}

// client is one attached phone connection.
type client struct {
	ws      *websocket.Conn
	writeMu sync.Mutex // serialises control + data writes on this socket
}

func newHub() *hub { return &hub{clients: map[*client]struct{}{}} }

func (h *hub) add(c *client) {
	h.mu.Lock()
	h.clients[c] = struct{}{}
	h.mu.Unlock()
}

func (h *hub) remove(c *client) {
	h.mu.Lock()
	delete(h.clients, c)
	h.mu.Unlock()
}

// count is the number of currently attached phones.
func (h *hub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// broadcast sends a binary frame to every attached phone. Slow or dead clients
// are dropped rather than allowed to stall the terminal.
func (h *hub) broadcast(frame []byte) {
	h.mu.Lock()
	targets := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		targets = append(targets, c)
	}
	h.mu.Unlock()

	for _, c := range targets {
		c.writeMu.Lock()
		err := c.ws.Write(context.Background(), websocket.MessageBinary, frame)
		c.writeMu.Unlock()
		if err != nil {
			h.remove(c)
			c.ws.CloseNow()
		}
	}
}
