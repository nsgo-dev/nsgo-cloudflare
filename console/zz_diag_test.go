package console_test

import (
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

func TestZZEscape(t *testing.T) {
	for name, enter := range map[string]bool{"typed": false, "entered": true} {
		t.Run(name, func(t *testing.T) {
			app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
			search(app, "https://dash.cloudflare.com/0123456789abcdef0123456789abcdef/x")
			app.WaitFor("role:option /do not reach/", wait)
			say := func(when string) {
				if !app.Exists("id:finder") {
					t.Errorf("%s: closed", when)
					return
				}
				v := app.Find("id:finder >> label:Go to")
				t.Errorf("%s: %q focused %v", when, v.Text, v.Focused)
			}
			say("before")
			if enter {
				app.Key("enter")
				app.Advance(time.Second)
				say("after enter")
			}
			app.Key("escape")
			app.Advance(time.Second)
			say("after escape")
			app.Key("escape")
			app.Advance(time.Second)
			say("after a second escape")
		})
	}
}

func TestZZShortcut(t *testing.T) {
	for i := range 12 {
		t.Run("", func(t *testing.T) {
			app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: slices.DeleteFunc(console.Services(), func(s console.Service) bool { return s.ID != "tokens" && s.ID != "zones" })})
			app.WaitFor("id:services", wait)
			app.Key("mod+2")
			app.WaitUntil(wait, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
			app.Key("mod+n")
			app.WaitFor("id:form-name", wait)
			app.Type("id:form-name", "Deploys")
			if i%2 == 1 {
				app.Advance(time.Second)
			}
			app.Key("mod+1")
			app.Advance(2 * time.Second)
			first := app.Exists("id:confirm")
			if !first {
				app.Key("mod+1")
				app.Advance(2 * time.Second)
			}
			t.Errorf("waited %v: first %v, then %v, field %q focused %v", i%2 == 1, first, app.Exists("id:confirm"), app.Find("id:form-name").Text, app.Find("id:form-name").Focused)
		})
	}
}
