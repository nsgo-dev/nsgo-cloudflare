package console_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// items are the services that have some: how the list shows one, and the page it opens.
var items = map[string]struct{ row, page string }{
	"zones":           {"id:zone-" + cftest.ZoneID, "id:zone-page"},
	"registrar":       {"text:example.net", "id:domain-page"},
	"webanalytics":    {"text:example.com", "id:site-page"},
	"workers":         {"id:script-acme-api", "id:worker"},
	"durableobjects":  {"id:namespace-" + cftest.DurableObjectsID, "id:namespace-page"},
	"workflows":       {"id:workflow-onboarding", "id:workflow-page"},
	"containers":      {"id:app-" + cftest.ContainerID, "id:app-page"},
	"pages":           {"id:project-acme-docs", "id:project >> id:menu"},
	"queues":          {"text:newsletter", "id:queue-page"},
	"k2":              {"text:page_views", "id:stream-page"},
	"flagship":        {"id:app-" + cftest.FlagshipAppID, "id:flags-page"},
	"r2":              {"id:bucket-acme-assets", "id:objects"},
	"d1":              {"id:database-" + cftest.D1DatabaseID, "id:database >> id:menu"},
	"kv":              {"text:sessions", "id:keys"},
	"hyperdrive":      {"text:acme-billing", "id:config-page"},
	"vectorize":       {"id:index-acme-docs-search", "id:index-page"},
	"analyticsengine": {"text:api_events", "id:dataset-page"},
	"pipelines":       {"id:pipeline-clicks_to_lakehouse", "id:pipeline-page"},
	"secretsstore":    {"id:secret >> text:STRIPE_API_KEY", "id:secret-page"},
	"workersai":       {"id:model >> role:button >> nth=0", "id:playground"},
	"aigateway":       {"id:gateway-production", "id:gateway-page"},
	"aisearch":        {"id:instance >> text:acme-docs", "id:instance-page"},
	"images":          {"label:/^logo.png/", "id:image-page"},
	"stream":          {"id:video >> label:/^Product launch/", "id:video-page"},
	"realtime":        {"text:acme-calls-staging", "id:app-page"},
	"access":          {"text:Grafana", "id:app-page"},
	"gateway":         {"text:/^Blocked domains$/", "id:policy-form"},
	"devices":         {"text:ACME-LT-014", "id:device-page"},
	"tunnels":         {"text:office-gateway", "id:tunnel-page"},
	"vpc":             {"id:service-" + cftest.VPCServiceID, "id:service-page"},
	"turnstile":       {"text:Checkout", "id:widget-page"},
	"lists":           {"text:office_ips", "id:items"},
	"securitycenter":  {"text:old.example.com", "id:insight-page"},
	"urlscanner":      {"id:scan >> label:/^https:..shop.example.com/", "id:report-page"},
	"members":         {"text:Lee Park", "id:member-page"},
	"tokens":          {"text:DNS automation", "id:token-page"},
	"logpush":         {"text:worker-traces", "id:job-page"},
	"notifications":   {"id:policy >> role:button >> nth=0", "id:policy-form"},
}

