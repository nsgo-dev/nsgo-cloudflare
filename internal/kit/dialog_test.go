package kit_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

const wait = 5 * time.Second

func start(t *testing.T, build func(cx *core.Scope) core.Node) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(cx *core.Scope) core.Node { return kit.Root(cx, build) }, nsgotest.Size(700, 600),
		nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// TestConfirmGivenUp closes a question whose request still goes: the request ends, and what comes of it leaves the next question alone.
func TestConfirmGivenUp(t *testing.T) {
	var confirm *kit.Confirm
	app := start(t, func(cx *core.Scope) core.Node { confirm = kit.NewConfirm(cx); return confirm })
	ask := func(title string, work func(ctx context.Context) error, done func()) {
		app.Post(func() { confirm.Ask(title, "", "Go", work, done) })
		app.WaitFor("text:"+title, wait)
	}
	ended, answer := make(chan struct{}), make(chan error)
	late := func(ctx context.Context) error {
		<-ctx.Done()
		ended <- struct{}{}
		return <-answer
	}
	first := false
	ask("First?", late, func() { first = true })
	app.Press("id:confirm-action")
	app.Press("id:confirm-cancel")
	select {
	case <-ended:
	case <-time.After(wait):
		t.Fatal("Cancel leaves the request running")
	}
	app.WaitFor("text:/Stopped waiting/", wait)

	second := false
	ask("Second?", func(context.Context) error { return nil }, func() { second = true })
	answer <- nil
	app.WaitUntil(wait, func() bool { return first })
	if !app.Exists("text:Second?") {
		t.Fatal("the answer to the first question closed the second")
	}
	app.Press("id:confirm-action")
	app.WaitUntil(wait, func() bool { return second })
	app.WaitForGone("id:confirm", wait)

	ask("Third?", late, nil)
	app.Press("id:confirm-action")
	app.Press("id:confirm-cancel")
	<-ended
	answer <- errors.New("the bucket is not empty")
	app.WaitFor("text:the bucket is not empty", wait)
}

// TestFormGivenUp is the same for a Form, which its page opens again itself.
func TestFormGivenUp(t *testing.T) {
	var open *core.Signal[bool]
	ended, answer, done := make(chan struct{}), make(chan error), 0
	app := start(t, func(cx *core.Scope) core.Node {
		open = core.NewSignal(cx, true)
		return kit.Form{Open: open, Title: "Form", TestID: "form", Done: func() { done++ }, Submit: func() func(ctx context.Context) error {
			return func(ctx context.Context) error {
				<-ctx.Done()
				ended <- struct{}{}
				return <-answer
			}
		}}
	})
	app.Press("id:form-submit")
	app.Press("id:form-cancel")
	select {
	case <-ended:
	case <-time.After(wait):
		t.Fatal("Cancel leaves the request running")
	}
	app.WaitForGone("id:form", wait)
	app.Post(func() { open.Set(true) })
	app.WaitFor("id:form", wait)
	answer <- nil
	app.WaitUntil(wait, func() bool { return done == 1 })
	if !app.Exists("id:form") || !app.Enabled("id:form-submit") {
		t.Fatal("the request given up holds the form opened since")
	}
}

// TestFormUnsaved keeps what a form of many fields holds: Escape and Cancel ask first.
func TestFormUnsaved(t *testing.T) {
	var open, unsaved *core.Signal[bool]
	app := start(t, func(cx *core.Scope) core.Node {
		open, unsaved = core.NewSignal(cx, true), core.NewSignal(cx, true)
		return kit.Form{Open: open, Title: "Row", TestID: "form", Unsaved: unsaved.Get, Submit: func() func(context.Context) error { return func(context.Context) error { return nil } }}
	})
	app.WaitFor("id:form", wait)
	for _, leave := range []func(){func() { app.Key("Escape") }, func() { app.Press("id:form-cancel") }} {
		leave()
		app.WaitFor("id:confirm", wait)
		app.Press("id:confirm-cancel")
		app.WaitForGone("id:confirm", wait)
		if !app.Exists("id:form") {
			t.Fatal("the form closed although the user stayed")
		}
	}
	app.Press("id:form-cancel")
	app.Press("id:confirm-action")
	app.WaitForGone("id:form", wait)
	app.Post(func() { unsaved.Set(false); open.Set(true) })
	app.WaitFor("id:form", wait)
	app.Press("id:form-cancel")
	app.WaitForGone("id:form", wait)
}

// TestFormEndsWhileAsking ends the form's request while the form asks about losing its fields: there is nothing left to ask about.
func TestFormEndsWhileAsking(t *testing.T) {
	var open *core.Signal[bool]
	answer := make(chan error)
	app := start(t, func(cx *core.Scope) core.Node {
		open = core.NewSignal(cx, true)
		return kit.Form{Open: open, Title: "Row", TestID: "form", Unsaved: func() bool { return true }, Submit: func() func(context.Context) error {
			return func(context.Context) error { return <-answer }
		}}
	})
	app.Press("id:form-submit")
	app.Press("id:form-cancel")
	app.WaitFor("id:confirm", wait)
	answer <- nil
	app.WaitForGone("id:form", wait)
	app.WaitForGone("id:confirm", wait)
}

