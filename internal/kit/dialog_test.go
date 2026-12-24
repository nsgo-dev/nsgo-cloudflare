package kit_test

import (
	"context"
	"errors"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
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
