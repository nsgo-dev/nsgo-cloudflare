package registrar

import "time"

// Hurry shortens the waits of c.
func (c *Client) Hurry() *Client {
	for i := range c.waits {
		c.waits[i] = time.Millisecond
	}
	return c
}
