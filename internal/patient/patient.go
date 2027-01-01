// Package patient drives an app in tests as somebody does who waits for its answers, which come from other goroutines and late on a busy machine.
package patient

import (
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// Press presses each selector once it is there and takes a press.
func Press(app *nsgotest.App, timeout time.Duration, selectors ...string) {
	for _, s := range selectors {
		app.WaitUntil(timeout, func() bool { return len(app.Query(s)) == 1 && app.Enabled(s) })
		app.Press(s)
	}
}

// ScrollOn scrolls the list around what selector finds by distance, or as far as it goes. At its end it does nothing, where App.Scroll fails the test: a list has nowhere to go until its next page is in it. It is for a condition of WaitUntil.
func ScrollOn(app *nsgotest.App, selector string, distance core.Points) {
	found := app.Query(selector)
	if len(found) == 0 {
		return
	}
	v := list(found[0])
	if v == nil {
		return
	}
	if distance < 0 && v.Offset.Y > 0.5 || distance > 0 && v.Offset.Y < v.Content.Height-v.Frame.Size.Height-0.5 {
		app.Scroll(selector, distance)
	}
}

// list is the scroll view App.Scroll takes for v: the one around it, else the first in it.
func list(v *nsgotest.View) *nsgotest.View {
	for up := v; up != nil; up = up.Parent {
		if up.Kind == nsgotest.KindScroll {
			return up
		}
	}
	return within(v)
}

func within(v *nsgotest.View) *nsgotest.View {
	if v.Kind == nsgotest.KindScroll {
		return v
	}
	for _, c := range v.Children {
		if s := within(c); s != nil {
			return s
		}
	}
	return nil
}
