package server

import (
	"encoding/json"
	"sync"

	"matchingengine/internal/engine"
)

// wsMessage is the envelope sent to clients.
type wsMessage struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// conn is one browser connection with a buffered outbound queue.
type conn struct {
	send chan []byte
}

// Hub fans out engine events to all connected clients.
type Hub struct {
	mu    sync.RWMutex
	conns map[*conn]struct{}
}

// NewHub creates an empty hub.
func NewHub() *Hub {
	return &Hub{conns: make(map[*conn]struct{})}
}

// Register adds a connection.
func (h *Hub) Register(c *conn) {
	h.mu.Lock()
	h.conns[c] = struct{}{}
	h.mu.Unlock()
}

// Unregister removes a connection and closes its queue.
func (h *Hub) Unregister(c *conn) {
	h.mu.Lock()
	if _, ok := h.conns[c]; ok {
		delete(h.conns, c)
		close(c.send)
	}
	h.mu.Unlock()
}

// Broadcast marshals an event and queues it for every client.
func (h *Hub) Broadcast(ev engine.Event) {
	b, err := json.Marshal(wsMessage{Type: ev.Type, Data: ev.Data})
	if err != nil {
		return
	}
	h.mu.RLock()
	for c := range h.conns {
		select {
		case c.send <- b:
		default: // drop if slow
		}
	}
	h.mu.RUnlock()
}

// Pump reads engine events and broadcasts them. Run in a goroutine.
func (h *Hub) Pump(eng *engine.Engine) {
	for ev := range eng.Events() {
		h.Broadcast(ev)
	}
}
