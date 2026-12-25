package workers

import (
	"context"
	"net/http"

	"github.com/coder/websocket"
)

// Socket is the open connection of a tail. Its messages are whole, so a fake can be a channel of JSON. It stands for its literal type, so another package can make one without importing this one.
type Socket = interface {
	// Read waits for the next message.
	Read(ctx context.Context) ([]byte, error)
	Write(ctx context.Context, message []byte) error
	// Ping returns once the other end answered.
	Ping(ctx context.Context) error
	// Close drops the connection, and ends a Read that waits.
	Close() error
}

// Dialer connects to url, asking for the WebSocket subprotocol a tail speaks.
type Dialer func(ctx context.Context, url, protocol string) (Socket, error)

// socketDialer is an HTTP transport that opens sockets itself, as cftest's does in the process.
type socketDialer interface {
	DialSocket(ctx context.Context, url, protocol string) (Socket, error)
}

// dialer connects with client, so through its proxy and its certificates.
func dialer(client *http.Client) Dialer {
	if t, ok := client.Transport.(socketDialer); ok {
		return t.DialSocket
	}
	return func(ctx context.Context, url, protocol string) (Socket, error) {
		conn, _, err := websocket.Dial(ctx, url, dialOptions(client, protocol))
		if err != nil {
			return nil, err
		}
		conn.SetReadLimit(maxMessage)
		return socket{conn}, nil
	}
}

// maxMessage bounds an event, whose console lines alone may take 256 KB.
const maxMessage = 8 << 20

type socket struct{ conn *websocket.Conn }

func (s socket) Read(ctx context.Context) ([]byte, error) {
	_, data, err := s.conn.Read(ctx)
	return data, err
}

func (s socket) Write(ctx context.Context, message []byte) error {
	return s.conn.Write(ctx, websocket.MessageText, message)
}

func (s socket) Ping(ctx context.Context) error { return s.conn.Ping(ctx) }

func (s socket) Close() error { return s.conn.CloseNow() }
