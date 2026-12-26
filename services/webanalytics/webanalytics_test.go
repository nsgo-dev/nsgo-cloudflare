package webanalytics_test

import (
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/webanalytics"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// Without an app's languages every view speaks English.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

type look struct {
	width  core.Points
	dark   bool
	locale string
}

func start(t *testing.T, s *cftest.Server, l look) *nsgotest.App {
	t.Helper()
	if l.width == 0 {
		l.width = 900
	}
	if l.locale == "" {
		l.locale = "en-US"
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return webanalytics.View{Session: s.Session(), AccountID: cftest.AccountID}
	},
		nsgotest.Size(l.width, 760), nsgotest.Clock(core.NewManualClock(time.Now())), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: l.locale, Dark: l.dark}))
}

// open opens the site called name.
func open(t *testing.T, s *cftest.Server, name string) *nsgotest.App {
	t.Helper()
	app := start(t, s, look{})
	app.WaitFor("text:"+name, wait)
	app.Press("text:" + name)
	app.WaitFor("id:site-page", wait)
	app.WaitForGone("id:loading", wait)
	return app
}

func site(t *testing.T, c *webanalytics.Client, name string) webanalytics.Site {
	t.Helper()
	list, err := c.List(t.Context(), cftest.AccountID)
	i := slices.IndexFunc(list, func(s webanalytics.Site) bool { return s.Name == name })
	if err != nil || i < 0 {
		t.Fatalf("no site %s: %+v, %v", name, list, err)
	}
	return list[i]
}

