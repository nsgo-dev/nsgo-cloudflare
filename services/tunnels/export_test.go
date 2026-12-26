package tunnels

import (
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
)

// ParseLines gives tests what a connector may send without one.
func ParseLines(message string) []LogLine { return parseLines([]byte(message)) }

// Hurry shortens the waits of c's logs.
func (c *Client) Hurry() *Client {
	c.upkeep = socket.Upkeep{Ping: 20 * time.Millisecond, Backoff: []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}, Settled: time.Minute}
	return c
}
