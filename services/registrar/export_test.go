package registrar

import "time"

// Hurry shortens the waits of every client.
func Hurry() {
	waits = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond}
}
