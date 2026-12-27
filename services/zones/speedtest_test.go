package zones_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestSpeedAddress(t *testing.T) {
	for typed, want := range map[string][2]string{
		"example.com":                          {"example.com", "example.com"},
		" https://Example.com/ ":               {"example.com", "example.com"},
		"http://example.com/Blog/a b":          {"", ""},
		"https://shop.example.com/Blog?page=2": {"shop.example.com/Blog?page=2", "shop.example.com"},
		"example.com/?q=1":                     {"example.com/?q=1", "example.com"},
		"example.com:8443/a":                   {"example.com:8443/a", "example.com"},
		"":                                     {"", ""},
		"https://":                             {"", ""},
		"maya@example.com":                     {"", ""},
	} {
		if address, host := zones.SpeedAddress(typed); address != want[0] || host != want[1] {
			t.Errorf("SpeedAddress(%q) = %q, %q", typed, address, host)
		}
	}
}

// TestSpeedTests lists, starts, repeats and ends tests, of an address with a path too.
func TestSpeedTests(t *testing.T) {
	c, ctx := zones.NewClient(cftest.Demo().Session()), t.Context()
	q, err := c.SpeedQuota(ctx, cftest.ZoneID)
	if err != nil || q.Tests != 42 || q.Schedules != 4 || len(q.Regions) != 3 || q.Regions[0] != (zones.SpeedRegion{ID: "us-central1", Name: "Iowa, USA"}) {
		t.Fatalf("SpeedQuota = %+v, %v", q, err)
	}
	pages, err := c.TestedPages(ctx, cftest.ZoneID)
	if err != nil || len(pages) != 3 || pages[0].Every != zones.SpeedDaily || pages[1].Every != "" || pages[0].Tests[0].Mobile.Score != 81 || pages[2].Tests[0].Desktop.Problem != "NOT_REACHABLE" {
		t.Fatalf("TestedPages = %+v, %v", pages, err)
	}
	tests, more, err := c.SpeedTests(ctx, cftest.ZoneID, "example.com", "us-central1", 1)
	if err != nil || more || len(tests) != 8 || !slices.IsSortedFunc(tests, func(a, b zones.SpeedTest) int { return b.Time.Compare(a.Time) }) {
		t.Fatalf("SpeedTests = %+v, %v, %v", tests, more, err)
	}
	if r := tests[0].Mobile; r.State != zones.SpeedComplete || r.LargestPaint != 2398*time.Millisecond || r.LayoutShift == 0 {
		t.Errorf("the newest result is %+v", r)
	}
	const page, from = "example.com/blog/launch?x=1", "asia-northeast1"
	made, err := c.TestSpeed(ctx, cftest.ZoneID, page, from)
	if err != nil || !made.Running() || made.Region.Name != "Tokyo, Japan" {
		t.Fatalf("TestSpeed = %+v, %v", made, err)
	}
	for _, running := range []bool{true, false} {
		if tests, _, err := c.SpeedTests(ctx, cftest.ZoneID, page, from, 1); err != nil || len(tests) != 1 || tests[0].Running() != running {
			t.Errorf("SpeedTests = %+v, %v, want running %v", tests, err, running)
		}
	}
	if _, err := c.RepeatSpeedTest(ctx, cftest.ZoneID, page, from, zones.SpeedWeekly); err != nil {
		t.Fatal(err)
	}
	if pages, _ := c.TestedPages(ctx, cftest.ZoneID); len(pages) != 4 || pages[3].Every != zones.SpeedWeekly || pages[3].URL != page {
		t.Errorf("repeated, TestedPages = %+v", pages)
	}
	for range 2 {
		if err := c.StopSpeedTest(ctx, cftest.ZoneID, page, from); err != nil {
			t.Fatal(err)
		}
	}
	if q, err := c.SpeedQuota(ctx, cftest.ZoneID); err != nil || q.Tests != 40 || q.Schedules != 4 {
		t.Errorf("afterwards SpeedQuota = %+v, %v", q, err)
	}
	if _, err := c.TestSpeed(ctx, cftest.ZoneID, page, "moon-1"); err == nil {
		t.Error("a test runs from nowhere")
	}
}

