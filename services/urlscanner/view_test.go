package urlscanner_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/urlscanner"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait    = 10 * time.Second
	back    = "label:/^(Back|返回)$/"
	parcels = "id:scan >> label:/^http:..acme-parcels.example/"
	shop    = "id:scan >> label:/^https:..shop.example.com/"
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return urlscanner.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

// TestScanAddress scans an address, unlisted unless the user says otherwise, and follows it to its report.
func TestScanAddress(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(shop, wait)
	app.Press("id:add")
	app.WaitFor("id:scan-form", wait)
	app.WaitFor("text:/Only people with the scan's ID/", wait)
	app.Press("id:scan-public")
	app.WaitFor("text:/Everyone can find the scan/", wait)
	app.Press("id:scan-form-cancel")
	app.WaitForGone("id:scan-form", wait)
	app.Press("id:add")
	app.WaitFor("text:/Only people with the scan's ID/", wait)
	app.Type("id:scan-address", "not one")
	if app.Enabled("id:scan-form-submit") {
		t.Fatal("what is no address can be scanned")
	}
	app.Clear("id:scan-address")
	app.Type("id:scan-address", "example.org")
	app.Press("id:scan-form-submit")
	app.WaitForGone("id:scan-form", wait)
	app.WaitFor("id:scanning", wait)
	app.Press(back)
	app.WaitForGone("id:report-page", wait)
	app.WaitFor("id:scan >> label:/^https:..example.org.*Scanning/", wait)
	app.Press("id:scan >> label:/^https:..example.org/")
	app.WaitUntil(2*time.Minute, func() bool { return app.Exists("id:submitted") })
	app.WaitFor("id:picture", wait)
	app.WaitFor("id:report-page >> text:Unlisted", wait)
	app.Press(back)
	app.WaitForGone("id:report-page", wait)
	app.WaitFor("id:scan >> label:/^https:..example.org.*Not flagged/", wait)
}

// TestVerdict claims no more in the list than Cloudflare says there: only the report knows whether anything judged the site.
func TestVerdict(t *testing.T) {
	s := cftest.Demo()
	judged := false
	s.Handle("GET /accounts/{account}/urlscanner/v2/result/{id}", func(r *cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(fmt.Sprintf(`{"task":{"uuid":"%s","url":"https://shop.example.com/","success":true},"verdicts":{"overall":{"malicious":false,"hasVerdicts":%v}}}`, r.PathValue("id"), judged)))
	})
	app := start(t, s.Session(), 900, "en-US", false)
	for _, says := range []string{"No verdict", "No threats"} {
		app.WaitFor("id:scan >> label:/^https:..shop.example.com.*Not flagged/", wait)
		app.Press(shop)
		app.WaitFor("id:report-page >> text:"+says, wait)
		app.Press(back)
		app.WaitForGone("id:report-page", wait)
		judged = true
	}
}

// TestName scans a site by a name that is not ASCII as browsers do.
func TestName(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(shop, wait)
	app.Press("id:add")
	app.WaitFor("id:scan-form", wait)
	app.Type("id:scan-address", "bücher.example")
	app.Press("id:scan-form-submit")
	app.WaitFor("id:scanning", wait)
	app.WaitFor("text:https://xn--bcher-kva.example", wait)
}

// TestScanAgain goes on asking for a scan once the user refreshes after a failure, and tells the list when a refresh is what brings the report.
func TestScanAgain(t *testing.T) {
	s := cftest.Demo()
	asked, there := 0, 4
	s.Handle("GET /accounts/{account}/urlscanner/v2/result/{id}", func(r *cftest.Request) cftest.Response {
		switch asked++; {
		case asked == 2 && there > 2:
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		case asked < there:
			return cftest.Refuse(http.StatusNotFound, 404, "Scan not found")
		}
		return cftest.Raw("application/json", []byte(`{"task":{"uuid":"`+r.PathValue("id")+`","url":"https://example.org/","success":true}}`))
	})
	app := start(t, s.Session(), 900, "en-US", false)
	scan := func() {
		app.WaitFor("id:add", wait)
		app.Press("id:add")
		app.WaitFor("id:scan-form", wait)
		app.Clear("id:scan-address")
		app.Type("id:scan-address", "example.org")
		app.Press("id:scan-form-submit")
		app.WaitFor("id:scanning", wait)
	}
	scan()
	app.WaitUntil(time.Minute, func() bool { return asked >= 2 })
	app.Advance(time.Second)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:report-page >> id:refresh") })
	app.Press("id:report-page >> id:refresh")
	app.WaitUntil(time.Minute, func() bool { return app.Exists("id:submitted") })
	app.Press("id:report-page >> " + back)
	app.WaitForGone("id:report-page", wait)

	asked, there = 0, 2
	lists := func() (n int) {
		for _, r := range s.Requests() {
			if strings.Contains(r, "/urlscanner/v2/search") {
				n++
			}
		}
		return n
	}
	scan()
	before := lists()
	app.WaitUntil(wait, func() bool { return asked == 1 })
	app.WaitUntil(wait, func() bool { return app.Enabled("id:report-page >> id:refresh") })
	app.Press("id:report-page >> id:refresh")
	app.WaitFor("id:submitted", wait)
	app.WaitUntil(wait, func() bool { return lists() > before })
}

