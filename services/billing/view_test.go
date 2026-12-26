package billing_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/billing"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait    = 5 * time.Second
	neurons = "id:product-Workers AI Neurons"
)

func start(t *testing.T, s *cftest.Server, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		if dark {
			cx.SetAppearance(core.AppearanceDark)
		}
		return billing.View{Session: s.Session(), AccountID: account}
	}, nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale}))
}

// text is what the view with selector says now.
func text(app *nsgotest.App, selector string) string {
	if found := app.Query(selector); len(found) == 1 {
		return found[0].Text
	}
	return ""
}

// TestUsagePage shows what a period cost by day and by product, and a product's own days.
func TestUsagePage(t *testing.T) {
	app := start(t, cftest.Demo(), 900, "en-US", false)
	app.WaitFor("id:chart", wait)
	total := text(app, "id:total")
	if !strings.HasPrefix(total, "$") || !app.Exists("text:Usage so far") {
		t.Errorf("the total is %q", total)
	}
	if label := app.Find("id:chart").Props.Label; !strings.HasPrefix(label, "Usage cost, highest ") || !strings.Contains(label, " UTC: $") {
		t.Errorf("the chart is %q", label)
	}
	if label := app.Find(neurons).Props.Label; !strings.HasPrefix(label, "Workers AI Neurons, ") || !strings.Contains(label, " Neurons, $") {
		t.Errorf("the product is called %q", label)
	}
	app.Press("id:period")
	app.Press("role:option >> nth=1")
	app.WaitUntil(wait, func() bool { now := text(app, "id:total"); return now != total && strings.HasPrefix(now, "$") })
	if app.Exists("text:Usage so far") {
		t.Error("a period that is over is not over yet")
	}
	whole := text(app, "id:total")
	app.ScrollIntoView(neurons)
	app.Press(neurons)
	app.WaitFor("id:product-page >> id:used", wait)
	if one := text(app, "id:product-page >> id:total"); one == whole || !strings.HasPrefix(one, "$") {
		t.Errorf("the product costs %q of %q", one, whole)
	}
	if n := len(app.QueryMounted("id:product-page >> text:/ Neurons$/")); n < 28 {
		t.Errorf("the product has %d days", n)
	}
	app.Back()
	app.WaitForGone("id:product-page", wait)
}

// TestSlowPeriod does not give the cost of one period for that of another that is still to come.
func TestSlowPeriod(t *testing.T) {
	s, answers := cftest.Demo(), make(chan struct{})
	app := start(t, s, 900, "en-US", false)
	app.WaitFor("id:chart", wait)
	s.Handle("GET /accounts/{account}/billable-usage", func(r *cftest.Request) cftest.Response {
		<-answers
		from, _ := time.Parse(time.DateOnly, r.URL.Query().Get("from"))
		return cftest.Result([]map[string]any{row("Requests", from, 1200, 7, "USD")})
	})
	app.Press("id:period")
	app.Press("role:option >> nth=1")
	app.Settle()
	if got := text(app, "id:total"); got != "—" || app.Exists("text:Usage so far") {
		t.Errorf("before the period came it costs %q", got)
	}
	close(answers)
	app.WaitUntil(wait, func() bool { return text(app, "id:total") == "$7.00" })
}

// TestFreeUsage shows what cost nothing without an empty chart, and what cost next to nothing not as free.
func TestFreeUsage(t *testing.T) {
	s := cftest.Demo()
	today := time.Now().UTC().Truncate(day)
	answer(s, row("Requests", today, 1200, 0, "USD"))
	app := start(t, s, 900, "en-US", false)
	refresh := func() {
		app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
		app.Press("id:refresh")
	}
	app.WaitFor("id:product-Requests", wait)
	if got := text(app, "id:total"); got != "$0.00" || app.Exists("id:chart") {
		t.Errorf("free usage costs %q", got)
	}
	answer(s, row("Requests", today, 1200, 0.0004, "USD"))
	refresh()
	app.WaitUntil(wait, func() bool { return text(app, "id:total") == "<$0.01" })
	answer(s, row("Requests", today, 1200, 1234.565, "EUR"))
	refresh()
	app.WaitUntil(wait, func() bool { return text(app, "id:total") == "EUR\u00a01,234.57" })
	answer(s)
	refresh()
	app.WaitFor("id:no-usage", wait)
	if got := text(app, "id:total"); got != "—" {
		t.Errorf("no usage costs %q", got)
	}
}

func TestNotCovered(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/billable-usage/info", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"covered": false, "subscriptions": []any{}})
	})
	app := start(t, s, 900, "en-US", false)
	app.WaitFor("id:not-covered", wait)
	app.Press("id:tab-subscriptions")
	app.WaitFor("text:Workers Paid", wait)
}

func TestSubscriptionsPage(t *testing.T) {
	app := start(t, cftest.Demo(), 900, "en-US", false)
	app.WaitFor("id:tab-subscriptions", wait)
	app.Press("id:tab-subscriptions")
	for _, want := range []string{"text:$25.00 a month", "text:$60.00 a year", "text:Awaiting payment", "text:/^Renews /", "text:/^Ends /", "text:Free", "text:Active"} {
		app.WaitUntil(wait, func() bool { return len(app.Query(want)) > 0 })
	}
	app.Type("id:search", "awaiting")
	app.WaitForGone("text:Workers Paid", wait)
	if !app.Exists("text:Load Balancing") {
		t.Error("a search for the status does not find it")
	}
}

