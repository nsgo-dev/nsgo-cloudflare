package zones_test

import (
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// An app shows the languages its own catalog has.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

func start(t *testing.T, s *cftest.Server, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	return show(t, zones.View{Session: s.Session(), AccountID: cftest.AccountID}, width, options...)
}

func show(t *testing.T, view core.Node, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	options = append([]nsgotest.Option{nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"})}, options...)
	return nsgotest.Start(t, func(*core.Scope) core.Node { return view }, options...)
}

// open goes to the demo's first website, and on to one of its pages.
func open(t *testing.T, app *nsgotest.App, page string) {
	t.Helper()
	app.WaitFor("text:example.com", 5*time.Second)
	app.Press("id:zone-" + cftest.ZoneID)
	app.WaitFor("id:chart", 5*time.Second)
	if page != "" {
		app.Press("id:page-" + page)
	}
}

func sent(s *cftest.Server, prefix string) int {
	n := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func TestClient(t *testing.T) {
	c, ctx := zones.NewClient(cftest.Demo().Session()), t.Context()
	list, err := c.List(ctx, cftest.AccountID)
	if err != nil || len(list) != 4 || list[0].Name != "acme-shop.example" {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if other, err := c.List(ctx, "f037e56e89293a057740de681ac9abbe"); err != nil || len(other) != 0 {
		t.Fatalf("another account's List = %+v, %v", other, err)
	}
	made, err := c.Create(ctx, cftest.AccountID, "new.example")
	if err != nil || made.Status != zones.StatusPending || len(made.NameServers) != 2 || made.AccountID != cftest.AccountID {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if err := c.CheckActivation(ctx, made.ID); err != nil {
		t.Fatal(err)
	}
	if z, err := c.SetPaused(ctx, made.ID, true); err != nil || !z.Paused {
		t.Fatalf("SetPaused = %+v, %v", z, err)
	}
	if err := c.Delete(ctx, made.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, made.ID); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("Get after Delete = %v", err)
	}
	packs, err := c.Certificates(ctx, cftest.ZoneID)
	if err != nil || len(packs) != 2 || packs[0].Status != "active" || packs[0].Expires.IsZero() || packs[1].Authority != "lets_encrypt" {
		t.Fatalf("Certificates = %+v, %v", packs, err)
	}
}

func TestSettings(t *testing.T) {
	s := cftest.Demo()
	c, ctx := zones.NewClient(s.Session()), t.Context()
	s.Handle("GET /zones/{zone}/settings/always_online", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	all, err := c.Settings(ctx, cftest.ZoneID, zones.BrowserCacheTTL, zones.IPv6, zones.AlwaysOnline, zones.TieredCache, zones.SmartTieredCache)
	if err != nil {
		t.Fatal(err)
	}
	if v := all[zones.BrowserCacheTTL]; v.Value != "14400" || !v.Editable {
		t.Errorf("a number reads as %+v", v)
	}
	if v := all[zones.IPv6]; v.Value != zones.On || v.Editable {
		t.Errorf("a setting the plan fixes reads as %+v", v)
	}
	if v := all[zones.AlwaysOnline]; v.Err == nil || v.Editable {
		t.Errorf("a refused setting reads as %+v", v)
	}
	if v := all[zones.SmartTieredCache]; v.Value != zones.Off || !v.Editable || v.Err != nil {
		t.Errorf("a topology never chosen reads as %+v", v)
	}
	var body string
	s.Handle("PATCH /zones/{zone}/settings/browser_cache_ttl", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Result(map[string]any{"id": "browser_cache_ttl", "value": 3600, "editable": true})
	})
	if v, err := c.Set(ctx, cftest.ZoneID, zones.BrowserCacheTTL, "3600"); err != nil || v.Value != "3600" || body != `{"value":3600}` {
		t.Errorf("Set = %+v, %v after sending %s", v, err, body)
	}
	for id, value := range map[string]string{zones.ChallengeTTL: "3600", zones.OriginHTTPVersion: "1", "ciphers": `["AES128-SHA"]`} {
		if v, err := c.Set(ctx, cftest.ZoneID, id, value); err != nil || v.Value != value {
			t.Errorf("Set %s = %+v, %v", id, v, err)
		}
	}
	if v, err := c.Set(ctx, cftest.ZoneID, zones.DevelopmentMode, zones.On); err != nil || time.Until(v.Until) < 2*time.Hour {
		t.Errorf("development mode = %+v, %v", v, err)
	}
	lost := zones.NewClient(session.New(session.Credentials{Token: "unknown"}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: s}}))
	if _, err := lost.Settings(ctx, cftest.ZoneID, zones.IPv6); session.KindOf(err) != session.KindSignedOut {
		t.Errorf("signed out, Settings = %v", err)
	}
}

// TestHSTS reads and writes the one setting that is an object.
func TestHSTS(t *testing.T) {
	s := cftest.Demo()
	c, ctx := zones.NewClient(s.Session()), t.Context()
	v, err := c.Setting(ctx, cftest.ZoneID, zones.SecurityHeader)
	if err != nil {
		t.Fatal(err)
	}
	if h, err := v.HSTS(); err != nil || h != (zones.HSTS{}) {
		t.Errorf("a new zone has %+v, %v", h, err)
	}
	want := zones.HSTS{Enabled: true, MaxAge: 180 * 24 * time.Hour, Subdomains: true, NoSniff: true}
	if v, err = c.SetHSTS(ctx, cftest.ZoneID, want); err != nil {
		t.Fatal(err)
	}
	if h, err := v.HSTS(); err != nil || h != want {
		t.Errorf("after setting %+v there is %+v, %v", want, h, err)
	}
	var body string
	s.Handle("PATCH /zones/{zone}/settings/security_header", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	if _, err := c.SetHSTS(ctx, cftest.ZoneID, want); session.KindOf(err) != session.KindForbidden {
		t.Errorf("refused, SetHSTS = %v", err)
	}
	if body != `{"value":{"strict_transport_security":{"enabled":true,"max_age":15552000,"include_subdomains":true,"preload":false,"nosniff":true}}}` {
		t.Errorf("SetHSTS sends %s", body)
	}
	if _, err := (zones.Setting{ID: zones.SSLMode, Value: "full"}).HSTS(); err == nil {
		t.Error("another setting reads as HSTS")
	}
}

// TestRetryCertificate asks where each certificate that waits, or waited too long, is validated again.
func TestRetryCertificate(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	list, err := c.Certificates(t.Context(), cftest.ZoneID)
	if err != nil || list[0].Retriable() || !list[1].Retriable() || len(list[1].Problems) != 1 {
		t.Fatalf("Certificates = %+v, %v", list, err)
	}
	if err := c.RetryCertificate(t.Context(), cftest.ZoneID, list[1]); err != nil {
		t.Fatal(err)
	}
	if list, err = c.Certificates(t.Context(), cftest.ZoneID); err != nil || len(list[1].Problems) != 0 {
		t.Errorf("after asking again there is %+v, %v", list[1], err)
	}
	var asked []string
	note := func(r *cftest.Request) cftest.Response {
		asked = append(asked, strings.TrimPrefix(r.URL.Path, "/client/v4/zones/"+cftest.ZoneID+"/ssl/")+" "+string(r.Body))
		return cftest.Result(map[string]any{})
	}
	s.Handle("PATCH /zones/{zone}/ssl/verification/{pack}", note)
	s.Handle("PATCH /zones/{zone}/ssl/certificate_packs/{pack}", note)
	for _, one := range []zones.Certificate{{ID: "a", Type: "advanced", Status: "pending_validation", Validation: "http"}, {ID: "b", Type: "advanced", Status: "validation_timed_out", Validation: "txt"},
		{ID: "c", Type: "universal", Status: "validation_timed_out", Validation: "txt"}, {ID: "d", Type: "universal", Status: "issuance_timed_out"}} {
		if !one.Retriable() {
			t.Errorf("%+v cannot be retried", one)
		}
		if err := c.RetryCertificate(t.Context(), cftest.ZoneID, one); err != nil {
			t.Error(err)
		}
	}
	if want := []string{`verification/a {"validation_method":"http"}`, "certificate_packs/b {}", `verification/c {"validation_method":"txt"}`, "verification/d {}"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q, not %q", asked, want)
	}
	for _, one := range []zones.Certificate{{Type: "advanced", Status: "issuance_timed_out"}, {Type: "universal", Status: "deletion_timed_out"}, {Type: "sni_custom", Status: "expired"}} {
		if one.Retriable() {
			t.Errorf("%+v can be retried", one)
		}
	}
}

func TestPurge(t *testing.T) {
	s := cftest.Demo()
	var bodies []string
	s.Handle("POST /zones/{zone}/purge_cache", func(r *cftest.Request) cftest.Response {
		bodies = append(bodies, string(r.Body))
		return cftest.Result(map[string]any{"id": "x"})
	})
	c := zones.NewClient(s.Session())
	if err := c.PurgeEverything(t.Context(), cftest.ZoneID); err != nil {
		t.Fatal(err)
	}
	p := zones.Purge{URLs: slices.Repeat([]string{"https://example.com/a"}, 101), Prefixes: []string{"example.com/b"}, Hosts: []string{"www.example.com"}, Tags: []string{"t"}}
	if err := c.Purge(t.Context(), cftest.ZoneID, p); err != nil {
		t.Fatal(err)
	}
	want := []string{`{"purge_everything":true}`, "", `{"files":["https://example.com/a"]}`, `{"prefixes":["example.com/b"]}`, `{"hosts":["www.example.com"]}`, `{"tags":["t"]}`}
	if len(bodies) != len(want) {
		t.Fatalf("%d requests: %v", len(bodies), bodies)
	}
	for i, w := range want {
		if w != "" && bodies[i] != w {
			t.Errorf("request %d is %s, not %s", i, bodies[i], w)
		}
	}
}

func TestTraffic(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	for p, n := range map[zones.Period]int{zones.Last24Hours: 24, zones.Last7Days: 7, zones.Last30Days: 30} {
		d, err := c.Traffic(t.Context(), cftest.ZoneID, p)
		if err != nil || len(d.Points) != n {
			t.Fatalf("period %d has %d points, %v", p, len(d.Points), err)
		}
		var sum int64
		for _, point := range d.Points {
			if point.Requests == 0 {
				t.Errorf("period %d has nothing at %v", p, point.Time)
			}
			sum += point.Requests
		}
		if sum != d.Total.Requests || d.Total.Visitors == 0 {
			t.Errorf("period %d totals %+v", p, d.Total)
		}
	}
	s.Handle("POST /graphql", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"zone does not have access to the path"}]}`))
	})
	if _, err := c.Traffic(t.Context(), cftest.ZoneID, zones.Last7Days); err == nil || !strings.Contains(err.Error(), "access") {
		t.Fatalf("a refused query answers %v", err)
	}
	s.Handle("POST /graphql", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"zones":[{"total":[],"points":[]}]}},"errors":null}`))
	})
	if d, err := c.Traffic(t.Context(), cftest.ZoneID, zones.Last7Days); err != nil || len(d.Points) != 7 || d.Total != (zones.Sums{}) {
		t.Fatalf("a quiet zone answers %+v, %v", d, err)
	}
}

