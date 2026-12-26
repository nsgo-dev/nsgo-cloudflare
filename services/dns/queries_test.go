package dns_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
)

const (
	dataset = "dnsAnalyticsAdaptiveGroups"
	wait    = 5 * time.Second
)

func TestQueries(t *testing.T) {
	c, ctx := dns.NewClient(cftest.Demo().Session()), t.Context()
	for period, points := range map[dns.Period]int{dns.Last24Hours: 24, dns.Last7Days: 7, dns.Last30Days: 30} {
		q, err := c.Queries(ctx, cftest.ZoneID, period, dns.Asked{})
		if err != nil || len(q.All.Values) != points || len(q.Failed.Times) != points || slices.Contains(q.All.Values, 0) || q.Missing.Total <= q.Failed.Total || q.Failed.Total <= 0 || q.All.Total <= q.Missing.Total+q.Failed.Total {
			t.Fatalf("period %d: got %+v, %v", period, q, err)
		}
		top, err := c.TopQueries(ctx, cftest.ZoneID, period, dns.ByAnswer, dns.Asked{})
		if err != nil || len(top) != 4 || top[0].Value != dns.NoError || top[1] != (dns.Counted{Value: dns.NXDomain, Count: q.Missing.Total}) {
			t.Errorf("period %d: the answers are %+v, %v", period, top, err)
		}
	}
	names, err := c.TopQueries(ctx, cftest.ZoneID, dns.Last24Hours, dns.ByName, dns.Asked{})
	if err != nil || len(names) != dns.TopLimit || names[0].Value != "example.com" || names[1].Value != "www.example.com" {
		t.Errorf("the names are %+v, %v", names, err)
	}
	types, err := c.TopQueries(ctx, cftest.ZoneID, dns.Last24Hours, dns.ByType, dns.Asked{Name: "_dmarc.example.com", Answer: dns.NXDomain})
	if err != nil || len(types) != 1 || types[0].Value != "TXT" {
		t.Errorf("the types are %+v, %v", types, err)
	}
	if q, err := c.Queries(ctx, cftest.ZoneID, dns.Last24Hours, dns.Asked{Name: "_dmarc.example.com"}); err != nil || q.All.Total != q.Missing.Total || q.All.Total != types[0].Count {
		t.Errorf("one name's are %+v, %v", q, err)
	}
}

// TestQueriesRead sends a name as it is, whatever is in it, and reads what else may come: an hour outside the period, an answer nobody counts apart, nothing at all and a zone without numbers.
func TestQueriesRead(t *testing.T) {
	s := cftest.New()
	var in struct {
		Query     string
		Variables map[string]any
	}
	body := ""
	s.HandleGraphQL(dataset, func(r *cftest.Request) cftest.Response {
		in.Variables = nil
		r.Decode(&in)
		return cftest.Raw("application/json", []byte(body))
	})
	groups := func(list ...map[string]any) string {
		b, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []any{map[string]any{"groups": list}}}}})
		return string(b)
	}
	hour := time.Now().UTC().Truncate(time.Hour)
	at := func(ago, count int, answer string) map[string]any {
		return map[string]any{"count": count, "dimensions": map[string]any{"time": hour.Add(-time.Duration(ago) * time.Hour).Format(time.RFC3339), "responseCode": answer}}
	}
	c, ctx, odd := dns.NewClient(s.Session()), t.Context(), `a"b, queryType: "A.example.com`
	body = groups(at(1, 5, dns.NoError), at(1, 7, "NOTIMP"), at(30, 9, dns.NoError))
	q, err := c.Queries(ctx, "z", dns.Last24Hours, dns.Asked{Name: odd})
	if err != nil || q.All.Total != 12 || q.Failed.Total != 7 || q.Missing.Total != 0 {
		t.Errorf("got %+v, %v", q, err)
	}
	if in.Variables["queryName"] != odd || strings.Contains(in.Query, odd) {
		t.Errorf("the name is sent in %+v", in)
	}
	body = groups()
	if q, err := c.Queries(ctx, "z", dns.Last7Days, dns.Asked{}); err != nil || q.All.Total != 0 || len(q.All.Values) != 7 {
		t.Errorf("got %+v, %v", q, err)
	}
	for _, body = range []string{`{"data":{"viewer":{"zones":[]}},"errors":null}`, `{"data":null,"errors":null}`, `{"data":null,"errors":[{"message":"not authorized for that zone"}]}`} {
		if _, err := c.Queries(ctx, "z", dns.Last24Hours, dns.Asked{}); err == nil {
			t.Errorf("%s reads as no queries", body)
		}
	}
}

