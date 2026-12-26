// Package socket follows what Cloudflare streams over a WebSocket, such as a live log, for the services' clients.
package socket

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/coder/websocket"
)

// Conn is an open connection. Its messages are whole, so a fake can be a channel of JSON. It stands for its literal type, so another package can make one without importing this one.
type Conn = interface {
	// Read waits for the next message.
	Read(ctx context.Context) ([]byte, error)
	Write(ctx context.Context, message []byte) error
	// Ping returns once the other end answered.
	Ping(ctx context.Context) error
	// Close drops the connection, and ends a Read that waits.
	Close() error
}

// dialer is an HTTP transport that opens sockets itself, as cftest's does in the process.
type dialer interface {
	DialSocket(ctx context.Context, url, protocol string) (Conn, error)
}

// StatusError is a handshake that got an HTTP status in place of a connection.
type StatusError struct {
	Status int
	Err    error
}

func (e *StatusError) Error() string { return e.Err.Error() }

func (e *StatusError) Unwrap() error { return e.Err }

// Dialer returns what opens a connection to url with client, so through its proxy and its certificates. It asks for a WebSocket subprotocol unless protocol is empty.
func Dialer(client *http.Client) func(ctx context.Context, url, protocol string) (Conn, error) {
	if t, ok := client.Transport.(dialer); ok {
		return t.DialSocket
	}
	return func(ctx context.Context, address, protocol string) (Conn, error) {
		c, resp, err := websocket.Dial(ctx, address, dialOptions(client, protocol))
		if err != nil {
			// The error's own text would hold the address, which is all it takes to listen.
			if ue, ok := errors.AsType[*url.Error](err); ok {
				return nil, &url.Error{Op: ue.Op, URL: "the live log", Err: ue.Err}
			}
			if resp != nil {
				return nil, &StatusError{Status: resp.StatusCode, Err: err}
			}
			return nil, err
		}
		c.SetReadLimit(maxMessage)
		return conn{c}, nil
	}
}

func protocols(protocol string) []string {
	if protocol == "" {
		return nil
	}
	return []string{protocol}
}

// maxMessage bounds a message: the console lines of a Worker's run alone may take 256 KB.
const maxMessage = 8 << 20

type conn struct{ conn *websocket.Conn }

func (c conn) Read(ctx context.Context) ([]byte, error) {
	_, data, err := c.conn.Read(ctx)
	return data, err
}

func (c conn) Write(ctx context.Context, message []byte) error {
	return c.conn.Write(ctx, websocket.MessageText, message)
}

func (c conn) Ping(ctx context.Context) error { return c.conn.Ping(ctx) }

func (c conn) Close() error { return c.conn.CloseNow() }

// Closed is the code the other end closed the connection with, or -1 when err says of no such thing.
func Closed(err error) int { return int(websocket.CloseStatus(err)) }
