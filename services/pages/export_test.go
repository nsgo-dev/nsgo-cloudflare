package pages

import (
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
)

// Hurry shortens the waits of c's tails.
func (c *Client) Hurry() *Client {
	c.upkeep = socket.Upkeep{Ping: 20 * time.Millisecond, Backoff: []time.Duration{time.Millisecond, time.Millisecond}, Settled: time.Minute}
	return c
}
