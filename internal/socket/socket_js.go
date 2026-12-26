package socket

import (
	"net/http"

	"github.com/coder/websocket"
)

// dialOptions leaves out the client: a browser opens its sockets itself.
func dialOptions(_ *http.Client, protocol string) *websocket.DialOptions {
	return &websocket.DialOptions{Subprotocols: protocols(protocol)}
}