// at has the console with a Place the test can read.
func at(t *testing.T, width core.Points, place *console.Place, services ...console.Service) (app *nsgotest.App, lead func(console.Place)) {
	t.Helper()
	var signal *core.Signal[console.Place]
	app = nsgotest.Start(t, func(cx *core.Scope) core.Node {
		signal = core.NewSignal(cx, *place)
		cx.Effect(func() { *place = signal.Get() })
		return console.View{Session: cftest.Demo().Session(), Services: services, Place: signal, Opened: place.Service != ""}
	}, nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	return app, func(p console.Place) { app.Post(func() { signal.Set(p) }) }
}

// TestItems opens an item of every service, which the console then tells, and has the service's view start at it over the list, wide and on a phone.
func TestItems(t *testing.T) {
	headless(t)
	for _, s := range console.Services() {
		c, ok := items[s.ID]
		if !ok {
			// A crawl has to be begun first, for which TestItemCrawl is.
			if s.ID != "home" && s.ID != "account" && s.ID != "audit" && s.ID != "billing" && s.ID != "browser" {
				t.Errorf("nothing opens an item of %s", s.ID)
			}
			continue
		}
		t.Run(s.ID, func(t *testing.T) {
			t.Parallel()
			var place console.Place
			app, _ := at(t, 1000, &place)
			walk(app, "id:service-"+s.ID, c.row)
			app.WaitFor(c.page, wait)
			app.WaitUntil(wait, func() bool { return place.Item != "" })
			if place.Service != s.ID {
				t.Fatalf("the console is at %+v", place)
			}
			item := place.Item
			app.Back()
			app.WaitUntil(wait, func() bool { return place == console.Place{Service: s.ID} })
			for _, width := range []core.Points{1000, 360} {
				app := nsgotest.Start(t, func(*core.Scope) core.Node { return alone[s.ID](cftest.Demo().Session(), item, nil) }, nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
				app.WaitFor(c.page, wait)
				app.Back()
				app.WaitForGone(c.page, wait)
				app.WaitFor(c.row, wait)
				if app.Exists("text:Not found") {
					t.Error("what was open is said to be gone")
				}
			}
			place = console.Place{Service: s.ID, Item: "gone"}
			app, _ = at(t, 360, &place)
			app.WaitFor("text:Not found", wait)
			app.WaitUntil(wait, func() bool { return place == console.Place{Service: s.ID} && !app.Exists(c.page) })
		})
	}
}

// TestItemsFar opens items that the list a service starts with does not have: a bucket held to the European Union, an instance of another namespace, and the account's own token.
func TestItemsFar(t *testing.T) {
	headless(t)
	for _, c := range []struct {
		service string
		steps   []string
		page    string
		item    string
	}{
		{"r2", []string{"text:acme-customer-records"}, "id:objects", "eu/acme-customer-records"},
		{"aisearch", []string{"id:namespace", "role:option >> text:customers", "id:instance >> role:button >> nth=0"}, "id:instance-page", ""},
		{"tokens", []string{"text:Account tokens", "text:CI deploys"}, "id:token-page", ""},
		{"gateway", []string{"id:tab-locations", "text:Berlin office"}, "id:location-page", ""},
		{"gateway", []string{"id:tab-lists", "text:Office networks"}, "id:list-page", ""},
		{"pipelines", []string{"id:tab-streams", "id:stream-app_logs"}, "id:stream-page", ""},
		{"pipelines", []string{"id:tab-sinks", "id:sink-logs_archive"}, "id:sink-page", ""},
		{"stream", []string{"id:tab-live", "id:input >> label:/^Studio A/"}, "id:input-page", ""},
		{"realtime", []string{"id:tab-keys", "text:office demo"}, "id:key-page", ""},
	} {
		t.Run(c.service, func(t *testing.T) {
			var place console.Place
			app, _ := at(t, 1000, &place)
			walk(app, append([]string{"id:service-" + c.service}, c.steps...)...)
			app.WaitFor(c.page, wait)
			app.WaitUntil(wait, func() bool { return place.Item != "" })
			if c.item != "" && place.Item != c.item {
				t.Errorf("the item is called %q", place.Item)
			}
			app, _ = at(t, 360, &place)
			app.WaitFor(c.page, wait)
		})
	}
}

// TestItemOfAnotherID follows an image whose ID its new access changes.
func TestItemOfAnotherID(t *testing.T) {
	var place console.Place
	app, _ := at(t, 1000, &place)
	walk(app, "id:service-images", "label:/^desk-lamp.jpg/", "id:image-page >> id:edit", "id:image-private")
	first := place
	walk(app, "id:image-form-submit")
	app.WaitForGone("id:image-form", wait)
	app.WaitUntil(wait, func() bool { return place.Item != "" && place.Item != first.Item })
	if first.Item == "" || place.Service != "images" {
		t.Errorf("the console went from %+v to %+v", first, place)
	}
}

// TestItemCrawl begins a crawl, which another device then opens by its ID, over a list that has it from then on. Only this device's own crawls are there without one.
func TestItemCrawl(t *testing.T) {
	s := cftest.Demo()
	show := func(width core.Points, place *console.Place) *nsgotest.App {
		return nsgotest.Start(t, func(cx *core.Scope) core.Node {
			signal := core.NewSignal(cx, *place)
			cx.Effect(func() { *place = signal.Get() })
			return console.View{Session: s.Session(), Place: signal, Opened: place.Service != ""}
		}, nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	}
	var place console.Place
	app := show(1000, &place)
	walk(app, "id:service-browser", "id:tab-crawls", "id:add", "id:crawl-address <- https://shop.example.com", "id:crawl-form-submit")
	app.WaitFor("id:crawl-page", wait)
	app.WaitUntil(wait, func() bool { return place.Service == "browser" && place.Item != "" })
	// Going back is the form's until it is gone.
	app.WaitForGone("id:crawl-form", wait)
	crawl := place
	app.Back()
	app.WaitUntil(wait, func() bool { return place == console.Place{Service: "browser"} })
	place = crawl
	app = show(360, &place)
	app.WaitFor("id:crawl-page", wait)
	app.Back()
	app.WaitFor("id:crawl >> text:/shop.example.com/", wait)
	if app.Exists("text:Not found") {
		t.Error("a crawl that is there is said to be gone")
	}
	place = console.Place{Service: "browser", Item: "gone"}
	app = show(360, &place)
	app.WaitFor("text:Not found", wait)
	app.WaitUntil(wait, func() bool { return place == console.Place{Service: "browser"} && !app.Exists("id:crawl-page") })
}

// TestPlace leads to places from outside: a page of a website, then the list, then something of another service, and leaves the sidebar of a phone for them.
func TestPlace(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		var place console.Place
		app, lead := at(t, width, &place)
		app.WaitFor("id:service-zones", wait)
		lead(console.Place{Service: "zones", Item: cftest.ZoneID, Page: "dns"})
		app.WaitFor("text:/192.0.2.24/", wait)
		app.Back()
		app.WaitFor("id:zone-page", wait)
		app.WaitUntil(wait, func() bool { return place == console.Place{Service: "zones", Item: cftest.ZoneID} })
		lead(console.Place{Service: "zones"})
		app.WaitFor("id:zones", wait)
		lead(console.Place{Service: "workers", Item: "acme-api"})
		app.WaitFor("id:worker", wait)
		lead(console.Place{Service: "nowhere", Item: "acme-api"})
		app.WaitFor("id:home", wait)
		if app.Exists("text:Not found") {
			t.Error("the item of an unknown service was looked for")
		}
	}
}

// TestPlaceAccount leaves what is open behind with the account it belongs to.
func TestPlaceAccount(t *testing.T) {
	place := console.Place{Service: "workers", Item: "acme-api"}
	app, _ := at(t, 1000, &place)
	app.WaitFor("id:worker", wait)
	app.Press("id:account")
	app.Press("text:Side Projects")
	app.WaitForGone("id:worker", wait)
	app.WaitUntil(wait, func() bool { return place == console.Place{Service: "workers"} })
	if app.Exists("text:Not found") {
		t.Error("the item was looked for in the other account")
	}
}

// TestPlaceSame leads to another account's item of the same name when a host asks for it, and says nothing when the account was all that changed.
func TestPlaceSame(t *testing.T) {
	const other = "f037e56e89293a057740de681ac9abbe"
	s, has := cftest.Demo(), true
	s.Handle("GET /accounts/{account}/workers/scripts", func(r *cftest.Request) cftest.Response {
		if r.PathValue("account") == other && !has {
			return cftest.Result([]any{})
		}
		return cftest.Result([]any{map[string]any{"id": "acme-api"}})
	})
	for _, has = range []bool{true, false} {
		var account *core.Signal[string]
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			account = core.NewSignal(cx, cftest.AccountID)
			return console.View{Session: s.Session(), Account: account, Place: core.NewSignal(cx, console.Place{Service: "workers", Item: "acme-api"})}
		}, nsgotest.Size(1000, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
		app.WaitFor("id:worker", wait)
		app.Post(func() { account.Set(other) })
		app.WaitUntil(wait, func() bool {
			return slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.HasPrefix(r, "GET /accounts/"+other+"/workers/scripts") })
		})
		if has {
			app.WaitFor("id:account >> text:Side Projects", wait)
			app.Advance(time.Second)
			app.WaitFor("id:worker", wait)
			continue
		}
		app.WaitForGone("id:worker", wait)
		app.Advance(time.Second)
		if app.Exists("text:Not found") {
			t.Error("the item of the account before is said to be gone")
		}
	}
}

// TestPlaceLanguage leaves a phone at the sidebar when the language changes there.
func TestPlaceLanguage(t *testing.T) {
	var place console.Place
	app, _ := at(t, 360, &place)
	walk(app, "id:service-workers", "id:script-acme-api")
	app.WaitFor("id:worker", wait)
	app.Back()
	app.WaitFor("id:script-acme-api", wait)
	app.Press("id:leave")
	app.WaitForGone("id:leave", wait)
	app.SetEnvironment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "zh-Hans-CN"})
	app.WaitFor("text:网站", wait)
	app.Advance(time.Second)
	if app.Exists("id:leave") {
		t.Error("the service came over the sidebar")
	}
}
