package firewall_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const wait = 5 * time.Second

// entrypoint ends the path that the custom rules are read from.
const entrypoint = "/phases/http_request_firewall_custom/entrypoint"

func showLate(t *testing.T, s *session.Session) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return firewall.View{Session: s, ZoneID: cftest.ZoneID} }, nsgotest.Size(1000, 760),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// TestChangeDuringRefresh changes a rule while an answer from before the change is on its way, which must not bring the old state back.
func TestChangeDuringRefresh(t *testing.T) {
	for name, test := range map[string]struct {
		change func(app *nsgotest.App, row string)
		// still reports whether the change shows, in the row and the numbers of the rows.
		still func(app *nsgotest.App, row string) bool
	}{
		"delete": {func(app *nsgotest.App, row string) {
			app.Press(row + " >> id:rule-menu")
			app.Press("id:rule-delete")
			app.WaitFor("id:confirm-action", wait)
			app.Press("id:confirm-action")
		}, func(app *nsgotest.App, row string) bool { return !app.Exists(row) }},
		"move": {func(app *nsgotest.App, row string) {
			app.Press(row + " >> id:rule-menu")
			app.Press("id:rule-down")
		}, func(app *nsgotest.App, row string) bool { return app.Exists(row + " >> text:/^2$/") }},
		"switch": {func(app *nsgotest.App, row string) {
			app.Press(row + " >> id:rule-enabled")
			app.WaitUntil(wait, func() bool { return app.Enabled(row + " >> id:rule-enabled") })
		}, func(app *nsgotest.App, row string) bool { return !app.Find(row + " >> id:rule-enabled").Props.Checked }},
		"save": {func(app *nsgotest.App, row string) {
			app.Press("text:Uptime checks")
			app.WaitFor("id:rule-page", wait)
			app.Type("id:form-name", " today")
			app.Press("id:form-save")
			app.WaitForGone("id:rule-page", wait)
		}, func(app *nsgotest.App, row string) bool { return app.Exists("text:Uptime checks today") }},
	} {
		t.Run(name, func(t *testing.T) {
			s := late.New(cftest.Demo())
			app := showLate(t, s.Session())
			app.WaitFor("text:Uptime checks", wait)
			row := "id:rule-" + rules(t, s.Server, cftest.ZoneID).Rules[0].ID
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			old := s.Hold(http.MethodGet, entrypoint)
			app.Press("id:refresh")
			old.Given()
			test.change(app, row)
			app.WaitUntil(wait, func() bool { return test.still(app, row) })
			old.Arrive()
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			if !test.still(app, row) {
				t.Fatal("the older answer brought the old state back")
			}
		})
	}
}

// TestSavedWhileAsking ends a save while the form asks something, which goes away with it: over the list, its button would leave one page too many or delete what was just saved.
func TestSavedWhileAsking(t *testing.T) {
	for name, button := range map[string]string{"discard": "label:Back", "delete": "id:form-delete"} {
		t.Run(name, func(t *testing.T) {
			s := late.New(cftest.Demo())
			app := showLate(t, s.Session())
			app.WaitFor("text:Uptime checks", wait)
			app.Press("text:Uptime checks")
			app.WaitFor("id:rule-page", wait)
			app.Type("id:form-name", " today")
			save := s.Hold(http.MethodPatch, "")
			app.Press("id:form-save")
			save.Given()
			app.Press(button)
			app.WaitFor("id:confirm-action", wait)
			save.Arrive()
			app.WaitForGone("id:rule-page", wait)
			app.WaitForGone("id:confirm-action", wait)
			app.WaitFor("text:Uptime checks today", wait)
		})
	}
}

// TestLeaveWhileSaving gives a save up after Cloudflare did it and before it said so: the rules then show what it did.
func TestLeaveWhileSaving(t *testing.T) {
	s := late.New(cftest.Demo())
	app := showLate(t, s.Session())
	app.WaitFor("text:Uptime checks", wait)
	app.Press("text:Uptime checks")
	app.WaitFor("id:rule-page", wait)
	app.Type("id:form-name", " today")
	save := s.Hold(http.MethodPatch, "")
	app.Press("id:form-save")
	save.Given()
	app.Press("label:Back")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:rule-page", wait)
	app.WaitFor("text:Uptime checks today", wait)
}