// TestBillingDates writes the days periods end in UTC, as Cloudflare bills, where it is still the day before.
func TestBillingDates(t *testing.T) {
	west(t)
	app := start(t, cftest.Demo(), 900, "en-US", false)
	app.WaitFor("id:tab-subscriptions", wait)
	app.Press("id:tab-subscriptions")
	app.WaitUntil(wait, func() bool { return len(app.Query("text:Renews "+renewal())) > 0 })
}

// west has the test run in a zone behind UTC.
func west(t *testing.T) {
	was := time.Local
	time.Local = time.FixedZone("west", -8*60*60)
	t.Cleanup(func() { time.Local = was })
}

// renewal is the day the demo's period ends.
func renewal() string {
	return time.Now().UTC().Truncate(day).AddDate(0, 0, -17).AddDate(0, 1, 0).Format("Jan 2, 2006")
}

func TestHistoryPage(t *testing.T) {
	app := start(t, cftest.Demo(), 900, "en-US", false)
	app.WaitFor("id:tab-history", wait)
	app.Press("id:tab-history")
	app.WaitFor("text:$5.00 due", wait)
	app.WaitFor("text:-$6.33", wait)
	app.Type("id:search", "load")
	app.WaitForGone("text:-$6.33", wait)
	app.Press("text:Load Balancing")
	app.WaitFor("id:entry-info >> text:Charge · Subscription", wait)
	app.Press("label:Copy Invoice")
	if got := app.Clipboard; !strings.HasPrefix(got, "IN-") {
		t.Errorf("the clipboard has %q", got)
	}
	app.Press("id:entry-info-close")
	app.WaitForGone("id:entry-info", wait)
}

// TestFailure says why nothing shows, tab by tab, and tries again.
func TestFailure(t *testing.T) {
	s := cftest.Demo()
	paths := []string{"billable-usage/info", "subscriptions", "billing/history"}
	for _, path := range paths {
		s.Handle("GET /accounts/{account}/"+path, func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		})
	}
	app := start(t, s, 900, "en-US", false)
	app.WaitFor("text:/lacks the permission/", wait)
	app.Press("id:tab-history")
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle("GET /accounts/{account}/billing/history", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

// TestUsageFailure keeps the choice of the period while one of them cannot be read.
func TestUsageFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/billable-usage", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1183, "Invalid request parameters")
	})
	app := start(t, s, 900, "en-US", false)
	app.WaitFor("text:/Invalid request parameters/", wait)
	if !app.Exists("id:period") || text(app, "id:total") != "—" {
		t.Error("the page lost its period, or says what it cost")
	}
}

// TestPhone fits a narrow window, with each amount whole.
func TestPhone(t *testing.T) {
	for _, locale := range []string{"en-US", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			app := start(t, cftest.Demo(), 360, locale, false)
			app.WaitFor("id:chart", wait)
			fits := func(selector string) {
				t.Helper()
				for _, v := range app.Query(selector) {
					if f := v.Frame; f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
						t.Errorf("%q lies from %v to %v", v.Text, f.Origin.X, f.Origin.X+f.Size.Width)
					}
				}
			}
			fits("id:period")
			fits("id:chart")
			fits("text:/\\$/")
			app.Press("id:tab-subscriptions")
			app.WaitFor("text:Workers Paid", wait)
			fits("text:/\\$/")
			app.Press("id:tab-history")
			app.WaitUntil(wait, func() bool { return len(app.Query("text:/\\$/")) > 3 })
			fits("text:/\\$/")
			if locale != "en-US" && (!app.Exists("text:待付 US$5.00") || !app.Exists("text:已付款")) {
				t.Errorf("a status is not in Chinese: %q", app.Texts())
			}
		})
	}
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
		dark   bool
	}{"": {900, "en-US", false}, "phone-": {390, "en-US", false}, "dark-": {900, "en-US", true}, "chinese-": {390, "zh-Hans", false}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo(), look.width, look.locale, look.dark)
			app.WaitFor("id:chart", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "usage")
			app.ScrollIntoView(neurons)
			app.Press(neurons)
			app.WaitFor("id:used", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "product")
			app.Back()
			app.Advance(time.Second)
			app.Press("id:tab-limits")
			app.WaitFor("id:add-limit", wait)
			app.WaitFor("id:add-budget", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "limits")
			app.Press("id:add-limit")
			app.WaitFor("id:limit-form", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "limit-form")
			app.Press("id:limit-form-cancel")
			app.Advance(time.Second)
			app.ScrollIntoView("id:add-budget")
			app.Press("id:add-budget")
			app.WaitFor("id:budget-form", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "budget-form")
			app.Press("id:budget-form-cancel")
			app.Advance(time.Second)
			app.Press("id:tab-subscriptions")
			app.WaitFor("text:Workers Paid", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "subscriptions")
			app.Press("id:tab-history")
			app.WaitFor("text:Load Balancing", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "history")
			app.Press("text:Load Balancing")
			app.Advance(time.Second)
			app.Screenshot(name + "entry")
		})
	}
}