func TestClient(t *testing.T) {
	ctx, c := t.Context(), webanalytics.NewClient(cftest.Demo().Session())
	list, err := c.List(ctx, cftest.AccountID)
	if err != nil || len(list) != 3 || list[0].Name != "docs.acme.example" || list[0].Setup != webanalytics.Manual || list[0].ZoneID != "" || list[1].Name != "example.com" || list[1].Setup != webanalytics.Automatic || list[1].ZoneID != cftest.ZoneID {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if got, err := c.Get(ctx, cftest.AccountID, list[1].ID); err != nil || got != list[1] {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	made, err := c.Create(ctx, cftest.AccountID, webanalytics.NewSite{Host: "www.example.net"})
	if err != nil || made.Name != "www.example.net" || made.Setup != webanalytics.Manual || !strings.Contains(made.Snippet(), made.Token) || made.Token == "" {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if err := c.Delete(ctx, cftest.AccountID, made.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, cftest.AccountID, made.ID); err != nil {
		t.Fatalf("a site that is gone cannot be deleted: %v", err)
	}
	if _, err := c.Create(ctx, cftest.AccountID, webanalytics.NewSite{ZoneID: cftest.ZoneID, Automatic: true}); !strings.Contains(session.Message(err), "The zone already has a site") {
		t.Fatalf("a second site for the zone: %v", err)
	}
}

// TestSite reads what a site is out of answers with more, less or nothing in them.
func TestSite(t *testing.T) {
	for body, want := range map[string]webanalytics.Site{
		`{"site_tag":"t","auto_install":true,"ruleset":{"id":"r","enabled":false,"zone_name":"example.com","zone_tag":"z"}}`: {ID: "t", Name: "example.com", ZoneID: "z", Setup: webanalytics.Off, RulesetID: "r"},
		`{"site_tag":"t","auto_install":true,"ruleset":null,"rules":null}`:                                                   {ID: "t", Name: "t", Setup: webanalytics.Automatic},
		`{"site_tag":"t","host":"www.example.com","ruleset":{"id":"r"},"rules":[{"host":"example.net"}]}`:                    {ID: "t", Name: "www.example.com", RulesetID: "r"},
		`{"site_tag":"t","rules":[{"host":""},{"host":"example.net"}]}`:                                                      {ID: "t", Name: "example.net"},
	} {
		s := cftest.New()
		s.Handle("GET /accounts/{account}/rum/site_info/{site}", func(*cftest.Request) cftest.Response {
			return cftest.Raw("application/json", []byte(`{"success":true,"result":`+body+`}`))
		})
		if got, err := webanalytics.NewClient(s.Session()).Get(t.Context(), "a", "t"); err != nil || got != want {
			t.Errorf("%s is %+v, %v", body, got, err)
		}
	}
	if got := (webanalytics.Site{Token: "abc"}).Snippet(); !strings.Contains(got, `data-cf-beacon='{"token":"abc"}'`) || !strings.Contains(got, "https://static.cloudflareinsights.com/beacon.min.js") {
		t.Errorf("Snippet = %s", got)
	}
}

func TestRules(t *testing.T) {
	ctx, c := t.Context(), webanalytics.NewClient(cftest.Demo().Session())
	of := site(t, c, "example.com")
	made, err := c.CreateRule(ctx, cftest.AccountID, of.RulesetID, webanalytics.Rule{Host: "shop.example.com", Paths: []string{"/cart", "/pay"}, Exclude: true})
	if err != nil || made.ID == "" || !made.Exclude || made.Paused || len(made.Paths) != 2 {
		t.Fatalf("CreateRule = %+v, %v", made, err)
	}
	changed, err := c.UpdateRule(ctx, cftest.AccountID, of.RulesetID, made.ID, func(r *webanalytics.Rule) error { r.Paused = true; return nil })
	if err != nil || !changed.Paused || !changed.Exclude || changed.Host != "shop.example.com" {
		t.Fatalf("UpdateRule = %+v, %v", changed, err)
	}
	if err := c.DeleteRule(ctx, cftest.AccountID, of.RulesetID, made.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateRule(ctx, cftest.AccountID, of.RulesetID, made.ID, func(*webanalytics.Rule) error { return nil }); err != webanalytics.ErrGone {
		t.Fatalf("UpdateRule of a deleted rule: %v", err)
	}
	if list, err := c.Rules(ctx, cftest.AccountID, of.RulesetID); err != nil || len(list) != 3 || !list[1].Exclude || !list[2].Paused {
		t.Fatalf("Rules = %+v, %v", list, err)
	}
	a := webanalytics.Rule{Host: "example.com", Paths: []string{"/a", "/b"}}
	if b := (webanalytics.Rule{Host: "example.com", Paths: []string{"/b", "/a"}}); !a.Same(b) || a.Same(webanalytics.Rule{Host: "example.com", Paths: []string{"/a"}}) {
		t.Error("the order of a rule's paths counts, or a path does not")
	}
}

func TestTraffic(t *testing.T) {
	ctx, c := t.Context(), webanalytics.NewClient(cftest.Demo().Session())
	id := site(t, c, "example.com").ID
	for p, n := range map[webanalytics.Period]int{webanalytics.Last24Hours: 24, webanalytics.Last7Days: 7, webanalytics.Last30Days: 30} {
		got, err := c.Traffic(ctx, cftest.AccountID, id, p)
		if err != nil || len(got.Times) != n || len(got.Views) != n || len(got.Visits) != n || got.TotalVisits <= 0 || got.TotalViews <= got.TotalVisits || got.Visits[n-1] <= 0 {
			t.Fatalf("%d: Traffic = %+v, %v", p, got, err)
		}
		all, err := c.Vitals(ctx, cftest.AccountID, id, p)
		if err != nil || len(all.Of[webanalytics.LCP].Points) != n || all.Of[webanalytics.LCP].P75 != 1840 || all.Of[webanalytics.INP].P75 != 96 || all.Of[webanalytics.CLS].P75 != 0.048 {
			t.Fatalf("%d: Vitals = %+v, %v", p, all, err)
		}
		if !math.IsNaN(all.Of[webanalytics.INP].Points[5]) || math.IsNaN(all.Of[webanalytics.LCP].Points[5]) {
			t.Errorf("%d: what no browser reported reads as %v", p, all.Of[webanalytics.INP].Points[5])
		}
	}
	for d, first := range map[webanalytics.Dimension]string{webanalytics.ByPath: "/", webanalytics.ByCountry: "US", webanalytics.ByReferrer: "", webanalytics.ByBrowser: "Chrome"} {
		top, err := c.Top(ctx, cftest.AccountID, id, d, webanalytics.Last7Days)
		if err != nil || len(top.Shares) < 5 || top.Shares[0].Name != first || top.Total.Visits <= top.Shares[0].Visits {
			t.Fatalf("%d: Top = %+v, %v", d, top, err)
		}
		if slices.ContainsFunc(top.Shares, func(s webanalytics.Share) bool { return d == webanalytics.ByReferrer && s.Name == "example.com" }) {
			t.Error("the site refers to itself")
		}
	}
	// One that nobody visited has nothing, which is no error.
	id = site(t, c, "status.acme.example").ID
	if got, err := c.Traffic(ctx, cftest.AccountID, id, webanalytics.Last7Days); err != nil || got.TotalViews != 0 || len(got.Views) != 7 {
		t.Fatalf("Traffic = %+v, %v", got, err)
	}
	if got, err := c.Vitals(ctx, cftest.AccountID, id, webanalytics.Last7Days); err != nil || !math.IsNaN(got.Of[webanalytics.CLS].P75) {
		t.Fatalf("Vitals = %+v, %v", got, err)
	}
}

// TestNoVitals has samples whose percentiles Cloudflare leaves out, which are not the best there are.
func TestNoVitals(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL("rumWebVitals", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[{"total":[{"sum":{"lcpTotal":9,"inpTotal":9,"clsTotal":9},"quantiles":{"largestContentfulPaintP75":null,"cumulativeLayoutShiftP75":0}}],"parts":null}]}}}`))
	})
	got, err := webanalytics.NewClient(s.Session()).Vitals(t.Context(), "a", "s", webanalytics.Last7Days)
	if err != nil || !math.IsNaN(got.Of[webanalytics.LCP].P75) || !math.IsNaN(got.Of[webanalytics.INP].P75) || got.Of[webanalytics.CLS].P75 != 0 {
		t.Fatalf("Vitals = %+v, %v", got, err)
	}
}

// TestQuery keeps to the names of Cloudflare's datasets, which cftest does not check.
func TestQuery(t *testing.T) {
	s := cftest.Demo()
	var asked []string
	answer := func(r *cftest.Request) cftest.Response {
		var in struct{ Query string }
		r.Decode(&in)
		asked = append(asked, in.Query)
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[]}}}`))
	}
	s.HandleGraphQL("rum", answer)
	c := webanalytics.NewClient(s.Session())
	if _, err := c.Traffic(t.Context(), "a", "s", webanalytics.Last24Hours); err == nil {
		t.Error("an account without analytics has no visitors")
	}
	_, _ = c.Vitals(t.Context(), "a", "s", webanalytics.Last7Days)
	_, _ = c.Top(t.Context(), "a", "s", webanalytics.ByReferrer, webanalytics.Last7Days)
	for i, want := range [][]string{
		{"rumPageloadEventsAdaptiveGroups(limit: 25, orderBy: [datetimeHour_ASC], filter: {siteTag: $site, bot: 0, datetime_geq: $from, datetime_leq: $to})", "key: datetimeHour", "count sum { visits }"},
		{"rumWebVitalsEventsAdaptiveGroups(limit: 8, orderBy: [date_ASC]", "largestContentfulPaintP75 interactionToNextPaintP75 cumulativeLayoutShiftP75", "sum { lcpTotal inpTotal clsTotal }"},
		{"rumPageloadEventsAdaptiveGroups(limit: 50, orderBy: [sum_visits_DESC]", "key: refererHost"},
	} {
		for _, part := range want {
			if i >= len(asked) || !strings.Contains(asked[i], part) {
				t.Errorf("query %d lacks %q:\n%v", i, part, asked)
			}
		}
	}
}

