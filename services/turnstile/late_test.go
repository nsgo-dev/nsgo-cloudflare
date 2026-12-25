package turnstile_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/turnstile"
)

// TestChangeDuringRefresh changes a widget while an answer from before the change is on its way. An old secret shown as the new one would lock the user's visitors out.
func TestChangeDuringRefresh(t *testing.T) {
	const wait = 5 * time.Second
	for name, test := range map[string]struct {
		change func(app *nsgotest.App)
		still  func(app *nsgotest.App, old string) bool
	}{
		"rotate": {func(app *nsgotest.App) {
			app.Press("id:more")
			app.Press("id:rotate")
			app.Press("id:rotate-form-submit")
			app.WaitForGone("id:rotate-form", wait)
		}, func(app *nsgotest.App, old string) bool {
			now := app.Find("id:secret").Text
			return strings.HasPrefix(now, "0x") && now != old
		}},
		"edit": {func(app *nsgotest.App) {
			app.Press("id:edit")
			app.Clear("id:widget-name")
			app.Type("id:widget-name", "Pay")
			app.Press("id:widget-form-submit")
			app.WaitForGone("id:widget-form", wait)
		}, func(app *nsgotest.App, _ string) bool { return app.Exists("id:widget-page >> text:Pay") }},
	} {
		t.Run(name, func(t *testing.T) {
			s := late.New(cftest.Demo())
			list, err := turnstile.NewClient(s.Server.Session()).List(t.Context(), cftest.AccountID)
			if err != nil {
				t.Fatal(err)
			}
			widget := list[0]
			app := nsgotest.Start(t, func(*core.Scope) core.Node { return turnstile.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 760),
				nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
			app.WaitFor("text:"+widget.Name, wait)
			app.Press("text:" + widget.Name)
			app.WaitUntil(wait, func() bool { return app.Exists("id:reveal") && app.Enabled("id:refresh") && app.Enabled("id:reveal") })
			app.Press("id:reveal")
			secret := app.Find("id:secret").Text
			old := s.Hold(http.MethodGet, "/"+widget.Sitekey)
			app.Press("id:refresh")
			old.Given()
			test.change(app)
			app.WaitUntil(wait, func() bool { return test.still(app, secret) })
			old.Arrive()
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			if !test.still(app, secret) {
				t.Fatalf("the older answer brought the old state back: %v", app.Texts())
			}
		})
	}
}
