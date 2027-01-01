package kv_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
)

const wait = 5 * time.Second

func startLate(t *testing.T, s *late.Server) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return kv.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// TestChangeDuringRefresh changes keys while a list from before the change is on its way.
func TestChangeDuringRefresh(t *testing.T) {
	for name, test := range map[string]struct {
		change func(app *nsgotest.App)
		still  func(app *nsgotest.App) bool
	}{
		"delete": {func(app *nsgotest.App) {
			app.Press("id:key >> text:banner")
			app.WaitFor("id:entry-key", wait)
			app.Press("id:entry >> id:more")
			app.Press("id:delete-key")
			app.WaitFor("id:confirm-action", wait)
			app.Press("id:confirm-action")
			app.WaitForGone("id:entry-key", wait)
		}, func(app *nsgotest.App) bool { return !app.Exists("id:key >> text:banner") }},
		"add": {func(app *nsgotest.App) {
			app.Press("id:add-key")
			app.WaitFor("id:entry-name", wait)
			app.Type("id:entry-name", "alpha")
			app.Type("label:Value", "1")
			app.Press("id:save")
			app.WaitFor("id:entry-key", wait)
			app.Press("label:Back")
			app.WaitForGone("id:entry-key", wait)
		}, func(app *nsgotest.App) bool { return app.Exists("id:key >> text:alpha") }},
	} {
		t.Run(name, func(t *testing.T) {
			s := late.New(cftest.Demo())
			app := startLate(t, s)
			open(t, app, "feature-flags")
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			old := s.Hold(http.MethodGet, "/keys")
			app.Press("id:refresh")
			old.Given()
			test.change(app)
			old.Arrive()
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			if !test.still(app) {
				t.Fatalf("the older answer brought the old state back: %v", app.Texts())
			}
		})
	}
}

// TestLeaveWhileSaving gives a save up after Cloudflare did it and before it said so: the list then shows what it did.
func TestLeaveWhileSaving(t *testing.T) {
	s := late.New(cftest.Demo())
	app := startLate(t, s)
	open(t, app, "feature-flags")
	app.Press("id:add-key")
	app.WaitFor("id:entry-name", wait)
	app.Type("id:entry-name", "alpha")
	app.Type("label:Value", "1")
	save := s.Hold(http.MethodPut, "")
	app.Press("id:save")
	save.Given()
	app.Press("label:Back")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:entry-name", wait)
	app.WaitFor("id:key >> text:alpha", wait)
}

// TestChangedWhileAsking finds a newer value while the page asks about losing the changes. The button under the user's finger must not turn into one that overwrites it.
func TestChangedWhileAsking(t *testing.T) {
	s := late.New(cftest.Demo())
	c := kv.NewClient(s.Server.Session())
	id := namespace(t, c, "feature-flags")
	app := startLate(t, s)
	open(t, app, "feature-flags", "banner")
	if err := c.SetValue(t.Context(), cftest.AccountID, id, "banner", []byte("theirs")); err != nil {
		t.Fatal(err)
	}
	app.Type("label:Value", "!")
	read := s.Hold(http.MethodGet, "/values/banner")
	app.Press("id:save")
	read.Given()
	app.Press("label:Back")
	app.WaitFor("id:confirm-action >> text:Discard", wait)
	read.Arrive()
	app.WaitUntil(wait, func() bool {
		return !app.Exists("id:save") || app.Enabled("id:save") || app.Exists("text:Overwrite newer changes?")
	})
	if !app.Exists("id:confirm-action >> text:Discard") {
		t.Fatal("another question took the place of the one about leaving")
	}
	app.Press("id:confirm-cancel")
	app.WaitFor("text:Overwrite newer changes?", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)

	read = s.Hold(http.MethodGet, "/values/banner")
	app.Press("id:save")
	read.Given()
	app.Press("label:Back")
	app.WaitFor("id:confirm-action >> text:Discard", wait)
	read.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:save") })
	app.Press("id:confirm-action")
	app.WaitForGone("id:entry-key", wait)
	app.WaitForGone("id:confirm", wait)
	if e, err := c.Get(t.Context(), cftest.AccountID, id, "banner"); err != nil || string(e.Value) != "theirs" {
		t.Fatalf("the key holds %q, %v", e.Value, err)
	}
}