func TestRate(t *testing.T) {
	for _, c := range []struct {
		v    webanalytics.Vital
		p75  float64
		want webanalytics.Rating
	}{{webanalytics.LCP, 2500, webanalytics.Good}, {webanalytics.LCP, 2501, webanalytics.NeedsImprovement}, {webanalytics.LCP, 4001, webanalytics.Poor}, {webanalytics.INP, 200, webanalytics.Good}, {webanalytics.INP, 501, webanalytics.Poor}, {webanalytics.CLS, 0.1, webanalytics.Good}, {webanalytics.CLS, 0.25, webanalytics.NeedsImprovement}, {webanalytics.CLS, 0.3, webanalytics.Poor}} {
		if got := c.v.Rate(c.p75); got != c.want {
			t.Errorf("%d at %v rates %d", c.v, c.p75, got)
		}
	}
}

// TestNumbers opens a site and goes through its numbers.
func TestNumbers(t *testing.T) {
	app := open(t, cftest.Demo(), "example.com")
	app.WaitUntil(wait, func() bool { return strings.HasPrefix(app.Find("id:metric-visits").Props.Label, "Visits, ") })
	if got := app.Find("id:metric-lcp").Props.Label; got != "LCP, 1.84 sec" {
		t.Errorf("LCP reads %q", got)
	}
	if got := app.Find("id:metric-cls").Props.Label; got != "CLS, 0.048" {
		t.Errorf("CLS reads %q", got)
	}
	app.Press("id:metric-inp")
	app.WaitFor("id:chart", wait)
	if got := app.Find("id:chart").Props.Label; !strings.Contains(got, "INP") || !strings.Contains(got, "ms") {
		t.Errorf("the chart reads %q", got)
	}
	app.WaitFor("id:vital-INP >> text:Good", wait)
	app.WaitFor("id:shares >> text:/pricing", wait)
	if app.Exists("text:/contact") {
		t.Error("a breakdown shows all at once")
	}
	app.ScrollIntoView("id:more-shares")
	app.Press("id:more-shares")
	app.WaitFor("id:shares >> text:/contact", wait)
	app.Press("id:by-referrer")
	app.WaitFor("text:None (direct)", wait)
	app.Press("id:by-country")
	app.WaitFor("id:shares >> text:DE", wait)
	app.ScrollIntoView("id:period-week")
	app.Press("id:period-week")
	app.WaitForGone("id:loading", wait)
	app.WaitFor("id:shares >> text:DE", wait)
}

