package kit

import (
	"context"
	"iter"
	"slices"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
)

// maxLive bounds a live log: the oldest items go as new ones come.
const maxLive = 500

// LiveItem is an item of a Live, numbered as they come.
type LiveItem[T any] struct {
	ID    int
	Value T
}

// Stream is a connection's items as they come, until ctx ends. state hears how the connection stands; an error is the last item.
type Stream[T any] func(ctx context.Context, state func(socket.State)) iter.Seq2[T, error]

// Live is what a stream sent so far, the newest last. It outlives the tab that follows the stream, so what came before is still there after a look elsewhere, while the connection does not.
type Live[T any] struct {
	Items *core.Signal[[]LiveItem[T]]
	// Held came while Paused.
	Held   *core.Signal[[]LiveItem[T]]
	Paused *core.Signal[bool]
	State  *core.Signal[socket.State]
	Err    *core.Signal[error]
	// retry connects again after the stream gave up.
	retry *core.Signal[int]
	last  int
}

// NewLive returns a log with nothing in it, which Follow fills.
func NewLive[T any](cx *core.Scope) *Live[T] {
	return &Live[T]{Items: core.NewSignalFunc[[]LiveItem[T]](cx, nil, nil), Held: core.NewSignalFunc[[]LiveItem[T]](cx, nil, nil), Paused: core.NewSignal(cx, false),
		State: core.NewSignal(cx, socket.Connecting), Err: core.NewSignal[error](cx, nil), retry: core.NewSignal(cx, 0)}
}

// Follow runs the stream while cx, the tab's scope, lives, and the one open returns next when a signal that open reads changes.
func (l *Live[T]) Follow(cx *core.Scope, open func() Stream[T]) {
	cx.Effect(func() {
		l.retry.Get()
		stream := open()
		l.State.Set(socket.Connecting)
		l.Err.Set(nil)
		// It ends with this run of the effect.
		ctx := cx.Context()
		// post drops what a stream that was left still says.
		post := func(fn func()) {
			cx.Post(func() {
				if ctx.Err() == nil {
					fn()
				}
			})
		}
		go func() {
			// A busy stream sends hundreds of items a second, which show together, a few times a second.
			var mu sync.Mutex
			var waiting []T
			flush := func() {
				mu.Lock()
				items := waiting
				waiting = nil
				mu.Unlock()
				l.add(items)
			}
			for item, err := range stream(ctx, func(state socket.State) { post(func() { l.State.Set(state) }) }) {
				if err != nil {
					post(func() { l.Err.Set(err) })
					return
				}
				mu.Lock()
				waiting = append(waiting, item)
				first := len(waiting) == 1
				mu.Unlock()
				if first {
					time.AfterFunc(100*time.Millisecond, func() { post(flush) })
				}
			}
		}()
	})
}

func (l *Live[T]) add(items []T) {
	to := l.Items
	if l.Paused.GetUntracked() {
		to = l.Held
	}
	all := slices.Clone(to.GetUntracked())
	for _, v := range items {
		l.last++
		all = append(all, LiveItem[T]{l.last, v})
	}
	to.Set(newest(all))
}

func newest[T any](all []LiveItem[T]) []LiveItem[T] { return all[max(len(all)-maxLive, 0):] }

// Pause holds back what comes, or shows what was held back.
func (l *Live[T]) Pause(on bool) {
	l.Paused.Set(on)
	if !on {
		l.Items.Set(newest(slices.Concat(l.Items.GetUntracked(), l.Held.GetUntracked())))
		l.Held.Set(nil)
	}
}

// Clear forgets all that came.
func (l *Live[T]) Clear() {
	l.Items.Set(nil)
	l.Held.Set(nil)
}

// Again connects once more after the stream gave up.
func (l *Live[T]) Again() { l.retry.Set(l.retry.GetUntracked() + 1) }