// from opens a page of the zone from the records' menu.
func from(t *testing.T, view core.Node, width core.Points, item string, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	options = append([]nsgotest.Option{nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"})}, options...)
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return view }, options...)
	app.WaitFor("id:add", wait)
	app.Press("id:dns >> id:more")
	app.WaitFor(item, wait)
	app.Press(item)
	app.Advance(time.Second)
	return app
}

func zone(s *cftest.Server) dns.View {
	return dns.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
}

// TestQueriesPage narrows the page to one name, and then to one answer, chart and all, and widens it again.
func TestQueriesPage(t *testing.T) {
	app := from(t, zone(cftest.Demo()), 900, "id:open-queries")
	app.WaitFor("id:rank-1 >> text:example.com", wait)
	app.WaitFor("id:chart", wait)
	app.Press("id:by-answer")
	app.WaitFor("id:rank-2 >> text:No such name (NXDOMAIN)", wait)
	app.Press("id:rank-2")
	app.WaitFor("id:only-answer", wait)
	app.Press("id:by-name")
	app.WaitFor("id:rank-1 >> text:_dmarc.example.com", wait)
	app.Press("id:rank-1")
	app.WaitFor("id:only-name", wait)
	app.Press("id:by-type")
	app.WaitFor("id:rank-1 >> text:TXT", wait)
	app.WaitFor("id:rank-1 >> text:/ · 100%$/", wait)
	app.Press("id:only-name")
	app.WaitFor("id:rank-1 >> text:A", wait)
	app.Press("id:only-answer")
	app.WaitForGone("id:only", wait)
	app.Press("id:period-week")
	app.WaitFor("id:rank-1 >> text:/%$/", wait)
	app.Press("id:queries >> label:Back")
	app.WaitFor("id:add", wait)
}

