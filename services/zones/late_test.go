package zones_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
)

// TestPauseDuringRefresh pauses a website while an answer from before that is on its way.
func TestPauseDuringRefresh(t *testing.T) {
	const wait = 5 * time.Second
	s := late.New(cftest.Demo())
	app := show(t, zones.View{Session: s.Session(), AccountID: cftest.AccountID}, 900)
	open(t, app, "")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	old := s.Hold(http.MethodGet, "/zones/"+cftest.ZoneID)
	app.Press("id:refresh")
	old.Given()
	app.Press("id:pause")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("text:Paused", wait)
	old.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	if !app.Exists("text:Paused") {
		t.Fatal("the older answer shows the website as it was before")
	}
}

// TestSpeedTestBeforeRegions opens the dialog before the regions are there: it has the first of them once they are, or its button would stay off.
func TestSpeedTestBeforeRegions(t *testing.T) {
	const wait = 5 * time.Second
	s := late.New(cftest.Demo())
	regions := s.Hold(http.MethodGet, "/speed_api/availabilities")
	app := show(t, zones.SpeedTests{Session: s.Session(), AccountID: cftest.AccountID, ZoneID: cftest.ZoneID, ZoneName: "example.com"}, 900)
	regions.Given()
	app.WaitFor("id:add", wait)
	app.Press("id:add")
	app.WaitFor("id:speed-address", wait)
	app.Type("id:speed-address", "example.com/pricing")
	if app.Enabled("id:speed-form-submit") {
		t.Fatal("a test without a region can start")
	}
	regions.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:speed-form-submit") })
}