// TestReport reads a scan that found something: where it led, what is wrong with it, and what it loaded.
func TestReport(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(parcels, wait)
	app.Press(parcels)
	app.WaitFor("id:report-page >> text:Malicious", wait)
	app.WaitFor("text:Phishing, Credential Harvester", wait)
	app.WaitFor("text:https://login.acme-parcels.example/verify", wait)
	app.ScrollIntoView("id:certificates")
	app.WaitFor("text:/^WE1 · valid until/", wait)
	app.ScrollIntoView("id:requests")
	app.Press("id:requests")
	app.WaitFor("id:requests-page", wait)
	app.WaitFor("id:request >> text:/favicon.ico/", wait)
	app.Type("id:requests-page >> id:search", "session")
	app.WaitForGone("id:request >> text:/favicon.ico/", wait)
	app.WaitFor("id:request >> text:401", wait)
	app.Press("id:requests-page >> " + back)
	app.WaitForGone("id:requests-page", wait)
	app.Press("id:report-page >> id:more")
	app.Press("id:open-report")
	if len(app.OpenedURLs) != 1 {
		t.Fatalf("opened %v", app.OpenedURLs)
	}
	app.Press("id:again")
	app.WaitFor("id:scan-form", wait)
	if got := app.Find("id:scan-address").Text; got != "http://acme-parcels.example/track?id=8841" {
		t.Errorf("the form scans %q", got)
	}
}

// TestFailedScan says that a page did not open.
func TestFailedScan(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor("id:scan >> label:/old-campaign.*No verdict/", wait)
	app.Press("id:scan >> label:/old-campaign/")
	app.WaitFor("id:failed", wait)
	app.WaitFor("text:No verdict", wait)
	if app.Exists("id:picture") || app.Exists("id:requests") {
		t.Error("it shows what a page that did not open cannot have")
	}
}

// TestFind opens a scan by its ID.
func TestFind(t *testing.T) {
	s := cftest.Demo()
	all, err := urlscanner.NewClient(s.Session()).Scans(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(shop, wait)
	app.Press("id:more")
	app.Press("id:find")
	app.WaitFor("id:find-form", wait)
	app.Type("id:find-id", "nothing")
	app.Press("id:find-form-submit")
	app.WaitFor("text:/No finished scan has this ID/", wait)
	app.Clear("id:find-id")
	app.Type("id:find-id", all[2].ID)
	app.Press("id:find-form-submit")
	app.WaitForGone("id:find-form", wait)
	app.WaitFor("id:report-page >> text:Invoice 2026-118", wait)
}

func TestFilterAndFailure(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(shop, wait)
	app.Type("id:search", "parcels")
	app.WaitForGone(shop, wait)
	app.WaitFor(parcels, wait)
	app.Clear("id:search")
	app.WaitFor(shop, wait)
	// The Free plan has no unlisted scans.
	s.Handle("POST /accounts/{account}/urlscanner/v2/scan", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 403, "Unlisted scans are not available on your plan")
	})
	app.Press("id:add")
	app.WaitFor("id:scan-form", wait)
	app.Type("id:scan-address", "https://example.org")
	app.Press("id:scan-form-submit")
	app.WaitFor("id:scan-form-error", wait)
	app.WaitFor("text:/Unlisted scans are not available/", wait)
	app.Press("id:scan-form-cancel")
	app.WaitForGone("id:scan-form", wait)
	s.Handle("GET /accounts/{account}/urlscanner/v2/search", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("text:/lacks the permission/", wait)
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 360, "zh-Hans", false)
	fits := func(of string) {
		t.Helper()
		app.WaitFor(of, wait)
		if f := app.Find(of).Frame; f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
			t.Errorf("%s goes past the edge: %+v", of, f)
		}
	}
	fits(parcels)
	app.Press("id:add")
	fits("id:scan-screen")
	fits("id:visibility-means")
	app.Press("id:scan-form-cancel")
	app.WaitForGone("id:scan-form", wait)
	app.Press(parcels)
	fits("id:picture")
	fits("text:http://acme-parcels.example/track?id=8841")
	app.ScrollIntoView("id:requests")
	app.Press("id:requests")
	fits("id:request >> text:/favicon.ico/")
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
		dark   bool
	}{"": {900, "en-US", false}, "phone-": {360, "en-US", false}, "dark-": {900, "en-US", true}, "zh-": {900, "zh-Hans", false}, "zh-phone-": {360, "zh-Hans", false}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo().Session(), look.width, look.locale, look.dark)
			shot := func(of string) {
				app.Advance(time.Second)
				app.Screenshot(name + of)
			}
			app.WaitFor(shop, wait)
			shot("scanner")
			app.Press("id:add")
			app.WaitFor("id:scan-form", wait)
			app.Type("id:scan-address", "https://example.org/")
			app.Press("id:scan-public")
			shot("scanner-scan")
			app.Press("id:scan-form-submit")
			app.WaitFor("id:scanning", wait)
			shot("scanner-scanning")
			app.Press(back)
			app.WaitForGone("id:report-page", wait)
			app.Press(parcels)
			app.WaitFor("id:picture", wait)
			shot("scanner-report")
			app.ScrollIntoView("id:requests")
			shot("scanner-report-end")
			app.Press("id:requests")
			app.WaitFor("id:request", wait)
			shot("scanner-requests")
		})
	}
}
