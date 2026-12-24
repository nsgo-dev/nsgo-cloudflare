package workers

import (
	"io"
	"time"
)

// ParseSource and ParseEvent give tests what Cloudflare may answer without a server.
func ParseSource(contentType, entry string, body io.Reader) ([]Module, error) {
	return parseSource(contentType, entry, body)
}

func ParseEvent(data string) (Event, bool) { return parseEvent([]byte(data)) }

// Hurry shortens the waits of c's tails.
func (c *Client) Hurry() *Client {
	c.upkeep = upkeep{ping: 20 * time.Millisecond, backoff: []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}, settled: time.Minute}
	return c
}

func ScriptName(file string) string { return scriptName(file) }
