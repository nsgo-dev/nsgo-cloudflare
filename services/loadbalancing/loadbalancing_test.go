package loadbalancing_test

import (
	"encoding/json"
	"errors"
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
	"github.com/nsgo-dev/nsgo-cloudflare/internal/patient"
	"github.com/nsgo-dev/nsgo-cloudflare/services/loadbalancing"
)

func TestMain(m *testing.M) {
	// An app shows the languages its own catalog has.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

func start(t *testing.T, s *cftest.Server, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	view := loadbalancing.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID}
	options = append([]nsgotest.Option{nsgotest.Size(width, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"})}, options...)
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return view }, options...)
	return app
}

// ready is start once the lists and the pools' health are there.
func ready(t *testing.T, s *cftest.Server, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, options...)
	app.WaitFor("text:www.example.com", 5*time.Second)
	return app
}

func named[T any](t *testing.T, list []T, err error, is func(T) bool) T {
	t.Helper()
	i := slices.IndexFunc(list, is)
	if err != nil || i < 0 {
		t.Fatalf("it is not in %+v, %v", list, err)
	}
	return list[i]
}

// TestClient reads what the account has, and its health.
func TestClient(t *testing.T) {
	c, ctx := loadbalancing.NewClient(cftest.Demo().Session()), t.Context()
	balancers, err := c.Balancers(ctx, cftest.ZoneID)
	www := named(t, balancers, err, func(b loadbalancing.Balancer) bool { return b.Name == "www.example.com" })
	if !www.Enabled || !www.Proxied || len(www.Pools) != 2 || www.Fallback != www.Pools[1] || www.Steering != loadbalancing.SteerOff || www.Affinity != loadbalancing.AffinityNone || www.Mapped {
		t.Errorf("www is %+v", www)
	}
	if api := named(t, balancers, err, func(b loadbalancing.Balancer) bool { return b.Name == "api.example.com" }); !api.Mapped || api.Affinity != loadbalancing.AffinityCookie {
		t.Errorf("api is %+v", api)
	}
	pools, err := c.Pools(ctx, cftest.AccountID)
	europe := named(t, pools, err, func(p loadbalancing.Pool) bool { return p.Name == "europe" })
	if europe.ID != www.Pools[0] || len(europe.Origins) != 3 || europe.Origins[2].Enabled || europe.Origins[0].Weight != 1 || europe.Least != 1 || len(europe.Regions) != 2 {
		t.Errorf("europe is %+v", europe)
	}
	health, err := c.Health(ctx, cftest.AccountID, europe)
	if err != nil || health.Pool != loadbalancing.Degraded || health.Origins["192.0.2.11"].Health != loadbalancing.Healthy || health.Origins["192.0.2.11"].Took == 0 || health.Origins["192.0.2.12"].Failure != "HTTP timeout occurred" {
		t.Errorf("Health = %+v, %v", health, err)
	}
	europe.Least = 2
	if health, err = c.Health(ctx, cftest.AccountID, europe); err != nil || health.Pool != loadbalancing.Down {
		t.Errorf("with two of two needed it is %+v, %v", health, err)
	}
	if all := c.Healths(ctx, cftest.AccountID, pools); len(all) != 2 {
		t.Errorf("Healths = %+v", all)
	}
	monitors, err := c.Monitors(ctx, cftest.AccountID)
	web := named(t, monitors, err, func(m loadbalancing.Monitor) bool { return m.ID == europe.Monitor })
	if web.Type != loadbalancing.CheckHTTPS || web.HTTP.Path != "/healthz" || web.HTTP.Host != "example.com" || web.HTTP.Codes != "2xx" {
		t.Errorf("the monitor is %+v", web)
	}
}