// TestSpeedTestsEmpty takes answers with nothing in them.
func TestSpeedTestsEmpty(t *testing.T) {
	s := cftest.New()
	null := func(*cftest.Request) cftest.Response { return cftest.Result(nil) }
	for _, path := range []string{"speed_api/availabilities", "speed_api/pages", "speed_api/pages/{url}/tests"} {
		s.Handle("GET /zones/{zone}/"+path, null)
	}
	c, ctx := zones.NewClient(s.Session()), t.Context()
	if q, err := c.SpeedQuota(ctx, "z"); err != nil || q.Tests != 0 || len(q.Regions) != 0 {
		t.Errorf("SpeedQuota = %+v, %v", q, err)
	}
	if l, err := c.TestedPages(ctx, "z"); err != nil || len(l) != 0 {
		t.Errorf("TestedPages = %+v, %v", l, err)
	}
	if l, more, err := c.SpeedTests(ctx, "z", "example.com", "us-central1", 1); err != nil || len(l) != 0 || more {
		t.Errorf("SpeedTests = %+v, %v, %v", l, more, err)
	}
}

func speedApp(t *testing.T, s *cftest.Server, zone string, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	name := "example.com"
	if zone != cftest.ZoneID {
		name = "acme-shop.example"
	}
	return show(t, zones.SpeedTests{Session: s.Session(), ZoneID: zone, ZoneName: name, AccountID: cftest.AccountID}, width, append([]nsgotest.Option{nsgotest.Size(width, 1500)}, options...)...)
}

// TestSpeedTestsView tests a page, waits for its result, tests it again every day, and stops that.
func TestSpeedTestsView(t *testing.T) {
	const wait = 5 * time.Second
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	app := speedApp(t, s, cftest.ZoneID, 900)
	app.WaitFor("text:docs.example.com/start", wait)
	app.WaitFor("text:42 tests left this month", wait)
	app.Press("id:add")
	app.WaitFor("id:speed-form", wait)
	if app.Enabled("id:speed-form-submit") {
		t.Error("a test without a page can start")
	}
	app.Type("id:speed-address", "https://example.org/")
	app.WaitFor("text:A page of example.com or one of its subdomains", wait)
	app.Clear("id:speed-address")
	app.Type("id:speed-address", "https://Example.com/pricing")
	app.Press("id:speed-region")
	app.Press("role:option Tokyo, Japan")
	app.Press("id:speed-form-submit")
	app.WaitFor("id:speed-page >> id:mobile-score >> text:Testing…", wait)
	if app.Enabled("id:again") {
		t.Error("two tests of a page can run at once")
	}
	app.WaitFor("id:mobile-score >> text:84", 20*time.Second)
	app.WaitFor("id:desktop-score >> text:97", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:again") })
	app.Press("id:speed-page >> id:more")
	app.Press("id:repeat-daily")
	app.WaitFor("text:/· Every day/", wait)
	pages, err := c.TestedPages(t.Context(), cftest.ZoneID)
	if err != nil || len(pages) != 4 || pages[3].URL != "example.com/pricing" || pages[3].Every != zones.SpeedDaily {
		t.Errorf("TestedPages = %+v, %v", pages, err)
	}
	app.WaitUntil(wait, func() bool { return !app.Exists("id:repeat-daily") })
	app.Press("id:speed-page >> id:more")
	app.Press("id:repeat-stop")
	app.WaitUntil(wait, func() bool {
		pages, _ := c.TestedPages(t.Context(), cftest.ZoneID)
		return len(pages) == 4 && pages[3].Every == ""
	})
	app.Press("id:speed-page >> label:Back")
	app.WaitForGone("id:speed-page", wait)
	app.WaitFor("text:example.com/pricing", wait)
}

// TestSpeedHistory shows how the score went, an older result when it is pressed, and why a test failed.
func TestSpeedHistory(t *testing.T) {
	const wait = 5 * time.Second
	s := cftest.Demo()
	app := speedApp(t, s, cftest.ZoneID, 900)
	app.WaitFor("id:tested-example.com|us-central1", wait)
	app.Press("id:tested-example.com|us-central1")
	app.WaitFor("id:speed-page >> id:chart", wait)
	app.WaitFor("id:mobile-score >> text:81", wait)
	app.Press("id:trend-desktop")
	tests, _, err := zones.NewClient(s.Session()).SpeedTests(t.Context(), cftest.ZoneID, "example.com", "us-central1", 1)
	if err != nil {
		t.Fatal(err)
	}
	app.Press("id:test-" + tests[len(tests)-1].ID)
	app.WaitFor("id:mobile-score >> text:58", wait)
	app.Press("id:speed-page >> label:Back")
	app.WaitForGone("id:speed-page", wait)
	app.Press("text:staging.example.com")
	app.WaitFor("id:mobile >> text:The page could not be reached", wait)
	if app.Exists("id:speed-page >> id:chart") {
		t.Error("there is a trend without a score")
	}
}

// TestSpeedTestsRefused says what Cloudflare says, and that no test is left.
func TestSpeedTestsRefused(t *testing.T) {
	const wait, free = 5 * time.Second, otherZone
	s := cftest.Demo()
	app := speedApp(t, s, free, 900)
	app.WaitFor("id:empty", wait)
	app.WaitFor("text:1 test left this month", wait)
	s.Handle("POST /zones/{zone}/speed_api/pages/{url}/tests", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 1002, "the quota of tests for this month is used up")
	})
	app.Press("id:add")
	app.Type("id:speed-address", "acme-shop.example")
	app.Press("id:speed-form-submit")
	app.WaitFor("text:/quota of tests for this month/", wait)
	if _, err := zones.NewClient(s.Session()).RepeatSpeedTest(t.Context(), free, "acme-shop.example", "us-central1", zones.SpeedWeekly); err != nil {
		t.Fatal(err)
	}
	app = speedApp(t, s, free, 900)
	app.WaitFor("text:No tests left this month", wait)
	if app.Enabled("id:add") {
		t.Error("a test can start without one left")
	}
	s.Handle("GET /zones/{zone}/speed_api/pages", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app = speedApp(t, s, cftest.ZoneID, 900)
	app.WaitFor("id:failure", wait)
	if err := func() error {
		_, err := zones.NewClient(s.Session()).TestedPages(t.Context(), cftest.ZoneID)
		return err
	}(); session.KindOf(err) != session.KindForbidden {
		t.Errorf("TestedPages = %v", err)
	}
}

