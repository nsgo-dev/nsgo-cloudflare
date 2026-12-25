package console_test

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func holds(app *nsgotest.App, cond func() bool) bool {
	for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		app.Settle()
		if cond() {
			return true
		}
	}
	return false
}

func TestZZLeaver(t *testing.T) {
	for _, c := range []struct {
		name                              string
		pressFirst, askFirst, last, sleep bool
	}{{name: "plain"}, {name: "as the test", askFirst: true}, {name: "press first", pressFirst: true}, {name: "leaver last", last: true}, {name: "sleep", sleep: true}} {
		t.Run(c.name, func(t *testing.T) {
			var unsaved *core.Signal[bool]
			var leaver *console.Leaver
			left := 0
			services := own()
			services[0].View = func(_ *session.Session, a session.Account) core.Node {
				return editing{account: a.Name, unsaved: &unsaved}
			}
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				leaver = console.NewLeaver(cx)
				v := console.View{Session: cftest.Demo().Session(), Services: services}
				if c.last {
					return core.Group{v, leaver}
				}
				return core.Group{leaver, v}
			}, nsgotest.Size(1000, 700))
			app.WaitFor("text:Editing for Acme Labs", 5*time.Second)
			ask := func() { app.Post(func() { leaver.Ask(func() { left++ }) }) }
			if c.askFirst {
				ask()
				app.WaitUntil(5*time.Second, func() bool { return left == 1 })
				left = 0
			}
			if c.pressFirst {
				app.Press("id:service-one")
			}
			app.Post(func() { unsaved.Set(true) })
			app.WaitFor("text:Editing for Acme Labs, unsaved", 5*time.Second)
			ask()
			app.WaitFor("id:confirm", 5*time.Second)
			if c.sleep {
				time.Sleep(time.Second)
				app.Settle()
			}
			for i := 1; i <= 3; i++ {
				app.Press("id:confirm-action")
				ok := holds(app, func() bool { return left == 1 })
				t.Errorf("RESULT %s: press %d, left %d, held %v, dialog %v", c.name, i, left, ok, app.Exists("id:confirm"))
				if ok {
					break
				}
			}
		})
	}
}

func TestZZDialog(t *testing.T) {
	for _, c := range []struct {
		name              string
		pressFirst, plain bool
	}{{name: "dialog"}, {name: "dialog, press first", pressFirst: true}, {name: "button alone", plain: true}} {
		t.Run(c.name, func(t *testing.T) {
			var open *core.Signal[bool]
			presses, others := 0, 0
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				open = core.NewSignal(cx, false)
				yes := ui.Button{Text: "Leave", OnPress: func() { presses++ }, TestID: "yes"}
				return core.Group{
					ui.Dialog{Open: open.Get, OnOpenChange: func(bool, base.Reason) {}, Title: "Leave?", TestID: "dialog", Footer: []core.Node{ui.Button{Text: "Cancel", TestID: "no"}, yes}},
					core.VStack(core.Style{Width: core.Pt(1000), Height: core.Pt(700)}, ui.Button{Text: "Other", OnPress: func() { others++ }, TestID: "other"}),
				}
			}, nsgotest.Size(1000, 700))
			app.WaitFor("id:other", 5*time.Second)
			if c.pressFirst || c.plain {
				app.Press("id:other")
				app.Settle()
				t.Errorf("RESULT %s: other %d", c.name, others)
			}
			if c.plain {
				return
			}
			app.Post(func() { open.Set(true) })
			app.WaitFor("id:dialog", 5*time.Second)
			for i := 1; i <= 3; i++ {
				app.Press("id:yes")
				ok := holds(app, func() bool { return presses > 0 })
				t.Errorf("RESULT %s: press %d, presses %d, held %v", c.name, i, presses, ok)
				if ok {
					break
				}
			}
		})
	}
}
