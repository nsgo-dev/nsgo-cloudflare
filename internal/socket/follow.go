package socket

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

// State is how a stream's connection stands.
type State uint8

const (
	// Connecting is before the first connection.
	Connecting State = iota
	// Live hears what is sent.
	Live
	// Reconnecting lost its connection and tries again. What is sent meanwhile is lost.
	Reconnecting
)

// Upkeep is the times by which a stream keeps its connection.
type Upkeep struct {
	// Ping is how often it asks whether the connection still stands, and how long it waits for the answer.
	Ping time.Duration
	// Backoff are the waits before each attempt to connect again; it gives up after the last.
	Backoff []time.Duration
	// Settled is how long a connection must stand to forget the attempts before it.
	Settled time.Duration
}

// Usual is the Upkeep of a client of Cloudflare.
var Usual = Upkeep{Ping: 10 * time.Second, Backoff: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}, Settled: 10 * time.Second}

var (
	// ErrStop ends Follow, since who listens has left.
	ErrStop = errors.New("the loop ended")
	// ErrRenew has Follow connect again at once.
	ErrRenew = errors.New("the stream expires")
)

// Follow calls connect, which makes one connection, calls live once it stands and returns as it ends, again and again until ctx ends or connect returns ErrStop, neither of which is an error. It returns the error of a first connection that never stood, of one that final reports there is no use to repeat, and of the last when too many failed. state hears how the connection stands, on this goroutine.
func (u Upkeep) Follow(ctx context.Context, state func(State), final func(error) bool, connect func(live func()) error) error {
	state(Connecting)
	// A first connection that fails says why at once: a wrong name or a missing permission does not mend itself.
	for attempt, first := 0, true; ; first = false {
		var since time.Time
		err := connect(func() {
			since = time.Now()
			state(Live)
		})
		switch {
		case errors.Is(err, ErrStop) || ctx.Err() != nil:
			return nil
		case errors.Is(err, ErrRenew):
			continue
		case first && since.IsZero() || final(err):
			return err
		}
		if !since.IsZero() && time.Since(since) >= u.Settled {
			attempt = 0
		}
		if attempt == len(u.Backoff) {
			return err
		}
		state(Reconnecting)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(u.Backoff[attempt]):
		}
		attempt++
	}
}

// Read hands conn's messages to yield until the connection drops, ctx ends, whose cause it returns, or yield reports false, which is ErrStop.
func (u Upkeep) Read(ctx context.Context, conn Conn, yield func(message []byte) bool) error {
	reading, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var waiting atomic.Bool
	go keepAlive(reading, conn, u.Ping, &waiting, stop)
	for {
		waiting.Store(true)
		data, err := conn.Read(reading)
		waiting.Store(false)
		if err != nil {
			if cause := context.Cause(reading); cause != nil {
				return cause
			}
			return fmt.Errorf("the live log's connection dropped: %w", err)
		}
		if !yield(data) {
			return ErrStop
		}
	}
}

// keepAlive pings conn until ctx ends, and stops the reader when an answer stays out. An answer only arrives while the reader waits, so a slow caller, whose loop body is running, is not a dropped connection.
func keepAlive(ctx context.Context, conn Conn, every time.Duration, waiting *atomic.Bool, stop context.CancelCauseFunc) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		ping, cancel := context.WithTimeout(ctx, every)
		err := conn.Ping(ping)
		cancel()
		if err != nil && waiting.Load() {
			stop(fmt.Errorf("the live log's connection dropped: %w", err))
			return
		}
	}
}