// TestSpeedTestsPhone fits both pages and the dialog, in both languages, every control with a name.
func TestSpeedTestsPhone(t *testing.T) {
	const wait = 5 * time.Second
	for locale, scores := range map[string][]string{"en-US": {"Mobile 81", "Desktop 97"}, "zh-CN": {"手机 81", "桌面 97"}} {
		app := speedApp(t, cftest.Demo(), cftest.ZoneID, 360, nsgotest.Locale(locale))
		app.WaitFor("text:docs.example.com/start", wait)
		app.WaitFor("id:quota", wait)
		fits(t, app, "id:speedtests", 360)
		for _, score := range scores {
			if label := app.Find("id:tested-example.com|us-central1").Props.Label; !strings.Contains(label, score) {
				t.Errorf("%s: the page is called %q, without %q", locale, label, score)
			}
		}
		app.Press("id:add")
		app.WaitFor("id:speed-form", wait)
		app.Advance(time.Second)
		fits(t, app, "id:speed-form", 360)
		for _, id := range []string{"speed-address", "speed-region", "speed-every"} {
			if strings.TrimSpace(app.Find("id:"+id).Props.Label) == "" {
				t.Errorf("%s: %s has no name", locale, id)
			}
		}
		app.Press("id:speed-form-cancel")
		app.WaitForGone("id:speed-form", wait)
		app.Press("id:tested-example.com|us-central1")
		app.WaitFor("id:speed-page >> id:chart", wait)
		app.Advance(time.Second)
		fits(t, app, "id:speed-page", 360)
	}
}

// TestLookSpeedTests saves how the pages look.
func TestLookSpeedTests(t *testing.T) {
	const wait = 5 * time.Second
	for width, name := range map[core.Points]string{900: "", 360: "phone-"} {
		options := []nsgotest.Option{nsgotest.Size(width, 1000)}
		if width == 360 {
			options = append(options, nsgotest.Locale("zh-CN"))
		}
		app := speedApp(t, cftest.Demo(), cftest.ZoneID, width, options...)
		app.WaitFor("text:docs.example.com/start", wait)
		app.WaitFor("id:quota", wait)
		app.Advance(time.Second)
		app.Screenshot(name + "speedtests")
		app.Press("id:add")
		app.WaitFor("id:speed-form", wait)
		app.Type("id:speed-address", "example.com/pricing")
		app.Advance(time.Second)
		app.Screenshot(name + "speedtest-add")
		app.Press("id:speed-form-cancel")
		app.WaitForGone("id:speed-form", wait)
		app.Press("id:tested-example.com|us-central1")
		app.WaitFor("id:speed-page >> id:chart", wait)
		app.Advance(time.Second)
		app.Screenshot(name + "speedtest")
	}
}
