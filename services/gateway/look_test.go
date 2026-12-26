package gateway_test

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
	app.WaitFor("text:Safe search for guests", wait)
	shot("policies")
	app.Press("text:No file sharing for contractors")
	app.WaitFor("id:condition >> text:Dropbox", wait)
	shot("policy-form")
	leave("policy-form")
	app.Press("text:Security threats")
	app.WaitFor("id:policy-reason", wait)
	shot("policy-block")
	leave("policy-form")
	app.Press("text:Archives and odd records")
	app.WaitFor("id:expression", wait)
	shot("policy-expression")
	leave("policy-form")
	app.Press("id:tab-network")
	app.WaitFor("text:Production SSH", wait)
	shot("network")
	app.Press("text:Production SSH")
	app.WaitFor("id:policy-info", wait)
	shot("network-policy")
	app.Press("id:policy-info-close")
	app.WaitForGone("id:policy-info", wait)
	app.Press("id:tab-http")
	app.WaitFor("text:Isolate unknown sites", wait)
	shot("http")
	open(app, "locations", "Berlin office", "location-page")
	app.WaitFor("id:addresses", wait)
	shot("location")
	app.Press("id:edit")
	app.WaitFor("id:location-form", wait)
	shot("location-form")
	leave("location-form")
	leave("location-page")
	shot("locations")
	app.Press("id:tab-lists")
	app.WaitFor("text:Office networks", wait)
	shot("lists")
	app.Press("id:add")
	app.WaitFor("id:list-form", wait)
	shot("list-form")
	app.Press("id:list-form-cancel")
	app.WaitForGone("id:list-form", wait)
	app.Press("text:Blocked domains")
	app.WaitFor("text:free-gifts.example.org", wait)
	shot("list")
	app.Press("id:add-entries")
	app.WaitFor("id:entries-form", wait)
	shot("entries-form")
	app.Press("id:entries-form-cancel")
	app.WaitForGone("id:entries-form", wait)
	leave("list-page")
	app.Press("id:tab-activity")
	app.WaitFor("id:rank-1", wait)
	app.WaitFor("id:chart", wait)
	shot("activity")
	app.Press("id:by-policy")
	app.WaitFor("id:ranking >> text:Wiki inside", wait)
	app.ScrollIntoView("id:rank-5")
	shot("activity-policies")
	app.Press("id:by-decision")
	app.WaitForGone("id:ranking >> text:Wiki inside", wait)
	shot("activity-decisions")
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
