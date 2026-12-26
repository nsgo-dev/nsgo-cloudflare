package workers

import (
	"io"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/tail"
)

// ParseSource and ParseEvent give tests what Cloudflare may answer without a server.
func ParseSource(contentType, entry string, body io.Reader) ([]Module, error) {
	return parseSource(contentType, entry, body)
}

func ParseEvent(data string) (Event, bool) {
	e, ok := tail.Parse([]byte(data))
	return eventOf(e), ok
}

// Hurry shortens the waits of c's tails.
func (c *Client) Hurry() *Client {
	c.upkeep = socket.Upkeep{Ping: 20 * time.Millisecond, Backoff: []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}, Settled: time.Minute}
	return c
}

func ScriptName(file string) string { return scriptName(file) }