// TestQueriesRefused says once what Cloudflare said.
func TestQueriesRefused(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL(dataset, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := from(t, zone(s), 900, "id:open-queries")
	app.WaitFor("text:/lacks the permission/", wait)
	if n := len(app.Query("text:/lacks the permission/")); n != 1 || app.Exists("id:ranking") {
		t.Errorf("the page says it %d times", n)
	}
}

func TestSettings(t *testing.T) {
	s := cftest.Demo()
	c, ctx := dns.NewClient(s.Session()), t.Context()
	now, err := c.Settings(ctx, cftest.ZoneID)
	want := dns.Settings{Servers: dns.ServersStandard, ServersTTL: 86400, Mode: dns.ModeStandard, SOA: dns.SOA{Admin: "dns.cloudflare.com", Refresh: 10000, Retry: 2400, Expire: 604800, Missing: 1800, TTL: 3600}}
	if err != nil || now != want {
		t.Fatalf("Settings = %+v, %v", now, err)
	}
	if err := c.SetFlattenAll(ctx, cftest.ZoneID, true); err != nil {
		t.Fatal(err)
	}
	if err := c.SetMultiProvider(ctx, cftest.ZoneID, true); err != nil {
		t.Fatal(err)
	}
	want.FlattenAll, want.MultiProvider = true, true
	if now, err := c.Settings(ctx, cftest.ZoneID); err != nil || now != want {
		t.Errorf("Settings = %+v, %v", now, err)
	}
	if err := c.SetFlattenAll(ctx, other, true); err == nil {
		t.Error("the free plan flattens every CNAME record")
	}
	s.Handle("GET /zones/{zone}/dns_settings", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if now, err := c.Settings(ctx, cftest.ZoneID); err != nil || now != (dns.Settings{}) {
		t.Errorf("null is %+v, %v", now, err)
	}
}

// TestSettingsPage changes one setting at once, asks before the other providers go, and says why a change is refused.
func TestSettingsPage(t *testing.T) {
	s := cftest.Demo()
	c := dns.NewClient(s.Session())
	app := from(t, zone(s), 900, "id:open-settings")
	app.WaitFor("id:servers >> text:Cloudflare, standard", wait)
	app.Press("id:flatten-all")
	app.WaitUntil(wait, func() bool { return app.Find("id:flatten-all").Props.Checked && app.Enabled("id:multi-provider") })
	app.Press("id:multi-provider")
	app.WaitUntil(wait, func() bool { return app.Find("id:multi-provider").Props.Checked && app.Enabled("id:multi-provider") })
	app.Press("id:multi-provider")
	app.WaitFor("id:confirm-action", wait)
	if now, err := c.Settings(t.Context(), cftest.ZoneID); err != nil || !now.FlattenAll || !now.MultiProvider {
		t.Errorf("the settings are %+v, %v", now, err)
	}
	app.Press("id:confirm-action")
	app.WaitUntil(wait, func() bool { return !app.Find("id:multi-provider").Props.Checked })
	s.Handle("PATCH /zones/{zone}/dns_settings", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1004, "Not for this zone.")
	})
	app.Press("id:flatten-all")
	app.WaitFor("text:Not for this zone.", wait)
	if !app.Find("id:flatten-all").Props.Checked {
		t.Error("a refused change shows")
	}
	app.Press("id:open-dashboard")
	if want := "https://dash.cloudflare.com/?to=/:account/example.com/dns/settings"; len(app.OpenedURLs) != 1 || app.OpenedURLs[0] != want {
		t.Errorf("opened %v, want %s", app.OpenedURLs, want)
	}
}

// TestSettingsFree leaves flattening to the paid plans.
func TestSettingsFree(t *testing.T) {
	app := from(t, dns.View{Session: cftest.Demo().Session(), ZoneID: other, ZoneName: "example.com", Free: true}, 900, "id:open-settings")
	app.WaitFor("text:Needs a paid plan", wait)
	if app.Enabled("id:flatten-all") || !app.Enabled("id:multi-provider") {
		t.Error("the switches are not those of the free plan")
	}
}

// TestPhonePages has both pages within a phone's width, in both languages, with a name for every control.
func TestPhonePages(t *testing.T) {
	for _, locale := range []string{"en-US", "zh-CN"} {
		app := from(t, zone(cftest.Demo()), 360, "id:open-queries", nsgotest.Locale(locale))
		app.WaitFor("id:rank-1", wait)
		app.Press("id:rank-1")
		app.WaitFor("id:only-name", wait)
		app.WaitFor("id:rank-1", wait)
		named(t, app.Find("id:queries"), 360)
		app = from(t, zone(cftest.Demo()), 360, "id:open-settings", nsgotest.Locale(locale))
		app.WaitFor("id:servers", wait)
		named(t, app.Find("id:settings"), 360)
	}
}

// TestLookPages saves how the two pages look, on a platform's run.
func TestLookPages(t *testing.T) {
	for _, width := range []core.Points{900, 360} {
		app := from(t, zone(cftest.Demo()), width, "id:open-queries")
		app.WaitFor("id:rank-1", wait)
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("queries-%v", width))
		app.Press("id:by-answer")
		app.WaitFor("id:rank-2 >> text:No such name (NXDOMAIN)", wait)
		app.Press("id:rank-2")
		app.WaitFor("id:only-answer", wait)
		app.Press("id:by-name")
		app.WaitFor("id:rank-1 >> text:_dmarc.example.com", wait)
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("queries-one-%v", width))
		app = from(t, zone(cftest.Demo()), width, "id:open-settings")
		app.WaitFor("id:servers", wait)
		app.Advance(time.Second)
		app.Screenshot(fmt.Sprintf("settings-page-%v", width))
	}
}
