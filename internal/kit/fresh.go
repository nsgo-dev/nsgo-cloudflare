package kit

import (
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
)

// awayLong is how long the user is away before what the page in front shows is read again on their return.
const awayLong = 3 * time.Minute

// Steady keeps the page cx's view is in from being read again by itself while held holds, as while rows are selected: another answer would take from the user what they are at. A page over it is read all the same, and the page's Refresh works. What Hold and Covers say counts without it.
func Steady(cx *core.Scope, held func() bool) {
	c := CommandsKey.Use(cx)
	if c == nil {
		return
	}
	one := &steady{cx, held}
	c.steady = append(c.steady, one)
	c.touch()
	cx.Cleanup(func() {
		c.steady = slices.DeleteFunc(c.steady, func(o *steady) bool { return o == one })
		c.touch()
	})
}

// keeps reports whether s keeps page as it is, which what stands outside all pages does too.
func (s *steady) keeps(page int) bool {
	// A view may say Steady before it opens its page.
	in := 0
	s.cx.Run(func() { in = pageKey.Use(s.cx) })
	return (in == page || in == 0) && s.held()
}

// refreshOf is the Refresh that page has now, nil for a page without one, and whether it is loading.
func (c *Commands) refreshOf(page int) (refresh *offer, loading bool) {
	c.changed.Get()
	for _, o := range slices.Backward(c.offers) {
		if o.page == page && o.command == CommandRefresh {
			return o, o.can != nil && !o.can()
		}
	}
	return nil, false
}

// keepFresh runs the Refresh of page, whose scope is cx, once the user comes back after a while. Where something is in the way it waits, and so does a page under another one.
func (c *Commands) keepFresh(cx *core.Scope, page int) {
	due := core.NewSignal(cx, false)
	var left time.Time
	cx.Effect(func() {
		away := cx.Env().Lifecycle() != core.LifecycleActive
		// A phone stops the app's clock while it sleeps, but not the time of day.
		now := cx.Now().Round(0)
		switch {
		case away && left.IsZero():
			left = now
		case !away && !left.IsZero():
			if now.Sub(left) >= awayLong {
				due.Set(true)
			}
			left = time.Time{}
		}
	})
	cx.Effect(func() {
		if !due.Get() || c.Covered() || len(c.pages) == 0 || slices.Max(c.pages) != page || c.console != nil && c.console.Covers() {
			return
		}
		if slices.ContainsFunc(c.steady, func(s *steady) bool { return s.keeps(page) }) {
			return
		}
		refresh, loading := c.refreshOf(page)
		if refresh == nil {
			return
		}
		due.Set(false)
		if !loading {
			cx.Untrack(refresh.run)
		}
	})
}

// pull is what a finger that pulls the content of cx's page down does, which is what the page's Refresh does, and whether that goes on. Both are nil where there are no fingers.
func pull(cx *core.Scope) (refresh func(), refreshing func() bool) {
	c := CommandsKey.Use(cx)
	if c == nil || core.Untracked(cx, cx.Env().Pointer) != core.PointerCoarse {
		return nil, nil
	}
	page := pageKey.Use(cx)
	loading := core.NewMemo(cx, func() bool { _, loading := c.refreshOf(page); return loading })
	// The spinner is the answer to a pull alone: the page's own shows other loads.
	pulled := core.NewSignal(cx, false)
	core.Watch(cx, loading.Get, func(on bool) {
		if !on {
			pulled.Set(false)
		}
	})
	return func() {
		o, busy := core.Untracked(cx, func() *offer { o, _ := c.refreshOf(page); return o }), loading.GetUntracked()
		if o == nil {
			return
		}
		pulled.Set(true)
		if !busy {
			o.run()
		}
	}, func() bool { return pulled.Get() && loading.Get() }
}
