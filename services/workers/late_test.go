package workers_test

import (
	"net/http"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
)

// TestSwitchDuringRefresh turns the workers.dev address off while an answer from before that is on its way.
func TestSwitchDuringRefresh(t *testing.T) {
	s := late.New(cftest.Demo())
	app := show(t, s.Session(), 900, desktop)
	open(t, app, "acme-api", "triggers")
	app.WaitFor("id:dev-enabled", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	on := func() bool { return app.Find("id:dev-enabled").Props.Checked }
	if !on() {
		t.Fatal("the demo's address is off")
	}
	old := s.Hold(http.MethodGet, "/scripts/acme-api/subdomain")
	app.Press("id:refresh")
	old.Given()
	app.Press("id:dev-enabled")
	app.WaitUntil(wait, func() bool { return !on() && app.Enabled("id:dev-enabled") })
	old.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	if on() {
		t.Fatal("the older answer shows the address as it was before")
	}
}