// TestSlow rates a slow site.
func TestSlow(t *testing.T) {
	app := open(t, cftest.Demo(), "docs.acme.example")
	app.WaitFor("id:vital-LCP >> text:Poor", wait)
	app.WaitFor("id:vital-CLS >> text:Needs improvement", wait)
	if app.Exists("id:rules") || !app.Exists("id:snippet") {
		t.Error("a site outside Cloudflare shows rules, or no snippet")
	}
}

// TestNoAnalytics keeps the site's page when the token may not read numbers.
func TestNoAnalytics(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL("rum", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"not authorized for that account","extensions":{"code":"authz"}}]}`))
	})
	app := open(t, s, "example.com")
	app.WaitFor("text:/not authorized for that account/ >> nth=0", wait)
	app.WaitFor("id:rules", wait)
	if app.Exists("id:vitals") || !strings.HasSuffix(app.Find("id:metric-views").Props.Label, "—") {
		t.Error("numbers show that were not read")
	}
}

func TestAdd(t *testing.T) {
	s := cftest.Demo()
	var body string
	app := start(t, s, look{})
	app.WaitFor("text:example.com", wait)
	app.Press("id:add")
	if app.Enabled("id:site-form-submit") {
		t.Fatal("a site can be added without a website")
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:site-zone") })
	app.Press("id:site-zone")
	app.WaitFor("text:acme-shop.example", wait)
	if len(app.Query("role:option >> text:example.com")) > 0 {
		t.Error("a website that has a site is offered again")
	}
	app.Press("text:acme-shop.example")
	app.Press("id:manual")
	app.Press("id:site-form-submit")
	app.WaitFor("id:site-page", wait)
	app.WaitFor("id:snippet", wait)
	if got := app.Find("id:setup"); !app.Exists("id:setup >> text:Snippet in the pages") {
		t.Errorf("the setup is %+v", got)
	}
	app.Press("label:Back")
	app.WaitForGone("id:site-page", wait)
	s.Handle("POST /accounts/{account}/rum/site_info", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Refuse(http.StatusForbidden, 10004, "The account has the most sites it may have")
	})
	app.Press("id:add")
	app.Press("id:elsewhere")
	app.Type("id:site-host", "https://Shop.example.net/cart")
	app.Press("id:site-form-submit")
	app.WaitFor("text:/The account has the most sites it may have/", wait)
	if body != `{"auto_install":false,"host":"shop.example.net"}` {
		t.Errorf("the request was %s", body)
	}
}

func TestDelete(t *testing.T) {
	app := open(t, cftest.Demo(), "docs.acme.example")
	app.Press("id:more")
	app.Press("id:delete")
	if app.Enabled("id:confirm-action") {
		t.Fatal("a site is deleted without its name")
	}
	app.Type("id:confirm-name", "docs.acme.example")
	app.Press("id:confirm-action")
	app.WaitForGone("id:site-page", wait)
	app.WaitForGone("text:docs.acme.example", wait)
}

func TestEditRules(t *testing.T) {
	s := cftest.Demo()
	c := webanalytics.NewClient(s.Session())
	of := site(t, c, "example.com")
	app := open(t, s, "example.com")
	app.WaitFor("id:rules", wait)
	app.ScrollIntoView("id:add-rule")
	app.Press("id:add-rule")
	if got := app.Find("id:rule-host").Text; got != "example.com" {
		t.Errorf("a new rule is for %q", got)
	}
	app.Clear("id:rule-paths")
	if app.Enabled("id:rule-form-submit") {
		t.Fatal("a rule without a path can be added")
	}
	app.Type("id:rule-paths", "/cart\n /pay \n\n/cart")
	app.Press("id:action-skip")
	app.Press("id:rule-form-submit")
	app.WaitForGone("id:rule-form", wait)
	app.WaitFor(`text:/\/cart, \/pay/`, wait)
	list, err := c.Rules(t.Context(), cftest.AccountID, of.RulesetID)
	if err != nil || len(list) != 4 || !list[3].Exclude || !slices.Equal(list[3].Paths, []string{"/cart", "/pay"}) {
		t.Fatalf("the rules are %+v, %v", list, err)
	}
	row := "id:rule-" + list[3].ID
	if got := app.Find(row).Props.Label; got != "example.com, /cart, /pay, Not counted" {
		t.Errorf("the rule reads %q", got)
	}

	// Changed elsewhere, it is not overwritten.
	app.ScrollIntoView(row)
	app.Press(row)
	if _, err := c.UpdateRule(t.Context(), cftest.AccountID, of.RulesetID, list[3].ID, func(r *webanalytics.Rule) error { r.Host = "shop.example.com"; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("id:rule-paused")
	app.Press("id:rule-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	// Closed after that, the form loads what there is now.
	app.Press("id:rule-form-cancel")
	app.WaitUntil(wait, func() bool { return strings.HasPrefix(app.Find(row).Props.Label, "shop.example.com") })
	app.ScrollIntoView(row)
	app.Press(row)
	app.Press("id:rule-paused")
	app.Press("id:rule-form-submit")
	app.WaitUntil(wait, func() bool { return strings.HasSuffix(app.Find(row).Props.Label, "Paused") })

	app.ScrollIntoView(row)
	app.Press(row)
	app.Press("id:rule-delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone(row, wait)
}

// TestRuleRefused shows Cloudflare's reason in the dialog for a website whose plan has no rules.
func TestRuleRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/rum/v2/{ruleset}/rule", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10006, "The plan of this zone has no more rules")
	})
	app := open(t, s, "example.com")
	app.WaitFor("id:rules", wait)
	app.ScrollIntoView("id:add-rule")
	app.Press("id:add-rule")
	app.Press("id:rule-form-submit")
	app.WaitFor("text:The plan of this zone has no more rules", wait)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/rum/site_info/list", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, look{})
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle("GET /accounts/{account}/rum/site_info/list", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

// TestPhone fits the site's page into a phone's width.
func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), look{width: 360})
	app.WaitFor("text:example.com", wait)
	app.Press("text:example.com")
	app.WaitFor("id:shares", wait)
	for _, id := range []string{"metric-visits", "metric-cls", "vitals", "shares", "rules", "period-month"} {
		app.WaitFor("id:"+id, wait)
		if f := app.Find("id:" + id).Frame; f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
			t.Errorf("%s spans %v", id, f)
		}
	}
	if h, one := app.Find("id:vital-INP").Frame.Size.Height, app.Find("id:setup").Frame.Size.Height; h > 2*one {
		t.Errorf("a vital takes %v points, a row %v", h, one)
	}
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, l := range map[string]look{"": {}, "phone-": {width: 360}, "dark-": {dark: true}, "chinese-": {locale: "zh-Hans-CN"}, "chinese-phone-": {width: 360, locale: "zh-Hans-CN"}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo(), l)
			app.WaitFor("text:example.com", wait)
			app.Screenshot(name + "sites")
			app.Press("id:add")
			app.WaitUntil(wait, func() bool { return app.Enabled("id:site-zone") })
			app.Advance(time.Second)
			app.Screenshot(name + "add")
			app.Press("id:elsewhere")
			app.Type("id:site-host", "www.example.net")
			app.Press("id:site-form-submit")
			app.WaitFor("id:snippet", wait)
			app.Advance(4 * time.Second)
			app.Screenshot(name + "new-site")
			app.Press("label:" + map[bool]string{true: "返回", false: "Back"}[l.locale != ""])
			app.WaitForGone("id:site-page", wait)
			app.Press("text:example.com")
			app.WaitFor("id:shares", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "site")
			app.ScrollIntoView("id:shares")
			app.Advance(time.Second)
			app.Screenshot(name + "breakdown")
			app.ScrollIntoView("id:setup")
			app.Advance(time.Second)
			app.Screenshot(name + "rules")
			app.WaitFor("id:add-rule", wait)
			app.Press("id:add-rule")
			app.Advance(time.Second)
			app.Screenshot(name + "rule")
		})
	}
}
