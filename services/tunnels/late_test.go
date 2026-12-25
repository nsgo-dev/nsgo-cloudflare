package tunnels_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
)

// TestChangeDuringRefresh changes the hostnames while an answer from before the change is on its way, which must not bring the old ones back.
func TestChangeDuringRefresh(t *testing.T) {
	const wait = 5 * time.Second
	const row = "id:hostname-git.example.com"
	for name, test := range map[string]struct {
		change func(app *nsgotest.App)
		still  func(app *nsgotest.App) bool
	}{
		"add": {func(app *nsgotest.App) {
			app.Press("id:add-hostname")
			app.Type("id:host-name", "shop.example.com")
			app.Type("id:host-address", "localhost:9443")
			app.WaitFor("id:host-dns", wait)
			app.Press("id:host-form-submit")
			app.WaitForGone("id:host-form", wait)
		}, func(app *nsgotest.App) bool { return app.Exists("id:hostname-shop.example.com") }},
		"catch-all": {func(app *nsgotest.App) {
			app.Press("text:http_status:404")
			app.WaitFor("id:host-address", wait)
			app.Clear("id:host-address")
			app.Type("id:host-address", "410")
			app.Press("id:host-form-submit")
			app.WaitForGone("id:host-form", wait)
		}, func(app *nsgotest.App) bool { return app.Exists("text:http_status:410") }},
		"move": {func(app *nsgotest.App) {
			app.Press(row + " >> id:hostname-menu")
			app.Press("id:hostname-down")
		}, func(app *nsgotest.App) bool {
			return app.Find(row).WindowFrame().Origin.Y > app.Find("id:hostname-*.preview.example.com").WindowFrame().Origin.Y
		}},
		"remove": {func(app *nsgotest.App) {
			app.Press(row + " >> id:hostname-menu")
			app.Press("id:hostname-delete")
			app.WaitFor("id:confirm-action", wait)
			app.Press("id:confirm-action")
		}, func(app *nsgotest.App) bool { return !app.Exists(row) }},
	} {
		t.Run(name, func(t *testing.T) {
			s := late.New(cftest.Demo())
			app := nsgotest.Start(t, func(*core.Scope) core.Node { return tunnels.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 700),
				nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
			app.WaitFor("text:office-gateway", wait)
			app.Press("text:office-gateway")
			app.WaitFor(row, wait)
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			old := s.Hold(http.MethodGet, "/configurations")
			app.Press("id:refresh")
			old.Given()
			test.change(app)
			app.WaitUntil(wait, func() bool { return test.still(app) })
			old.Arrive()
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			if !test.still(app) {
				t.Fatalf("the older answer brought the old state back: %v", app.Texts())
			}
		})
	}
}
