package kit_test

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// TestMenuStays changes what a menu offers while it is open: what still applies stays where the pointer and the keys are.
func TestMenuStays(t *testing.T) {
	var state *core.Signal[string]
	stopped := 0
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		state = core.NewSignal(cx, "running")
		is := func(states string) func() bool { return func() bool { return states == state.Get() } }
		return kit.MoreWhile("More",
			kit.Choice{When: is("running"), Item: ui.MenuItem{Text: "Pause", TestID: "pause"}},
			kit.Choice{When: is("paused"), Item: ui.MenuItem{Text: "Resume", TestID: "resume"}},
			kit.Choice{When: func() bool { return state.Get() != "done" }, Item: ui.MenuItem{Text: "Stop", TestID: "stop", OnSelect: func() { stopped++ }}},
		)
	}, nsgotest.Size(400, 300))
	change := func(to string) {
		app.Post(func() { state.Set(to) })
		app.Settle()
	}

	app.Press("id:more")
	stop := app.Find("id:stop").ID
	change("paused")
	if app.Exists("id:pause") || !app.Exists("id:resume") {
		t.Fatal("the open menu does not follow the state")
	}
	if now := app.Find("id:stop").ID; now != stop {
		t.Fatalf("an item that still applies was made anew: view %d, then %d", stop, now)
	}
	app.Press("id:stop")
	if stopped != 1 || app.Exists("id:stop") {
		t.Fatalf("stopped %d times, menu open: %v", stopped, app.Exists("id:stop"))
	}

	// With nothing left to do there is no menu, and it does not come back open.
	app.Press("id:more")
	change("done")
	if app.Exists("id:more") {
		t.Fatal("a menu with nothing in it")
	}
	change("running")
	if !app.Exists("id:more") || app.Exists("id:stop") {
		t.Fatalf("the menu is back: %v, open: %v", app.Exists("id:more"), app.Exists("id:stop"))
	}
}
