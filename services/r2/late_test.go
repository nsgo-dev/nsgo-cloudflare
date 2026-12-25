package r2_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
)

// TestLeaveWhileSavingRules gives a save up after Cloudflare did it and before it said so: the settings then show what it did.
func TestLeaveWhileSavingRules(t *testing.T) {
	const wait = 5 * time.Second
	s := late.New(cftest.Demo())
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return r2.View{Session: s.Session(), AccountID: account} }, nsgotest.Size(900, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:bucket-acme-assets", wait)
	app.Press("id:bucket-acme-assets")
	app.WaitFor("id:object-index.html", wait)
	app.Press("id:settings")
	app.WaitFor("text:Expire temporary files", wait)
	app.ScrollIntoView("id:edit-lifecycle")
	app.Press("id:edit-lifecycle")
	app.WaitFor("id:rules-json", wait)
	app.Press("id:add-rule")
	save := s.Hold(http.MethodPut, "/lifecycle")
	app.Press("id:save-rules")
	save.Given()
	app.Press("label:Back")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:rules-page", wait)
	app.WaitFor("text:New rule", wait)
}
