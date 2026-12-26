package console_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// readOnly is a session of s that may change nothing.
func readOnly(s *cftest.Server) *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: s}, ReadOnly: true})
}

// refused is how the views say that a request was kept back.
const refused = "text:/Read-only: nothing can be changed here/"

// TestReadOnly reads every service with a session that may change nothing: each loads all it shows, and offers nothing new.
func TestReadOnly(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		app := start(t, width, console.View{Session: readOnly(cftest.Demo()), Services: console.Services()})
		for _, s := range console.Services() {
			app.WaitFor("id:service-"+s.ID, wait)
			app.Press("id:service-" + s.ID)
			app.Advance(time.Second)
			app.WaitUntil(wait, func() bool { return app.Exists("id:refresh") && app.Enabled("id:refresh") })
			if app.Exists("id:failure") || app.Exists(refused) {
				t.Errorf("%s at %v does not load", s.ID, width)
			}
			if bound(app, "n") {
				t.Errorf("%s at %v offers something new", s.ID, width)
			}
			if width < 720 {
				app.Press("id:leave")
				app.Advance(time.Second)
			}
		}
	}
}

// TestReadOnlyPages opens the pages inside each service, which load without a request that is kept back.
func TestReadOnlyPages(t *testing.T) {
	headless(t)
	// These are buttons that add something, which are not there.
	gone := []string{"id:add", "id:invite"}
	added := []string{"id:add-", "id:upload", "id:add"}
	for _, p := range places {
		if slices.Contains(gone, p.open) || slices.ContainsFunc(p.before, func(step string) bool { return slices.Contains(gone, step) }) {
			continue
		}
		t.Run(p.service+" "+p.name, func(t *testing.T) {
			t.Parallel()
			app := readOnlyService(t, p.service)
			walk(app, p.before...)
			if p.open != "" {
				walk(app, p.open)
			}
			app.WaitForGone("id:loading", wait)
			if !slices.ContainsFunc(added, func(id string) bool { return strings.HasPrefix(p.has, id) }) {
				app.WaitFor(p.has, wait)
			}
			if app.Exists("id:failure") || app.Exists(refused) {
				t.Error("it does not load")
			}
		})
	}
}

// TestReadOnlyForms opens the forms that change nothing at Cloudflare, which work as ever.
func TestReadOnlyForms(t *testing.T) {
	headless(t)
	for _, f := range []struct {
		service string
		before  []string
		form    string
	}{
		{"zones", []string{zone, "id:page-firewall", "text:Events", "id:filter"}, "filter-form"},
		{"d1", []string{"text:acme-prod", "id:table-users", "id:filter"}, "filter-form"},
		{"kv", []string{"text:feature-flags", "id:more", "id:export"}, "export-form"},
		{"r2", []string{"id:bucket-acme-assets", "id:more", "id:go-to"}, "go-form"},
		{"r2", []string{"id:bucket-acme-assets", "id:object-robots.txt", "id:object-link"}, "link-form"},
	} {
		t.Run(f.service+" "+f.form, func(t *testing.T) {
			t.Parallel()
			app := readOnlyService(t, f.service)
			walk(app, f.before...)
			app.WaitFor("id:"+f.form+"-submit", wait)
			if app.Exists("id:" + f.form + "-read-only") {
				t.Error("it says that it changes something")
			}
		})
	}
}

// readOnlyService shows a service alone in a session that only reads: a console's sidebar would leave less room than the steps are for.
func readOnlyService(t *testing.T, id string) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.ReadOnlyKey.Provide(cx, true)
		service := slices.IndexFunc(console.Services(), func(s console.Service) bool { return s.ID == id })
		return console.Services()[service].View(readOnly(cftest.Demo()), session.Account{ID: cftest.AccountID, Name: "Acme Labs"})
	}, nsgotest.Size(1100, 900), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// TestReadOnlyRecord opens a DNS record, whose form shows it and only closes.
func TestReadOnlyRecord(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		s := cftest.Demo()
		app := start(t, width, console.View{Session: readOnly(s), Services: console.Services()})
		if width < 720 {
			walk(app, "id:service-zones")
		}
		walk(app, zone, "id:page-dns", "text:/192.0.2.24/")
		app.WaitFor("id:record-form-read-only", wait)
		if app.Exists("id:record-form-submit") {
			t.Error("the record can be saved")
		}
		app.Press("id:record-form >> role:button Close")
		app.WaitForGone("id:record-form", wait)
	}
}

// TestReadOnlySignIn asks a user whose session will only read for no more than that.
func TestReadOnlySignIn(t *testing.T) {
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return console.SignIn{Config: session.Config{ReadOnly: true}} }, nsgotest.Size(700, 700), nsgotest.Locale("en-US"))
	app.WaitFor("id:create-read-token", wait)
	if app.Exists("id:create-token") {
		t.Error("it offers a token that writes")
	}
}
