package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"matchingengine/internal/engine"
	"nhooyr.io/websocket"
)

const sendBuffer = 256

// ServeWS upgrades an HTTP request to a WebSocket, registers it, sends an
// initial snapshot, and pumps queued messages until the client disconnects.
func ServeWS(h *Hub, eng *engine.Engine) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.Close(websocket.StatusInternalError, "closing")

		cn := &conn{send: make(chan []byte, sendBuffer)}
		h.Register(cn)
		defer h.Unregister(cn)

		ctx := r.Context()

		// initial snapshot written directly (before the pump loop) so the page
		// has book + candle history immediately, without competing for the
		// bounded send queue.
		if snap, ok := eng.SnapshotEvent(); ok {
			if b, err := json.Marshal(wsMessage{Type: snap.Type, Data: snap.Data}); err == nil {
				wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := c.Write(wctx, websocket.MessageText, b)
				cancel()
				if err != nil {
					return
				}
			}
		}
		for {
			select {
			case msg, ok := <-cn.send:
				if !ok {
					return
				}
				wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				err := c.Write(wctx, websocket.MessageText, msg)
				cancel()
				if err != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}
}
