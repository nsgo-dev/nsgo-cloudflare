//go:build !js

package socket

import (
	"net/http"

	"github.com/coder/websocket"
)

func dialOptions(client *http.Client, protocol string) *websocket.DialOptions {
	return &websocket.DialOptions{HTTPClient: client, Subprotocols: protocols(protocol)}
}