// TestSparse takes answers without what they usually have.
func TestSparse(t *testing.T) {
	s := cftest.Demo()
	for path, result := range map[string]any{
		"GET /zones/{zone}/load_balancers":                           []any{map[string]any{"id": "b", "name": "www.example.com"}, map[string]any{"id": "g", "name": "zones.example.com", "steering_policy": "", "region_pools": map[string]any{"WEU": []string{"p"}}}},
		"GET /accounts/{account}/load_balancers/pools":               []any{map[string]any{"id": "p", "name": "p", "origins": []any{map[string]any{"address": "192.0.2.1"}}}},
		"GET /accounts/{account}/load_balancers/monitors":            nil,
		"GET /accounts/{account}/load_balancers/pools/{pool}/health": nil,
	} {
		s.Handle(path, func(*cftest.Request) cftest.Response { return cftest.Result(result) })
	}
	c, ctx := loadbalancing.NewClient(s.Session()), t.Context()
	if list, err := c.Balancers(ctx, "z"); err != nil || !list[0].Enabled || list[0].Affinity != loadbalancing.AffinityNone || list[0].Steering != loadbalancing.SteerOff || list[1].Steering != loadbalancing.SteerRegion {
		t.Errorf("Balancers = %+v, %v", list, err)
	}
	pools, err := c.Pools(ctx, "a")
	if err != nil || !pools[0].Enabled || !pools[0].Origins[0].Enabled || pools[0].Origins[0].Weight != 1 {
		t.Fatalf("Pools = %+v, %v", pools, err)
	}
	if h, err := c.Health(ctx, "a", pools[0]); err != nil || h.Pool != loadbalancing.Unknown {
		t.Errorf("Health = %+v, %v", h, err)
	}
	if list, err := c.Monitors(ctx, "a"); err != nil || len(list) != 0 {
		t.Errorf("Monitors = %+v, %v", list, err)
	}
	app := start(t, s, 900)
	app.WaitFor("text:www.example.com", 5*time.Second)
	app.Press("text:www.example.com")
	app.WaitFor("id:balancer-page", 5*time.Second)
	app.Press("id:balancer-page >> id:edit")
	app.WaitFor("id:balancer-steering >> text:In order", 5*time.Second)
}

