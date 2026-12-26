package devices_test

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
)

// look walks through the pages, saving each.
func look(t *testing.T, app *nsgotest.App, prefix string) {
	shot := func(name string) {
		app.Advance(time.Second)
		app.Screenshot(prefix + name)
	}
	leave := func(page string) {
		app.Key("Escape")
		app.WaitForGone("id:"+page, wait)
	}
	shot("devices")
	openDevice(app, "Maya's MacBook Pro")
	shot("device")
	app.Press("id:revoke")
	app.WaitFor("id:confirm-action", wait)
	shot("revoke")
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", wait)
	leave("device-page")
	app.Press("id:tab-profiles")
	app.WaitFor("text:Engineers", wait)
	shot("profiles")
	app.Press("id:add")
	app.WaitFor("id:profile-form", wait)
	shot("profile-form")
	app.Press("id:profile-form-cancel")
	app.WaitForGone("id:profile-form", wait)
	openProfile(app, "Engineers")
	shot("profile")
	app.Press("id:split")
	app.WaitFor("text:10.20.0.0/16", wait)
	shot("split")
	app.Press("id:add-routes")
	app.WaitFor("id:routes-form", wait)
	shot("split-form")
	app.Press("id:routes-form-cancel")
	app.WaitForGone("id:routes-form", wait)
	leave("split-page")
	app.Press("id:locals")
	app.WaitFor("id:local-remove >> nth=0", wait)
	shot("local-domains")
	app.Press("text:corp")
	app.WaitFor("id:local-form", wait)
	shot("local-domain")
}

func TestLook(t *testing.T) {
	look(t, show(t, cftest.Demo().Session(), 940, core.Environment{}), "")
}

func TestLookPhone(t *testing.T) {
	look(t, show(t, cftest.Demo().Session(), 390, core.Environment{}), "phone-")
}

func TestLookDark(t *testing.T) {
	look(t, show(t, cftest.Demo().Session(), 940, core.Environment{Dark: true}), "dark-")
}

func TestLookChinese(t *testing.T) {
	look(t, show(t, cftest.Demo().Session(), 940, core.Environment{Locale: "zh-Hans"}), "zh-")
}
