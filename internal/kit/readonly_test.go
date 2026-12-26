package kit_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// readOnly starts build where nothing may be changed.
func readOnly(t *testing.T, locale string, build func(cx *core.Scope) core.Node) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.ReadOnlyKey.Provide(cx, true)
		return kit.Root(cx, build)
	}, nsgotest.Size(360, 640), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: locale}))
}

// TestReadOnlyNew leaves out the page's button that adds something, and its shortcut and menu item with it.
func TestReadOnlyNew(t *testing.T) {
	p := &commandPages{menu: true}
	app := readOnly(t, "en-US", func(*core.Scope) core.Node { return p })
	app.WaitFor("text:First", wait)
	app.Key("mod+n")
	app.Key("mod+r")
	if got := p.take(); app.Exists("text:Add") || !slices.Equal(got, []string{"refresh 1"}) {
		t.Errorf("Add is there: %v; the keys ran %q", app.Exists("text:Add"), got)
	}
	do(app, func() {
		if p.commands.Can(kit.CommandNew) || !p.commands.Can(kit.CommandRefresh) {
			t.Error("the menu offers New, or no Refresh")
		}
	})
}

// TestReadOnlyForm shows what a form holds without a way to send it, and leaves one that only reads as it is.
func TestReadOnlyForm(t *testing.T) {
	for locale, words := range map[string][2]string{"en-US": {"Read-only: nothing can be changed here.", "Close"}, "zh-Hans": {"当前为只读，不能更改任何内容。", "关闭"}} {
		sent := 0
		var open, reads *core.Signal[bool]
		app := readOnly(t, locale, func(cx *core.Scope) core.Node {
			open, reads = core.NewSignal(cx, true), core.NewSignal(cx, false)
			name := core.NewSignal(cx, "greeting")
			submit := func() func(context.Context) error {
				sent++
				return func(context.Context) error { return nil }
			}
			unsaved := func() bool { return name.Get() != "greeting" }
			return core.Group{
				kit.Form{Open: open, Title: "Row", TestID: "row", Unsaved: unsaved, Submit: submit, Danger: ui.Button{Text: "Delete", TestID: "row-delete"},
					Fields: []core.Node{kit.TextField("Name", name, ui.Input{TestID: "name"})}},
				kit.Form{Open: reads, Title: "Filter", TestID: "filter", Reads: true, Submit: submit},
			}
		})
		app.WaitFor("text:"+words[0], wait)
		if app.Exists("id:row-submit") || app.Exists("id:row-delete") {
			t.Error("the form offers to change the row")
		}
		app.Type("id:name", "hello")
		app.Submit("id:name")
		if sent != 0 {
			t.Error("Return sent the form")
		}
		// What cannot be saved is not lost either, so nothing is asked.
		app.Press("id:row >> role:button " + words[1])
		app.WaitForGone("id:row", wait)
		do(app, func() { reads.Set(true) })
		app.Press("id:filter-submit")
		app.WaitForGone("id:filter", wait)
		if sent != 1 {
			t.Errorf("the form that reads was sent %d times", sent)
		}
	}
}

// TestReadOnlyConfirm keeps back what makes the user type a name, and lets any other question be answered: the session refuses its request, and the question says so.
func TestReadOnlyConfirm(t *testing.T) {
	var confirm *kit.Confirm
	s := session.New(session.Credentials{Token: "t"}, session.Config{ReadOnly: true})
	app := readOnly(t, "en-US", func(cx *core.Scope) core.Node { confirm = kit.NewConfirm(cx); return confirm })
	remove := func(ctx context.Context) error {
		return s.JSON(ctx, http.MethodDelete, "zones/z", nil, nil, nil)
	}
	app.Post(func() { confirm.AskTyped("acme", "Delete?", "", "Delete", remove, nil) })
	app.WaitFor("id:confirm-read-only", wait)
	if app.Enabled("id:confirm-action") || app.Exists("id:confirm-name") {
		t.Error("the name can be typed, or the action pressed")
	}
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)
	app.Post(func() { confirm.Ask("Turn off?", "", "Turn off", remove, nil) })
	app.WaitFor("text:Turn off?", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", wait)
	if !app.Exists("text:Read-only: nothing can be changed here.") {
		t.Error("the question does not say why nothing was changed")
	}
	left := false
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)
	app.Post(func() {
		confirm.Ask("Discard?", "", "Discard", func(context.Context) error { return nil }, func() { left = true })
	})
	app.WaitFor("text:Discard?", wait)
	app.Press("id:confirm-action")
	app.WaitUntil(wait, func() bool { return left })
}
