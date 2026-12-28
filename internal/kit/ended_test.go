package kit_test

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// TestTellEnd tells how a task and a form ended, and nothing of what the user gave up.
func TestTellEnd(t *testing.T) {
	var told []string
	var task *kit.Task
	var open *core.Signal[bool]
	answer := make(chan error)
	var pends atomic.Int32
	pending := func(ctx context.Context) error {
		pends.Add(1)
		defer pends.Add(-1)
		select {
		case err := <-answer:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.ProvideWatch(cx, &kit.Watch{Tell: func(e kit.Ended) { told = append(told, e.ID+": "+e.Title+" "+e.Detail) }, Away: func() bool { return false }})
		return kit.Root(cx, func(cx *core.Scope) core.Node {
			task, open = kit.NewTask(cx), core.NewSignal(cx, false)
			task.Ends = kit.TellEnd(cx, kit.Exporting, func() string { return "acme.sql" })
			return core.View{Style: ui.FillRest, Children: []core.Node{kit.Form{Open: open, Title: "Import", TestID: "form", Ends: kit.TellEnd(cx, kit.Importing, func() string { return "keys.json" }), Submit: func() func(context.Context) error { return pending }}}}
		})
	}, nsgotest.Size(700, 600), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	hears := func(want ...string) {
		t.Helper()
		app.WaitUntil(wait, func() bool { return len(told) >= len(want) })
		if !slices.Equal(told, want) {
			t.Fatalf("told %q, want %q", told, want)
		}
		told = nil
	}
	run := func() {
		app.Post(func() { task.RunQuiet(pending, nil) })
		app.Settle()
	}
	run()
	answer <- nil
	hears("export/acme.sql: Export of acme.sql finished ")
	run()
	answer <- errors.New("the disk is full")
	hears("export/acme.sql: Export of acme.sql failed the disk is full")
	run()
	// What was given up could still take the next answer until it has ended.
	app.WaitUntil(wait, func() bool { return pends.Load() == 1 })
	app.Post(func() { task.Stop() })
	app.WaitUntil(wait, func() bool { return pends.Load() == 0 })

	app.Post(func() { open.Set(true) })
	app.WaitFor("id:form-submit", wait)
	app.Press("id:form-submit")
	answer <- nil
	hears("import/keys.json: Import of keys.json finished ")
}

// TestWhileAway works only while nobody looks.
func TestWhileAway(t *testing.T) {
	n := 0
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.ProvideWatch(cx, &kit.Watch{Tell: func(kit.Ended) {}, Away: func() bool { return cx.Env().Lifecycle() != core.LifecycleActive }})
		return kit.Root(cx, func(cx *core.Scope) core.Node {
			kit.WhileAway(cx, time.Minute, func() { n++ })
			return core.View{Style: ui.FillRest}
		})
	}, nsgotest.Size(700, 600), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.Advance(5 * time.Minute)
	if n != 0 {
		t.Fatalf("it works %d times while the user looks", n)
	}
	lifecycle(app, core.LifecycleInactive)
	for range 3 {
		app.Advance(time.Minute)
	}
	if n != 3 {
		t.Errorf("it works %d times in three minutes away", n)
	}
	lifecycle(app, core.LifecycleActive)
	app.Advance(5 * time.Minute)
	if n != 3 {
		t.Error("it goes on once the user is back")
	}
}