// TestTop divides the traffic into the parts the chart's own totals have, and paths and hosts into those of the sampled requests.
func TestTop(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	for _, p := range []zones.Period{zones.Last24Hours, zones.Last7Days, zones.Last30Days} {
		d, err := c.Traffic(t.Context(), cftest.ZoneID, p)
		if err != nil {
			t.Fatal(err)
		}
		for by, first := range map[zones.Dimension]string{zones.ByCountry: "US", zones.ByStatus: "200", zones.ByPath: "/", zones.ByHost: "example.com", zones.ByBrowser: "Chrome", zones.ByContentType: "js"} {
			top, err := c.Top(t.Context(), cftest.ZoneID, by, p)
			if err != nil || len(top.Shares) == 0 || len(top.Shares) > zones.TopLimit || top.Shares[0].Name != first {
				t.Fatalf("period %d by %d = %+v, %v", p, by, top, err)
			}
			var sum int64
			for i, one := range top.Shares {
				sum += one.Count
				if i > 0 && one.Count > top.Shares[i-1].Count {
					t.Errorf("period %d by %d has %s after a smaller one", p, by, one.Name)
				}
			}
			if sum > top.Total {
				t.Errorf("period %d by %d has %d of %d", p, by, sum, top.Total)
			}
			if off := d.Total.Requests - top.Total; by == zones.ByStatus && (off < 0 || off > 10) {
				t.Errorf("period %d answered %d requests out of %d", p, top.Total, d.Total.Requests)
			}
		}
	}
	s.Handle("POST /graphql", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"zones":[{"maps":[],"all":[],"groups":[]}]}},"errors":null}`))
	})
	if top, err := c.Top(t.Context(), cftest.ZoneID, zones.ByPath, zones.Last7Days); err != nil || top.Total != 0 || len(top.Shares) != 0 {
		t.Fatalf("a quiet zone answers %+v, %v", top, err)
	}
}

// TestAdd opens a new website on the name servers it was given.
func TestAdd(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:example.com", 5*time.Second)
	app.Press("id:add")
	app.Type("id:zone-name", "example.com")
	app.Press("id:zone-form-submit")
	app.WaitFor("id:zone-form-error", 5*time.Second)
	app.Clear("id:zone-name")
	app.Type("id:zone-name", " https://Fresh。example:8443/path ")
	app.Press("id:zone-form-submit")
	app.WaitFor("id:setup", 5*time.Second)
	if app.Exists("id:chart") {
		t.Error("a pending website shows traffic")
	}
	if !app.Exists("id:setup >> id:dnssec-first") {
		t.Error("the setup does not warn of DNSSEC at the registrar")
	}
	app.Press("id:server-ada.ns.cloudflare.com >> role:button")
	if app.Clipboard != "ada.ns.cloudflare.com" {
		t.Errorf("the button copies %q", app.Clipboard)
	}
	app.Press("id:check")
	app.WaitFor("text:Cloudflare is checking", 5*time.Second)
	app.Press("id:find-records")
	// The scan goes on for a while after it found all.
	for end := time.Now().Add(10 * time.Second); !app.Exists("text:6 selected") || app.Exists("id:scan-again >> role:progressbar"); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the scan does not end")
		}
		app.Advance(time.Second)
	}
	app.Press("id:scan-add")
	app.WaitFor("id:record >> text:198.51.100.25", 5*time.Second)
	app.Press("label:Back")
	app.WaitFor("id:setup", 5*time.Second)
	app.Press("label:Back")
	app.WaitFor("text:fresh.example", 5*time.Second)
}

func TestSearch(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:launch.example.org", 5*time.Second)
	app.Type("id:search", "SHOP")
	app.WaitForGone("text:launch.example.org", 5*time.Second)
	app.Type("id:search", "x")
	app.WaitFor("id:no-match", 5*time.Second)
}

func TestDelete(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "")
	app.Press("label:More")
	app.Press("id:delete")
	if app.Enabled("id:confirm-action") {
		t.Fatal("a website is deleted without its name")
	}
	app.Type("id:confirm-name", "example.com")
	app.Press("id:confirm-action")
	app.WaitFor("id:add", 5*time.Second)
	app.WaitForGone("id:zone-"+cftest.ZoneID, 5*time.Second)
	if sent(s, "DELETE /zones/"+cftest.ZoneID) != 1 {
		t.Fatalf("sent %v", s.Requests())
	}
}

func TestQuickActions(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "")
	app.Press("id:purge-everything")
	app.Press("id:confirm-action")
	app.WaitFor("text:Cache purged", 5*time.Second)
	app.Press("id:development_mode")
	app.WaitFor("text:/^Until /", 5*time.Second)
	app.Press("id:security_level")
	app.WaitUntil(5*time.Second, func() bool { return sent(s, "PATCH /zones/"+cftest.ZoneID+"/settings/security_level") == 1 })
	app.Settle()
	app.Press("id:pause")
	app.Press("id:confirm-action")
	app.WaitFor("text:Paused", 5*time.Second)
	app.Press("id:pause")
	app.WaitForGone("text:Paused", 5*time.Second)
}

// TestUnderAttack goes back to the level from before.
func TestUnderAttack(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	if _, err := c.Set(t.Context(), cftest.ZoneID, zones.SecurityLevel, "high"); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	open(t, app, "")
	level := func() string { v, _ := c.Setting(t.Context(), cftest.ZoneID, zones.SecurityLevel); return v.Value }
	app.Press("id:security_level")
	app.WaitUntil(5*time.Second, func() bool { return level() == zones.UnderAttack && app.Enabled("id:security_level") })
	app.Press("id:security_level")
	app.WaitUntil(5*time.Second, func() bool { return level() == "high" })
}

// TestTLS13 brings 0-RTT back with TLS 1.3, which Cloudflare keeps in the one setting: "on" would turn it off.
func TestTLS13(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	if _, err := c.Set(t.Context(), cftest.ZoneID, zones.TLS13, "zrt"); err != nil {
		t.Fatal(err)
	}
	value := func(id string) string { v, _ := c.Setting(t.Context(), cftest.ZoneID, id); return v.Value }
	app := show(t, zones.SSL{Session: s.Session(), ZoneID: cftest.ZoneID}, 900)
	app.WaitFor("id:tls_1_3-row >> state:checked", 5*time.Second)
	app.Press("id:tls_1_3")
	app.WaitUntil(5*time.Second, func() bool { return value(zones.TLS13) == zones.Off })
	app.Settle()
	app.Press("id:tls_1_3")
	app.WaitUntil(5*time.Second, func() bool { return value(zones.TLS13) != zones.Off })
	if got := value(zones.TLS13); got != "zrt" || value(zones.ZeroRTT) != zones.On {
		t.Errorf("off and on again, TLS 1.3 is %q and 0-RTT %q", got, value(zones.ZeroRTT))
	}
}

// TestPartial asks for the record that proves a domain whose DNS stays elsewhere, not for other name servers.
func TestPartial(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": r.PathValue("zone"), "name": "example.com", "status": "pending", "type": "partial", "verification_key": "966215192-518620144",
			"name_servers": []string{"ada.ns.cloudflare.com", "bob.ns.cloudflare.com"}, "original_name_servers": []string{"ns1.example.net", "ns2.example.net"}, "plan": map[string]any{"name": "Business Website"}})
	})
	app := show(t, zones.ZoneView{Session: s.Session(), ZoneID: cftest.ZoneID}, 900)
	app.WaitFor("id:setup", 5*time.Second)
	if app.Exists("text:ada.ns.cloudflare.com") || app.Exists("text:registrar") || app.Exists("id:dnssec-first") {
		t.Error("a CNAME setup is told to change its name servers")
	}
	for _, text := range []string{"cloudflare-verify.example.com", "966215192-518620144"} {
		if !app.Exists("id:setup >> text:" + text) {
			t.Errorf("the setup does not show %s", text)
		}
	}
	app.Press("id:check")
	app.WaitFor("text:Cloudflare is checking", 5*time.Second)
	app.Press("label:More")
	app.Press("id:delete")
	app.WaitFor("id:confirm", 5*time.Second)
	if app.Exists("id:confirm >> text:registrar") {
		t.Error("the deletion speaks of a registrar that never named Cloudflare")
	}
}

// TestSecondary lets the name servers of the other provider stay.
func TestSecondary(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": r.PathValue("zone"), "name": "example.com", "status": "pending", "type": "secondary",
			"name_servers": []string{"ns0100.secondary.cloudflare.com"}, "original_name_servers": []string{"ns1.example.net"}, "plan": map[string]any{"name": "Enterprise Website"}})
	})
	app := show(t, zones.ZoneView{Session: s.Session(), ZoneID: cftest.ZoneID}, 900)
	app.WaitFor("id:setup >> text:other DNS provider may stay", 5*time.Second)
	if !app.Exists("id:setup >> text:ns0100.secondary.cloudflare.com") || app.Exists("text:Replac") {
		t.Error("the setup would drop the other provider")
	}
	if app.Exists("id:bring-records") {
		t.Error("the setup offers to bring the records that the other provider sends")
	}
	if app.Exists("id:dnssec-first") {
		t.Error("the setup turns off the DNSSEC of the provider that stays")
	}
}

// TestDNSSECFirst fits the warning before the name servers into a phone's width, and leaves it out once the website is active.
func TestDNSSECFirst(t *testing.T) {
	s := cftest.Demo()
	list, err := zones.NewClient(s.Session()).List(t.Context(), cftest.AccountID)
	i := slices.IndexFunc(list, func(z zones.Zone) bool { return z.Name == "launch.example.org" })
	if err != nil || i < 0 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	app := chinese(t, zones.ZoneView{Session: s.Session(), ZoneID: list[i].ID})
	app.WaitFor("id:dnssec-first >> text:先在注册商处关闭 DNSSEC", 5*time.Second)
	if !app.Exists("id:dnssec-first >> text:/48 小时/") {
		t.Error("nothing says to wait until resolvers have forgotten the old keys")
	}
	row, servers := app.Find("id:dnssec-first").Bounds(), app.Find("id:setup >> id:check").Bounds()
	if row.Origin.X < 0 || row.Origin.X+row.Size.Width > 360 || row.Origin.Y > servers.Origin.Y {
		t.Errorf("the warning stands at %v, and the button at %v", row, servers)
	}
	app = chinese(t, zones.ZoneView{Session: s.Session(), ZoneID: cftest.ZoneID})
	app.WaitFor("id:chart", 5*time.Second)
	if app.Exists("id:dnssec-first") {
		t.Error("an active website is told to turn DNSSEC off")
	}
}

// TestRollBack shows a refused change's reason and the value from before it.
func TestRollBack(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PATCH /zones/{zone}/settings/http3", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1007, "Invalid value for zone setting http3")
	})
	app := show(t, zones.Speed{Session: s.Session(), ZoneID: cftest.ZoneID}, 900, nsgotest.Size(900, 1200))
	app.WaitFor("id:http3", 5*time.Second)
	app.Press("id:http3")
	app.WaitFor("text:Invalid value for zone setting", 5*time.Second)
	if !app.Exists("id:http3-row >> state:checked") {
		t.Fatal("the switch keeps a change Cloudflare refused")
	}
	if app.Enabled("id:ipv6") || !app.Exists("id:ipv6-row >> text:Fixed by the plan") {
		t.Fatal("a setting the plan fixes can be pressed")
	}
}

// TestTwoChanges sends the last of what was picked while a change was on its way.
func TestTwoChanges(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	app := show(t, zones.SSL{Session: s.Session(), ZoneID: cftest.ZoneID}, 900)
	app.WaitFor("id:ssl-strict", 5*time.Second)
	app.Press("id:ssl-strict")
	app.Press("id:ssl-flexible")
	app.Press("id:ssl-strict")
	app.WaitUntil(5*time.Second, func() bool { v, _ := c.Setting(t.Context(), cftest.ZoneID, zones.SSLMode); return v.Value == "strict" })
	app.Settle()
	if !app.Exists("id:ssl-strict") || !app.Find("id:ssl-strict").Props.Checked {
		t.Fatal("the mode picked last is not the one checked")
	}
}

// gate holds the requests that hold matches until open closes, and answers the rest as the server does.
type gate struct {
	http.RoundTripper
	hold func(r *http.Request) bool
	open chan struct{}
}

func (g gate) RoundTrip(r *http.Request) (*http.Response, error) {
	if g.hold(r) {
		select {
		case <-g.open:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return g.RoundTripper.RoundTrip(r)
}

func (g gate) session() *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: g}})
}

// TestLeave sends what was picked last after the page is gone, and says there when Cloudflare refuses it.
func TestLeave(t *testing.T) {
	s := cftest.Demo()
	var held atomic.Int32
	g := gate{RoundTripper: s, hold: func(r *http.Request) bool {
		if r.Method == http.MethodPatch {
			held.Add(1)
		}
		return r.Method == http.MethodPatch
	}, open: make(chan struct{})}
	app := show(t, zones.View{Session: g.session(), AccountID: cftest.AccountID}, 900, nsgotest.Size(900, 1200))
	open(t, app, "speed")
	app.WaitFor("id:http3", 5*time.Second)
	app.Press("id:http3")
	// Two changes before the first is on its way go as one.
	app.WaitUntil(5*time.Second, func() bool { return held.Load() == 1 })
	app.Press("id:http3")
	app.Press("id:brotli")
	s.Handle("PATCH /zones/{zone}/settings/brotli", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1007, "Invalid value for zone setting brotli")
	})
	app.Press("label:Back")
	app.WaitForGone("id:http3", 5*time.Second)
	close(g.open)
	app.WaitFor("text:Invalid value for zone setting brotli", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return sent(s, "PATCH /zones/"+cftest.ZoneID+"/settings/http3") == 2 })
	if v, err := zones.NewClient(s.Session()).Setting(t.Context(), cftest.ZoneID, zones.HTTP3); err != nil || v.Value != zones.On {
		t.Fatalf("the setting is %+v, %v, not the one picked last", v, err)
	}
}

// TestForbiddenActions says why the overview's switches cannot be pressed, in their rows.
func TestForbiddenActions(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/settings/{setting}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app := start(t, s, 900)
	open(t, app, "")
	app.WaitFor("id:security_level-row >> text:/lacks the permission/", 5*time.Second)
	if app.Enabled("id:security_level") || app.Enabled("id:development_mode") {
		t.Fatal("a refused setting can be pressed")
	}
}

// TestForbidden shows a page a token may not read as disabled, with the reason once.
func TestForbidden(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/settings/{setting}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app := show(t, zones.Speed{Session: s.Session(), ZoneID: cftest.ZoneID}, 390, nsgotest.Size(390, 1200))
	app.WaitFor("id:refused", 5*time.Second)
	if app.Enabled("id:websockets") || app.Exists("id:websockets-row >> text:/lacks the permission/") {
		t.Fatal("a refused setting is not just disabled")
	}
	app = show(t, zones.SSL{Session: s.Session(), ZoneID: cftest.ZoneID}, 390, nsgotest.Size(390, 1200))
	app.WaitFor("id:security_header-row >> text:—", 5*time.Second)
}

func TestCaching(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "caching")
	app.WaitFor("id:purge-custom", 5*time.Second)
	app.Press("id:purge-custom")
	app.Type("id:purge-lines", "example.com/app.css")
	if app.Enabled("id:purge-form-submit") {
		t.Fatal("an address without a scheme can be purged by URL")
	}
	app.Press("id:purge-prefix")
	s.Handle("POST /zones/{zone}/purge_cache", func(r *cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1134, "Purge by prefix is not available on this plan")
	})
	app.Press("id:purge-form-submit")
	app.WaitFor("id:purge-form-error", 5*time.Second)
	app.Press("id:purge-form-cancel")
	app.Press("id:tiered_caching")
	app.WaitForGone("id:tiered_cache_smart_topology_enable", 5*time.Second)
	app.Press("label:Back")
	app.WaitFor("id:chart", 5*time.Second)
}

func TestCertificates(t *testing.T) {
	app := show(t, zones.SSL{Session: cftest.Demo().Session(), ZoneID: cftest.ZoneID}, 900, nsgotest.Size(900, 1200))
	app.WaitFor("text:Universal · until", 5*time.Second)
	app.Press("text:Universal · until")
	app.WaitFor("id:certificate >> text:Google Trust Services", 5*time.Second)
	if app.Exists("id:validate") {
		t.Error("a certificate that answers can be validated again")
	}
}

// TestValidateAgain asks for a stuck certificate's validation from the dialog that says what is wrong with it.
func TestValidateAgain(t *testing.T) {
	s := cftest.Demo()
	app := show(t, zones.SSL{Session: s.Session(), ZoneID: cftest.ZoneID}, 360, nsgotest.Size(360, 1200))
	app.WaitFor("text:*.api.example.com", 5*time.Second)
	app.Press("text:*.api.example.com")
	app.WaitFor("id:certificate >> text:SERVFAIL", 5*time.Second)
	fits(t, app, "id:validate", 360)
	allow := false
	s.Handle("PATCH /zones/{zone}/ssl/verification/{pack}", func(*cftest.Request) cftest.Response {
		if allow {
			return cftest.Result(map[string]any{"status": "pending_validation", "validation_method": "txt"})
		}
		return cftest.Refuse(http.StatusTooManyRequests, 10429, "Too many requests")
	})
	app.Press("id:validate")
	app.WaitFor("id:validate-error", 5*time.Second)
	allow = true
	app.Press("id:validate")
	app.WaitFor("text:Cloudflare is validating", 5*time.Second)
	app.WaitForGone("id:certificate", 5*time.Second)
}

// TestTimedOut says in the user's language that a certificate's validation took too long, and asks for it again where such a pack is restarted.
func TestTimedOut(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/ssl/certificate_packs", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": "late", "type": "advanced", "status": "validation_timed_out", "hosts": []string{"late.example.com"}, "validation_method": "txt", "certificates": nil, "validation_errors": nil}})
	})
	s.Handle("PATCH /zones/{zone}/ssl/certificate_packs/{pack}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "late", "status": "pending_validation"})
	})
	app := chinese(t, zones.SSL{Session: s.Session(), ZoneID: cftest.ZoneID})
	app.WaitFor("id:certificate-late >> text:已超时", 5*time.Second)
	app.Press("id:certificate-late")
	app.WaitFor("id:certificate >> text:已超时", 5*time.Second)
	app.Press("id:validate")
	app.WaitFor("text:Cloudflare 正在重新验证域名", 5*time.Second)
	if sent(s, "PATCH /zones/"+cftest.ZoneID+"/ssl/certificate_packs/late") != 1 {
		t.Errorf("asked %q", s.Requests())
	}
}

// TestUniversalSSL asks before the certificate goes, and not before a new one is ordered.
func TestUniversalSSL(t *testing.T) {
	s := cftest.Demo()
	app := show(t, zones.SSL{Session: s.Session(), ZoneID: cftest.ZoneID}, 900, nsgotest.Size(900, 1200))
	app.WaitFor("id:universal-row >> state:checked", 5*time.Second)
	app.WaitFor("text:Universal · until", 5*time.Second)
	app.Press("id:universal")
	app.WaitFor("id:confirm >> text:no other certificate covers", 5*time.Second)
	app.Press("id:confirm-cancel")
	if sent(s, "PATCH") != 0 || !app.Exists("id:universal-row >> state:checked") {
		t.Fatal("the certificate goes without a yes")
	}
	app.Press("id:universal")
	app.Press("id:confirm-action")
	app.WaitForGone("text:Universal · until", 5*time.Second)
	app.WaitForGone("id:universal-row >> state:checked", 5*time.Second)
	app.Press("id:universal")
	app.WaitFor("text:/^Universal$/", 5*time.Second)
	s.Handle("PATCH /zones/{zone}/ssl/universal/settings", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app.Press("id:universal")
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", 5*time.Second)
}

// TestHSTSForm holds browsers to HTTPS only after the user agreed, and lets them go without asking.
func TestHSTSForm(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	app := show(t, zones.SSL{Session: s.Session(), ZoneID: cftest.ZoneID}, 360, nsgotest.Size(360, 1200))
	app.WaitFor("id:security_header-row >> text:Off", 5*time.Second)
	if label := app.Find("id:security_header").Props.Label; label != "Change HSTS" {
		t.Errorf("the button reads %q", label)
	}
	app.Press("id:security_header")
	app.WaitFor("id:hsts-on", 5*time.Second)
	if app.Exists("id:hsts-warning") || app.Exists("id:hsts-subdomains") {
		t.Error("the form speaks of what is off")
	}
	app.Press("id:hsts-on")
	app.WaitFor("id:hsts-warning", 5*time.Second)
	app.Press("id:hsts-subdomains")
	if app.Enabled("id:hsts-form-submit") {
		t.Fatal("HSTS goes on before the user agreed")
	}
	fits(t, app, "id:hsts-warning", 360)
	fits(t, app, "id:hsts-age", 360)
	app.Press("id:hsts-sure")
	app.Press("id:hsts-form-submit")
	app.WaitFor("id:security_header-row >> text:On for 30 days", 5*time.Second)
	v, err := c.Setting(t.Context(), cftest.ZoneID, zones.SecurityHeader)
	if err != nil {
		t.Fatal(err)
	}
	if h, err := v.HSTS(); err != nil || h != (zones.HSTS{Enabled: true, MaxAge: 30 * 24 * time.Hour, Subdomains: true}) {
		t.Errorf("HSTS is %+v, %v", h, err)
	}
	app.Press("id:security_header")
	app.WaitFor("id:hsts-subdomains", 5*time.Second)
	if app.Exists("id:hsts-warning") {
		t.Error("the form warns before anything changed")
	}
	// Less than browsers are held to needs no warning, more does.
	app.Press("id:hsts-subdomains")
	if !app.Enabled("id:hsts-form-submit") {
		t.Error("letting go of the subdomains needs a yes")
	}
	app.Press("id:hsts-preload")
	app.WaitFor("id:hsts-warning", 5*time.Second)
	app.Press("id:hsts-on")
	app.WaitFor("id:hsts-later", 5*time.Second)
	s.Handle("PATCH /zones/{zone}/settings/security_header", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1007, "Invalid value for zone setting security_header")
	})
	app.Press("id:hsts-form-submit")
	app.WaitFor("id:hsts-form-error", 5*time.Second)
}

// TestSecurity changes each setting of the page in a phone's width, and takes back what Cloudflare refuses.
func TestSecurity(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	value := func(id string) string { v, _ := c.Setting(t.Context(), cftest.ZoneID, id); return v.Value }
	app := show(t, zones.Security{Session: s.Session(), ZoneID: cftest.ZoneID}, 360)
	app.WaitFor("id:browser_check", 5*time.Second)
	for id, label := range map[string]string{zones.BrowserCheck: "Browser integrity check", zones.ChallengeTTL: "Challenge passage", zones.EmailObfuscation: "Email address obfuscation", zones.HotlinkProtection: "Hotlink protection"} {
		if got := app.Find("id:" + id).Props.Label; got != label {
			t.Errorf("%s reads %q", id, got)
		}
		fits(t, app, "id:"+id+"-row", 360)
		fits(t, app, "id:"+id, 360)
	}
	app.Press("id:browser_check")
	app.WaitUntil(5*time.Second, func() bool { return value(zones.BrowserCheck) == zones.Off })
	app.Press("id:hotlink_protection")
	app.WaitUntil(5*time.Second, func() bool { return value(zones.HotlinkProtection) == zones.On })
	app.Press("id:challenge_ttl")
	app.Press("role:option 45 minutes")
	app.WaitUntil(5*time.Second, func() bool { return value(zones.ChallengeTTL) == "2700" })
	s.Handle("PATCH /zones/{zone}/settings/email_obfuscation", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app.Press("id:email_obfuscation")
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	if !app.Exists("id:email_obfuscation-row >> state:checked") {
		t.Error("the switch keeps a change Cloudflare refused")
	}
	if _, err := c.Set(t.Context(), cftest.ZoneID, zones.ChallengeTTL, "600"); err == nil {
		t.Error("a time Cloudflare does not take is set")
	}
}

// TestSpeed changes what Cloudflare does to pages, images and connections, in a phone's width.
func TestSpeed(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	value := func(id string) string { v, _ := c.Setting(t.Context(), cftest.ZoneID, id); return v.Value }
	if _, err := c.Set(t.Context(), cftest.ZoneID, zones.HTTP2Priorities, "custom"); err != nil {
		t.Fatal(err)
	}
	app := show(t, zones.Speed{Session: s.Session(), ZoneID: cftest.ZoneID}, 360, nsgotest.Size(360, 1200))
	app.WaitFor("id:rocket_loader", 5*time.Second)
	for id, label := range map[string]string{zones.RocketLoader: "Rocket Loader", zones.SpeedBrain: "Speed Brain", zones.CloudflareFonts: "Cloudflare Fonts", zones.Polish: "Polish", zones.WebP: "Convert to WebP", zones.AVIF: "Convert to AVIF",
		zones.HTTP2: "HTTP/2", zones.HTTP2Priorities: "Enhanced HTTP/2 prioritization", zones.OriginHTTPVersion: "HTTP/2 to origin", zones.PseudoIPv4: "Pseudo IPv4", zones.IPGeolocation: "Send the visitor's country", zones.OnionRouting: "Onion routing for Tor"} {
		if got := app.Find("id:" + id).Props.Label; got != label {
			t.Errorf("%s reads %q", id, got)
		}
		fits(t, app, "id:"+id+"-row", 360)
		fits(t, app, "id:"+id, 360)
	}
	for _, change := range []struct{ id, want string }{{zones.RocketLoader, zones.On}, {zones.SpeedBrain, zones.Off}, {zones.CloudflareFonts, zones.On}, {zones.AVIF, zones.On}, {zones.HTTP2, zones.Off}, {zones.OriginHTTPVersion, "1"}, {zones.OriginHTTPVersion, "2"}, {zones.IPGeolocation, zones.Off}, {zones.OnionRouting, zones.Off},
		// An order that Workers give comes back as it was.
		{zones.HTTP2Priorities, zones.Off}, {zones.HTTP2Priorities, "custom"}} {
		app.Press("id:" + change.id)
		app.WaitUntil(5*time.Second, func() bool { return value(change.id) == change.want && app.Enabled("id:"+change.id) })
	}
	app.Press("id:pseudo_ipv4")
	app.Press("role:option Overwrite headers")
	app.WaitUntil(5*time.Second, func() bool { return value(zones.PseudoIPv4) == "overwrite_header" })
	app.Press("id:polish")
	app.Press("role:option Lossy")
	app.WaitUntil(5*time.Second, func() bool { return value(zones.Polish) == "lossy" && app.Enabled("id:polish") })
	app.Press("id:polish")
	app.Press("role:option Off")
	app.WaitForGone("id:webp", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return value(zones.Polish) == zones.Off })
	s.Handle("PATCH /zones/{zone}/settings/rocket_loader", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1007, "Invalid value for zone setting rocket_loader")
	})
	app.Press("id:rocket_loader")
	app.WaitFor("text:Invalid value for zone setting rocket_loader", 5*time.Second)
	if !app.Exists("id:rocket_loader-row >> state:checked") {
		t.Error("the switch keeps a change Cloudflare refused")
	}
}

// TestSpeedFree says what the free plan fixes.
func TestSpeedFree(t *testing.T) {
	s := cftest.Demo()
	list, err := zones.NewClient(s.Session()).List(t.Context(), cftest.AccountID)
	i := slices.IndexFunc(list, func(z zones.Zone) bool { return z.Name == "acme-shop.example" })
	if err != nil || i < 0 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	app := show(t, zones.Speed{Session: s.Session(), ZoneID: list[i].ID}, 900, nsgotest.Size(900, 1200))
	app.WaitFor("id:polish-row >> text:Fixed by the plan", 5*time.Second)
	for _, id := range []string{zones.Polish, zones.HTTP2, zones.HTTP2Priorities} {
		if app.Enabled("id:" + id) {
			t.Errorf("%s can be changed on the free plan", id)
		}
	}
	if !app.Enabled("id:rocket_loader") || app.Exists("id:webp") {
		t.Error("the free plan has too little, or a format for images nothing converts")
	}
}

func TestChart(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "")
	if label := app.Find("id:chart").Props.Label; !strings.HasPrefix(label, "Requests: ") || !strings.Contains(label, "Most at") {
		t.Errorf("the chart's label is %q", label)
	}
	app.Press("id:metric-bandwidth")
	app.Press("id:period-month")
	app.WaitUntil(5*time.Second, func() bool {
		label := app.Find("id:chart").Props.Label
		// Cloudflare counts days in UTC, which are not the user's.
		return strings.HasPrefix(label, "Bandwidth: 1") && strings.Contains(label, " UTC: ")
	})
}

// TestBreakdown shows what the traffic is made of, each part with its number and its share.
func TestBreakdown(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "")
	app.WaitFor("id:share-US >> text:/ · 34.1%$/", 5*time.Second)
	if app.Exists("id:share-BR") {
		t.Error("the breakdown is long before anyone asked")
	}
	app.Press("id:more-shares")
	app.WaitFor("id:share-T1 >> text:Tor", 5*time.Second)
	meter := func(name string) core.Points {
		return app.Find("id:share-" + name).Children[0].Children[1].Bounds().Size.Width
	}
	if most, least := meter("US"), meter("T1"); most != least {
		t.Errorf("the meters are %v and %v wide, so that they cannot be compared", most, least)
	}
	if app.Exists("id:more-shares") {
		t.Error("there is more to show after all of it")
	}
	app.Press("id:by-status")
	app.WaitFor("id:share-404 >> text:404 Not Found", 5*time.Second)
	app.Press("id:more-shares")
	app.WaitFor("id:share-522 >> text:522 Connection Timed Out", 5*time.Second)
	app.Press("id:by-host")
	app.WaitFor("id:share-api.example.com", 5*time.Second)
	day := app.Find("id:share-api.example.com >> text:%").Text
	app.Press("id:period-month")
	app.WaitUntil(5*time.Second, func() bool { return app.Find("id:share-api.example.com >> text:%").Text != day })
	app.WaitFor("id:shares >> text:Requests", 5*time.Second)
	app.Press("id:by-browser")
	app.WaitFor("text:Counted in page views", 5*time.Second)
	if label := app.Find("id:by-browser").Props.Label; label != "Browsers" {
		t.Errorf("the tab reads %q", label)
	}
}

// TestBreakdownRefused says in its place that one part is refused, while the chart and the others show.
func TestBreakdownRefused(t *testing.T) {
	s := cftest.Demo()
	refused := true
	s.HandleGraphQL("httpRequestsAdaptiveGroups", func(*cftest.Request) cftest.Response {
		if !refused {
			return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"zones":[{"all":[{"count":4}],"groups":[{"count":3,"dimensions":{"name":""}},{"count":1,"dimensions":{"name":"/a"}}]}]}},"errors":null}`))
		}
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"zone does not have access to the path"}]}`))
	})
	app := start(t, s, 360)
	open(t, app, "")
	app.WaitFor("id:share-US", 5*time.Second)
	app.Press("id:by-path")
	app.WaitFor("id:failure >> text:does not have access to the path", 5*time.Second)
	if !app.Exists("id:chart") {
		t.Error("the chart goes with the paths")
	}
	refused = false
	app.Press("id:retry")
	app.WaitFor("id:share- >> text:Unknown", 5*time.Second)
	if !app.Exists("id:share- >> text:3 · 75%") {
		t.Error("the share is not that of all requests")
	}
	fits(t, app, "id:shares", 360)
}

// fits fails when what the selector finds, or anything in it, reaches past the window's edges.
func fits(t *testing.T, app *nsgotest.App, selector string, width core.Points) {
	t.Helper()
	var check func(v *nsgotest.View)
	check = func(v *nsgotest.View) {
		if b := v.Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width+0.5 {
			t.Errorf("%s has %s%q from %v to %v in a window of %v", selector, v.Props.TestID, v.Text, b.Origin.X, b.Origin.X+b.Size.Width, width)
		}
		for _, c := range v.Children {
			check(c)
		}
	}
	check(app.Find(selector))
}

// chinese shows view in Chinese.
func chinese(t *testing.T, view core.Node) *nsgotest.App {
	t.Helper()
	return show(t, view, 360, nsgotest.Size(360, 1200), nsgotest.Locale("zh-CN"))
}

// TestUnknown names in the user's language what Cloudflare calls unknown.
func TestUnknown(t *testing.T) {
	app := chinese(t, zones.ZoneView{Session: cftest.Demo().Session(), ZoneID: cftest.ZoneID})
	app.WaitFor("id:by-browser", 5*time.Second)
	app.Press("id:by-browser")
	app.WaitFor("id:more-shares", 5*time.Second)
	app.WaitFor("id:share-Chrome", 5*time.Second)
	app.Press("id:more-shares")
	app.WaitFor("id:share-Unknown >> text:未知", 5*time.Second)
}

// TestZoneView is one website alone, with a page of the app's own, inside a view it goes back from.
func TestZoneView(t *testing.T) {
	left := false
	pages := append(zones.Pages(), zones.Page{ID: "own", Title: func(*core.Scope) string { return "Own" }, Icon: lucide.Box, View: func(_ *session.Session, z zones.Zone, back func()) core.Node {
		return core.View{TestID: "own-" + z.Name, OnPress: func(core.PressEvent) { back() }, Role: core.RoleButton, Style: core.Style{Width: core.Pt(50), Height: core.Pt(50)}}
	}})
	app := show(t, zones.ZoneView{Session: cftest.Demo().Session(), ZoneID: cftest.ZoneID, Pages: pages, Back: func() { left = true }}, 900)
	app.WaitFor("id:page-own", 5*time.Second)
	app.Press("id:page-own")
	app.Press("id:own-example.com")
	app.WaitFor("id:page-dns", 5*time.Second)
	app.Press("id:page-dns")
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("label:Back")
	app.WaitFor("id:page-dns", 5*time.Second)
	app.Press("id:leave")
	if !left {
		t.Fatal("Back did not run")
	}
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized")
	})
	app := start(t, s, 390)
	app.WaitFor("id:failure", 5*time.Second)
	s.Handle("GET /zones", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", 5*time.Second)
}

func TestLook(t *testing.T) {
	desktop := func(t *testing.T, width, height core.Points, dark bool) *nsgotest.App {
		t.Helper()
		return nsgotest.Start(t, func(cx *core.Scope) core.Node {
			if dark {
				cx.SetAppearance(core.AppearanceDark)
			}
			return zones.View{Session: cftest.Demo().Session(), AccountID: cftest.AccountID}
		}, nsgotest.Size(width, height), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	}
	t.Run("pages", func(t *testing.T) {
		app := desktop(t, 940, 980, false)
		app.WaitFor("text:example.com", 5*time.Second)
		app.Screenshot("list")
		open(t, app, "")
		app.Hover("id:chart")
		app.Advance(time.Second)
		app.Screenshot("overview")
		app.Press("id:by-status")
		app.WaitFor("id:share-404", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot("breakdown")
		for _, page := range []string{"caching", "ssl", "security", "speed"} {
			app.Press("id:page-" + page)
			app.Advance(time.Second)
			app.Screenshot(page)
			app.Press("label:Back")
		}
	})
	t.Run("dialogs", func(t *testing.T) {
		app := desktop(t, 940, 700, false)
		app.WaitFor("text:launch.example.org", 5*time.Second)
		app.Press("id:add")
		app.Advance(time.Second)
		app.Screenshot("add")
		app.Press("id:zone-form-cancel")
		app.Press("text:launch.example.org")
		app.WaitFor("id:setup", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot("pending")
		app.Press("id:page-caching")
		app.WaitFor("id:purge-custom", 5*time.Second)
		app.Press("id:purge-custom")
		app.Advance(time.Second)
		app.Screenshot("purge")
		app.Press("id:purge-form-cancel")
		app.Press("label:Back")
		app.Press("label:More")
		app.Press("id:delete")
		app.Advance(time.Second)
		app.Screenshot("delete")
	})
	t.Run("ssl", func(t *testing.T) {
		for width, name := range map[core.Points]string{940: "", 390: "phone-"} {
			app := desktop(t, width, 1100, false)
			open(t, app, "ssl")
			app.WaitFor("id:security_header", 5*time.Second)
			app.Press("id:security_header")
			app.Press("id:hsts-on")
			app.Advance(time.Second)
			app.Screenshot(name + "hsts")
			app.Press("id:hsts-form-cancel")
			app.Press("text:*.api.example.com")
			app.Advance(time.Second)
			app.Screenshot(name + "certificate-pending")
			app.Press("id:certificate-close")
			app.Press("id:universal")
			app.Advance(time.Second)
			app.Screenshot(name + "universal")
			app.Press("id:confirm-cancel")
			app.ScrollIntoView("id:create-origin")
			app.Press("id:create-origin")
			app.Advance(time.Second)
			app.Screenshot(name + "origin-create")
			app.Press("id:origin-form-submit")
			app.WaitFor("id:origin-made", 5*time.Second)
			app.Advance(time.Second)
			app.Screenshot(name + "origin-made")
			app.Press("id:origin-done")
			app.WaitForGone("id:origin-made", 5*time.Second)
			app.Advance(time.Second)
			app.ScrollIntoView("id:create-origin")
			app.Screenshot(name + "origins")
			app.Press("id:origin-certificates >> text:api.example.com")
			app.Advance(time.Second)
			app.Screenshot(name + "origin")
		}
	})
	t.Run("network", func(t *testing.T) {
		for width, name := range map[core.Points]string{940: "", 360: "phone-"} {
			app := desktop(t, width, 700, false)
			open(t, app, "speed")
			app.WaitFor("id:opportunistic_onion", 5*time.Second)
			app.ScrollIntoView("id:opportunistic_onion")
			app.Advance(time.Second)
			app.Screenshot(name + "network")
		}
	})
	t.Run("health", func(t *testing.T) {
		for width, name := range map[core.Points]string{940: "", 360: "phone-"} {
			app := desktop(t, width, 900, false)
			open(t, app, "health")
			app.WaitFor("text:api-origin", 5*time.Second)
			app.Advance(time.Second)
			app.Screenshot(name + "health")
			app.Press("text:api-origin")
			app.WaitFor("id:check-form", 5*time.Second)
			app.Advance(time.Second)
			app.Screenshot(name + "health-check")
			app.ScrollIntoView("id:region-" + zones.AllRegions)
			app.Advance(time.Second)
			app.Screenshot(name + "health-check-end")
		}
	})
	t.Run("phone", func(t *testing.T) {
		app := desktop(t, 390, 1100, false)
		app.WaitFor("text:example.com", 5*time.Second)
		app.Screenshot("phone-list")
		open(t, app, "")
		app.Press("id:period-month")
		app.Advance(time.Second)
		app.Screenshot("phone")
		app.Press("id:by-path")
		app.WaitFor("id:share-/products", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot("phone-breakdown")
		app.Press("id:page-ssl")
		app.WaitFor("text:Universal · until", 5*time.Second)
		app.Screenshot("phone-ssl")
		app.Press("text:Universal · until")
		app.Advance(time.Second)
		app.Screenshot("phone-certificate")
		app.Press("id:certificate-close")
		for _, page := range []string{"security", "speed"} {
			app.Press("label:Back")
			app.Press("id:page-" + page)
			app.Advance(time.Second)
			app.Screenshot("phone-" + page)
		}
	})
	t.Run("phone pending", func(t *testing.T) {
		app := desktop(t, 360, 780, false)
		app.WaitFor("text:launch.example.org", 5*time.Second)
		app.Press("text:launch.example.org")
		app.WaitFor("id:setup", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot("phone-pending")
	})
	t.Run("refused", func(t *testing.T) {
		s := cftest.Demo()
		no := func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
		}
		for _, path := range []string{"GET /zones/{zone}/settings/{setting}", "GET /zones/{zone}/ssl/certificate_packs", "POST /graphql"} {
			s.Handle(path, no)
		}
		app := start(t, s, 940, nsgotest.Size(940, 980))
		app.WaitFor("text:example.com", 5*time.Second)
		app.Press("id:zone-" + cftest.ZoneID)
		app.WaitFor("id:failure", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot("refused")
		app.Press("id:page-ssl")
		app.WaitFor("id:failure", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot("refused-ssl")
	})
	t.Run("chinese", func(t *testing.T) {
		app := start(t, cftest.Demo(), 390, nsgotest.Size(390, 1100), nsgotest.Locale("zh-CN"))
		open(t, app, "")
		app.Advance(time.Second)
		app.Screenshot("chinese")
		app.Press("id:page-caching")
		app.Advance(time.Second)
		app.Screenshot("chinese-caching")
	})
	t.Run("dark", func(t *testing.T) {
		app := desktop(t, 940, 980, true)
		open(t, app, "")
		app.Press("id:metric-bandwidth")
		app.Press("id:period-week")
		app.Advance(time.Second)
		app.Screenshot("dark")
	})
}