// TestConfirmInTurn asks while another question is open: its button must not change what it does under the user's finger.
func TestConfirmInTurn(t *testing.T) {
	var confirm *kit.Confirm
	app := start(t, func(cx *core.Scope) core.Node { confirm = kit.NewConfirm(cx); return confirm })
	did := ""
	ask := func(title string) {
		app.Post(func() {
			confirm.Ask(title, "", "Go", func(context.Context) error { return nil }, func() { did += title })
		})
		app.Settle()
	}
	ask("Leave?")
	ask("Overwrite?")
	if !app.Exists("text:Leave?") {
		t.Fatal("the second question took the place of the first")
	}
	app.Press("id:confirm-cancel")
	app.WaitFor("text:Overwrite?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", wait)
	if did != "Overwrite?" {
		t.Fatalf("did %q", did)
	}
	ask("Leave?")
	ask("Overwrite?")
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", wait)
	if did != "Overwrite?Leave?" {
		t.Fatalf("did %q", did)
	}
}

// TestFormErrorShows scrolls to what went wrong when the fields are more than the window shows.
func TestFormErrorShows(t *testing.T) {
	app := start(t, func(cx *core.Scope) core.Node {
		return kit.Form{Open: core.NewSignal(cx, true), Title: "Row", TestID: "form", Fields: []core.Node{core.View{Style: core.Style{Height: core.Pt(2000)}}},
			Submit: func() func(context.Context) error {
				return func(context.Context) error { return errors.New("refused") }
			}}
	})
	app.WaitFor("id:form", wait)
	app.Press("id:form-submit")
	app.WaitFor("id:form-error", wait)
	app.WaitUntil(wait, func() bool {
		message := app.Find("id:form-error")
		scroll := message.Parent
		bottom := message.Frame.Origin.Y + message.Frame.Size.Height
		for scroll.Kind != nsgotest.KindScroll {
			bottom += scroll.Frame.Origin.Y
			scroll = scroll.Parent
		}
		return bottom > scroll.Frame.Size.Height && scroll.Offset.Y+scroll.Frame.Size.Height >= bottom
	})
}

// TestConfirmPastedName takes the name of what to delete as it is pasted, with the line break or the spaces copied along.
func TestConfirmPastedName(t *testing.T) {
	var confirm *kit.Confirm
	app := start(t, func(cx *core.Scope) core.Node { confirm = kit.NewConfirm(cx); return confirm })
	done := false
	app.Post(func() {
		confirm.AskTyped("acme-prod", "Delete?", "", "Delete", func(context.Context) error { return nil }, func() { done = true })
	})
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "acme prod")
	if app.Enabled("id:confirm-action") {
		t.Fatal("another name deletes it")
	}
	app.Clear("id:confirm-name")
	app.Type("id:confirm-name", " acme-prod ")
	if !app.Enabled("id:confirm-action") {
		t.Fatal("the name with spaces around it is refused")
	}
	app.Press("id:confirm-action")
	app.WaitUntil(wait, func() bool { return done })
}

// TestFormReload loads again what a form changes when it is given up after a request that may have been carried out, and not after a refusal, which changes nothing.
func TestFormReload(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want int
	}{
		"refused":     {&session.APIError{Status: http.StatusBadRequest}, 0},
		"unreachable": {&url.Error{Op: "Post", URL: "x", Err: &net.OpError{Op: "dial", Err: errors.New("no route")}}, 0},
		"bad gateway": {&session.APIError{Status: http.StatusBadGateway}, 1},
		"cut off":     {&url.Error{Op: "Post", URL: "x", Err: io.ErrUnexpectedEOF}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var open *core.Signal[bool]
			loaded := 0
			app := start(t, func(cx *core.Scope) core.Node {
				open = core.NewSignal(cx, true)
				return kit.Form{Open: open, Title: "Add", TestID: "form", Submit: func() func(context.Context) error { return func(context.Context) error { return c.err } }, Reload: func() { loaded++ }}
			})
			for range 2 {
				app.WaitFor("id:form-submit", wait)
				app.Press("id:form-submit")
				app.WaitFor("id:form-error", wait)
				app.Press("id:form-cancel")
				app.WaitForGone("id:form", wait)
				app.Post(func() { open.Set(true) })
				app.WaitFor("id:form-cancel", wait)
				app.Press("id:form-cancel")
				app.WaitForGone("id:form", wait)
				app.Post(func() { open.Set(true) })
			}
			if loaded != 2*c.want {
				t.Errorf("loaded %d times in two rounds, not %d", loaded, 2*c.want)
			}
		})
	}
}