// TestKept changes one thing of each kind, and sends nothing but that.
func TestKept(t *testing.T) {
	s := cftest.Demo()
	c, ctx := loadbalancing.NewClient(s.Session()), t.Context()
	pools, err := c.Pools(ctx, cftest.AccountID)
	europe := named(t, pools, err, func(p loadbalancing.Pool) bool { return p.Name == "europe" })
	raw := func(path string) map[string]any {
		var v map[string]any
		if err := s.Session().JSON(ctx, http.MethodGet, path, nil, nil, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	path := "accounts/" + cftest.AccountID + "/load_balancers/pools/" + europe.ID
	before := raw(path)
	if _, err := c.UpdatePool(ctx, cftest.AccountID, europe.ID, func(p *loadbalancing.Pool) error { p.Origins[1].Enabled = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdatePool(ctx, cftest.AccountID, europe.ID, func(p *loadbalancing.Pool) error { p.Origins[1].Address = "192.0.2.99"; return nil }); err != nil {
		t.Fatal(err)
	}
	after := raw(path)
	if o := after["origins"].([]any)[1].(map[string]any); o["address"] != "192.0.2.99" || o["enabled"] != false || o["flatten_cname"] != true {
		t.Errorf("the server is %v", o)
	}
	delete(before, "origins")
	delete(after, "origins")
	x, _ := json.Marshal(before)
	y, _ := json.Marshal(after)
	if string(x) != string(y) {
		t.Errorf("the pool was %s and is %s", x, y)
	}
	if p, err := c.UpdatePool(ctx, cftest.AccountID, europe.ID, func(p *loadbalancing.Pool) error { p.Monitor = ""; return nil }); err != nil || p.Monitor != "" {
		t.Errorf("without its monitor it is %+v, %v", p, err)
	}
	monitors, err := c.Monitors(ctx, cftest.AccountID)
	web := named(t, monitors, err, func(m loadbalancing.Monitor) bool { return m.Type == loadbalancing.CheckHTTPS })
	if m, err := c.UpdateMonitor(ctx, cftest.AccountID, web.ID, func(m *loadbalancing.Monitor) error { m.HTTP.Host = "www.example.com"; return nil }); err != nil || m.HTTP.Host != "www.example.com" {
		t.Errorf("UpdateMonitor = %+v, %v", m, err)
	}
	if header := raw("accounts/" + cftest.AccountID + "/load_balancers/monitors/" + web.ID)["header"].(map[string]any); header["X-Probe"] == nil {
		t.Errorf("the headers are %v", header)
	}
	stop := errors.New("stop")
	if _, err := c.UpdateMonitor(ctx, cftest.AccountID, web.ID, func(*loadbalancing.Monitor) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("UpdateMonitor = %v", err)
	}
}

// TestBuild adds a pool with a monitor and a load balancer in front of it, and takes them down again.
func TestBuild(t *testing.T) {
	c, ctx := loadbalancing.NewClient(cftest.Demo().Session()), t.Context()
	m, err := c.CreateMonitor(ctx, cftest.AccountID, loadbalancing.Monitor{Description: "Mail", Type: loadbalancing.CheckTCP, Port: 25, Interval: 60, Timeout: 5})
	if err != nil || m.ID == "" || m.Port != 25 {
		t.Fatalf("CreateMonitor = %+v, %v", m, err)
	}
	p, err := c.CreatePool(ctx, cftest.AccountID, loadbalancing.Pool{Name: "mail", Enabled: true, Least: 1, Monitor: m.ID, Regions: []string{"WEU"}, Steering: loadbalancing.SteerHash, Origins: []loadbalancing.Origin{{Name: "mx", Address: "192.0.2.25", Enabled: true, Weight: 0.5, Host: "mx.example.com"}}})
	if err != nil || p.Origins[0].Host != "mx.example.com" || p.Origins[0].Weight != 0.5 || p.Steering != loadbalancing.SteerHash {
		t.Fatalf("CreatePool = %+v, %v", p, err)
	}
	b, err := c.CreateBalancer(ctx, cftest.ZoneID, loadbalancing.Balancer{Name: "mail.example.com", Enabled: true, Pools: []string{p.ID}, Fallback: p.ID, Steering: loadbalancing.SteerOff, Affinity: loadbalancing.AffinityNone})
	if err != nil || b.Proxied || b.Fallback != p.ID {
		t.Fatalf("CreateBalancer = %+v, %v", b, err)
	}
	if err := c.DeletePool(ctx, cftest.AccountID, p.ID); err == nil || !strings.Contains(err.Error(), "mail.example.com") {
		t.Errorf("the pool in use gives %v", err)
	}
	for range 2 {
		for _, err := range []error{c.DeleteBalancer(ctx, cftest.ZoneID, b.ID), c.DeletePool(ctx, cftest.AccountID, p.ID), c.DeleteMonitor(ctx, cftest.AccountID, m.ID)} {
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

// TestSwitches turns a server, a pool and a load balancer off after a question, and on at once.
func TestSwitches(t *testing.T) {
	s := cftest.Demo()
	app := ready(t, s, 900)
	app.WaitFor("id:balancer >> text:Degraded >> nth=0", 5*time.Second)
	app.Press("text:www.example.com")
	app.WaitFor("id:balancer-page", 5*time.Second)
	app.Press("id:balancer-on")
	app.WaitFor("id:confirm >> text:/DNS records/", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("text:Off, the DNS records of this name answer.", 5*time.Second)
	app.Press("id:balancer-on")
	app.WaitForGone("text:Off, the DNS records of this name answer.", 5*time.Second)
	app.Press("id:balancer-pools >> text:1 · europe")
	app.WaitFor("id:pool-page", 5*time.Second)
	app.WaitFor("text:HTTP timeout occurred", 5*time.Second)
	if n := len(app.Query("id:server-on")); n != 3 {
		t.Fatalf("%d servers can be switched", n)
	}
	app.Press("role:switch fra-3")
	app.WaitUntil(5*time.Second, func() bool { return len(app.Query("id:servers >> text:Off")) == 0 })
	app.Press("role:switch fra-2")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:servers >> text:Off", 5*time.Second)
	app.WaitFor("id:pool-page-state >> text:Healthy", 5*time.Second)
	s.Handle("PATCH /accounts/{account}/load_balancers/pools/{pool}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app.Press("id:pool-page-on")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", 5*time.Second)
}

// TestAddAll makes a monitor, a pool and a load balancer one after the other, as somebody new to it does.
func TestAddAll(t *testing.T) {
	app := ready(t, cftest.Demo(), 360)
	app.Press("id:tab-monitors")
	app.WaitFor("text:Website answers", 5*time.Second)
	app.Press("id:add")
	app.WaitFor("id:monitor-form", 5*time.Second)
	app.Type("id:monitor-note", "Shop answers")
	app.Clear("id:monitor-codes")
	app.Type("id:monitor-codes", "20")
	app.WaitFor("text:/^A status such as 200/", 5*time.Second)
	if app.Enabled("id:monitor-form-submit") {
		t.Error("half a status can be sent")
	}
	app.Type("id:monitor-codes", "0")
	app.Press("id:monitor-form-submit")
	app.WaitFor("text:Shop answers", 5*time.Second)
	app.WaitForGone("id:monitor-form", 5*time.Second)

	app.Press("id:tab-pools")
	app.WaitFor("text:europe", 5*time.Second)
	app.Press("id:add")
	app.WaitFor("id:pool-form", 5*time.Second)
	app.Type("id:pool-name", "shop")
	app.Type("id:server-address", "192.0.2.80:8080")
	app.WaitFor("text:/without a port/", 5*time.Second)
	app.Clear("id:server-address")
	app.Type("id:server-address", "192.0.2.80")
	app.Type("id:server-port", "8080")
	app.ScrollIntoView("id:pool-monitor")
	app.Press("id:pool-monitor")
	app.Press("role:option Shop answers")
	app.WaitFor("id:region-WEU", 5*time.Second)
	app.Press("id:pool-form-submit")
	app.WaitForGone("id:pool-form", 5*time.Second)
	app.WaitFor("id:pool-page >> text:192.0.2.80:8080", 5*time.Second)
	app.WaitFor("id:pool-page-state >> text:Healthy", 5*time.Second)
	app.Press("label:Back")

	app.Press("id:tab-balancers")
	app.WaitFor("id:add", 5*time.Second)
	app.Press("id:add")
	app.WaitFor("id:balancer-form", 5*time.Second)
	app.Type("id:balancer-name", "shop.example.org")
	app.WaitFor("text:/^A name of this website/", 5*time.Second)
	app.Clear("id:balancer-name")
	app.Type("id:balancer-name", "shop.example.com")
	if app.Enabled("id:balancer-form-submit") {
		t.Error("a load balancer without a pool can be made")
	}
	for _, pool := range []string{"spare", "shop"} {
		patient.Press(app, 5*time.Second, "id:attach")
		app.Press("role:option " + pool)
	}
	app.WaitUntil(5*time.Second, func() bool { return len(app.Query("id:attached")) == 2 })
	app.Press("label:Move shop up")
	app.Press("id:balancer-form-submit")
	app.WaitForGone("id:balancer-form", 5*time.Second)
	app.WaitFor("id:balancer-page >> text:1 · shop", 5*time.Second)
	app.WaitFor("id:balancer-page >> text:2 · spare", 5*time.Second)
}

// TestServers changes, adds and deletes one, and leaves the last one be.
func TestServers(t *testing.T) {
	s := cftest.Demo()
	app := ready(t, s, 900)
	app.Press("id:tab-pools")
	app.WaitFor("text:us-east", 5*time.Second)
	app.Press("text:us-east")
	app.WaitFor("id:servers >> text:iad-1", 5*time.Second)
	app.Press("id:add-server")
	app.WaitFor("id:server-form", 5*time.Second)
	app.Type("id:server-address", "198.51.100.21")
	app.WaitFor("text:/once in each pool/", 5*time.Second)
	app.Clear("id:server-address")
	app.Type("id:server-address", "2001:db8::5")
	app.Clear("id:server-weight")
	app.Type("id:server-weight", "2")
	if app.Enabled("id:server-form-submit") {
		t.Error("a weight over 1 can be sent")
	}
	app.Clear("id:server-weight")
	app.Type("id:server-weight", "0.5")
	app.Press("id:server-form-submit")
	app.WaitForGone("id:server-form", 5*time.Second)
	app.WaitFor("id:servers >> text:2001:db8::5 >> nth=0", 5*time.Second)
	app.Press("label:Edit iad-2")
	app.WaitFor("id:server-form", 5*time.Second)
	app.Type("id:server-host", "www.example.com")
	c := loadbalancing.NewClient(s.Session())
	pools, err := c.Pools(t.Context(), cftest.AccountID)
	east := named(t, pools, err, func(p loadbalancing.Pool) bool { return p.Name == "us-east" })
	if _, err := c.UpdatePool(t.Context(), cftest.AccountID, east.ID, func(p *loadbalancing.Pool) error { p.Origins[1].Weight = 0.25; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("id:server-form-submit")
	app.WaitFor("text:/changed elsewhere/", 5*time.Second)
	app.Press("id:server-form-cancel")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:server-form", 5*time.Second)
	app.Press("label:Edit iad-1")
	app.WaitFor("id:server-delete", 5*time.Second)
	app.Press("id:server-delete")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:servers >> text:iad-1", 5*time.Second)
	app.Press("label:Back")
	app.WaitFor("text:spare >> nth=0", 5*time.Second)
	app.Press("text:spare >> nth=0")
	app.WaitFor("id:servers >> id:server-edit", 5*time.Second)
	app.Press("label:Edit spare")
	app.WaitFor("id:server-form", 5*time.Second)
	if app.Exists("id:server-delete") {
		t.Error("the last server can be deleted")
	}
}

// TestDelete says which load balancers keep a pool, and leaves the page of what is gone.
func TestDelete(t *testing.T) {
	app := ready(t, cftest.Demo(), 900)
	app.Press("text:www.example.com")
	app.WaitFor("id:balancer-page", 5*time.Second)
	app.Press("id:balancer-pools >> text:2 · us-east")
	app.WaitFor("id:pool-page", 5*time.Second)
	app.Press("id:pool-page >> label:More")
	app.Press("id:delete")
	app.WaitFor("id:confirm-name", 5*time.Second)
	app.Type("id:confirm-name", "us-east")
	app.Press("id:confirm-action")
	app.WaitFor("text:/www.example.com/", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	app.Press("id:pool-page >> label:Back")
	app.WaitForGone("id:pool-page", 5*time.Second)
	app.Press("id:balancer-page >> label:More")
	app.Press("id:delete")
	app.WaitFor("id:confirm-name", 5*time.Second)
	app.Type("id:confirm-name", "www.example.com")
	app.Press("id:confirm-action")
	app.WaitForGone("id:balancer-page", 5*time.Second)
	app.WaitForGone("text:www.example.com", 5*time.Second)
}

// TestUnpaid leads to the dashboard, where the add-on is bought, and shows what Cloudflare says to an attempt.
func TestUnpaid(t *testing.T) {
	s := cftest.Demo()
	for _, path := range []string{"GET /zones/{zone}/load_balancers", "GET /accounts/{account}/load_balancers/pools", "GET /accounts/{account}/load_balancers/monitors"} {
		s.Handle(path, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	}
	s.Handle("POST /accounts/{account}/load_balancers/pools", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 1010, "Load Balancing is not enabled for this account")
	})
	app := start(t, s, 360)
	app.WaitFor("text:/paid add-on/", 5*time.Second)
	if app.Exists("id:add") {
		t.Error("a load balancer without a pool to use can be added")
	}
	app.Press("id:empty >> role:button")
	if len(app.OpenedURLs) != 1 || !strings.HasSuffix(app.OpenedURLs[0], "/load-balancing") {
		t.Errorf("opened %v", app.OpenedURLs)
	}
	app.Press("id:tab-pools")
	app.WaitFor("id:add", 5*time.Second)
	app.Press("id:add")
	app.WaitFor("id:pool-form", 5*time.Second)
	app.Type("id:pool-name", "shop")
	app.Type("id:server-address", "192.0.2.80")
	app.Press("id:pool-form-submit")
	app.WaitFor("text:/Load Balancing is not enabled for this account/", 5*time.Second)
}

// TestRefused says why the lists cannot be read.
func TestRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/load_balancers", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app := start(t, s, 900)
	app.WaitFor("id:failure", 5*time.Second)
	app.Press("id:tab-pools")
	app.WaitFor("text:europe", 5*time.Second)
}

// TestPhone has every page and dialog in Chinese within a phone's width, each control with a name.
func TestPhone(t *testing.T) {
	const width = 360
	app := ready(t, cftest.Demo(), width, nsgotest.Locale("zh-CN"))
	fits := func(selector string) {
		t.Helper()
		app.Advance(time.Second)
		var check func(v *nsgotest.View)
		check = func(v *nsgotest.View) {
			if b := v.Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width+0.5 {
				t.Errorf("%s has %s%q from %v to %v", selector, v.Props.TestID, v.Text, b.Origin.X, b.Origin.X+b.Size.Width)
			}
			for _, c := range v.Children {
				check(c)
			}
		}
		check(app.Find(selector))
	}
	dialog := func(open, form string, ids ...string) {
		t.Helper()
		app.Press(open)
		app.WaitFor("id:"+form, 5*time.Second)
		if slices.Contains(ids, "attach") {
			// It is there once the pools are.
			app.WaitFor("id:attach", 5*time.Second)
		}
		fits("id:" + form)
		for _, id := range ids {
			if app.FindMounted("id:"+id).Props.Label == "" {
				t.Errorf("%s has no name", id)
			}
		}
		app.Press("id:" + form + "-cancel")
		app.WaitForGone("id:"+form, 5*time.Second)
	}
	dialog("id:add", "balancer-form", "balancer-name", "attach", "balancer-fallback", "balancer-steering", "balancer-proxied", "balancer-affinity", "balancer-note")
	app.Press("text:www.example.com")
	app.WaitFor("id:balancer-page", 5*time.Second)
	fits("id:balancer-page")
	dialog("id:balancer-page >> id:edit", "balancer-form")
	app.Press("id:balancer-pools >> text:1 · europe")
	app.WaitFor("id:server-failure", 5*time.Second)
	fits("id:pool-page")
	app.WaitFor("id:pool-page >> text:北美东部、西欧", 5*time.Second)
	dialog("id:pool-page >> id:edit", "pool-form", "pool-name", "pool-monitor", "pool-least", "pool-steering", "pool-note")
	dialog("id:add-server", "server-form", "server-address", "server-name", "server-host", "server-port", "server-weight")
	app.Press("id:pool-page >> label:返回")
	app.WaitForGone("id:pool-page", 5*time.Second)
	app.Press("id:balancer-page >> label:返回")
	app.WaitForGone("id:balancer-page", 5*time.Second)
	app.Press("id:tab-monitors")
	app.WaitFor("text:Website answers", 5*time.Second)
	dialog("text:Website answers", "monitor-form", "monitor-note", "monitor-type", "monitor-port", "monitor-method", "monitor-path", "monitor-host", "monitor-codes", "monitor-body", "monitor-redirects", "monitor-any-certificate", "monitor-interval", "monitor-timeout", "monitor-retries", "monitor-fails", "monitor-successes")
}

// TestLook saves how the lists, the pages and the dialogs look.
func TestLook(t *testing.T) {
	for width, name := range map[core.Points]string{900: "", 360: "phone-"} {
		options, back := []nsgotest.Option{}, "Back"
		if width == 360 {
			options, back = append(options, nsgotest.Locale("zh-CN")), "返回"
		}
		app := ready(t, cftest.Demo(), width, options...)
		look := func(picture string) {
			app.Advance(time.Second)
			app.Screenshot(name + picture)
		}
		look("balancers")
		app.Press("id:add")
		app.WaitFor("id:balancer-form", 5*time.Second)
		patient.Press(app, 5*time.Second, "id:attach")
		app.Press("role:option us-east")
		look("balancer-add")
		app.Press("id:balancer-form-cancel")
		app.WaitFor("id:confirm-action", 5*time.Second)
		app.Press("id:confirm-action")
		app.WaitForGone("id:balancer-form", 5*time.Second)
		app.Press("text:www.example.com")
		look("balancer")
		app.Press("id:balancer-pools >> text:1 · europe")
		app.WaitFor("id:server-failure", 5*time.Second)
		look("pool")
		app.Press("id:add-server")
		look("server-add")
		app.Press("id:server-form-cancel")
		app.Press("id:pool-page >> id:edit")
		look("pool-edit")
		app.Press("id:pool-form-cancel")
		app.Press("id:pool-page-on")
		look("pool-off")
		app.Press("id:confirm-cancel")
		app.Press("id:pool-page >> label:" + back)
		app.WaitForGone("id:pool-page", 5*time.Second)
		app.Press("id:balancer-page >> label:" + back)
		app.WaitForGone("id:balancer-page", 5*time.Second)
		app.Press("id:tab-pools")
		look("pools")
		app.Press("id:tab-monitors")
		look("monitors")
		app.Press("text:Website answers")
		look("monitor")
	}
	s := cftest.Demo()
	for _, path := range []string{"GET /zones/{zone}/load_balancers", "GET /accounts/{account}/load_balancers/pools"} {
		s.Handle(path, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	}
	app := start(t, s, 900)
	app.WaitFor("id:empty", 5*time.Second)
	app.Screenshot("unpaid")
}
