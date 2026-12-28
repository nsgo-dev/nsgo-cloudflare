package console_test

import (
	"regexp"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

const (
	dash = `^https://dash\.cloudflare\.com/` + cftest.AccountID + `/`
	one  = `^https://one\.dash\.cloudflare\.com/` + cftest.AccountID + `/`
)

// opens chooses "Open in dashboard" in a page's menu and checks where that leads.
func opens(t *testing.T, app *nsgotest.App, menu, want string) {
	t.Helper()
	app.WaitUntil(5*time.Second, func() bool { return app.Exists(menu) })
	app.Press(menu)
	app.WaitFor("id:dashboard", 5*time.Second)
	before := len(app.OpenedURLs)
	app.Press("id:dashboard")
	if len(app.OpenedURLs) != before+1 {
		t.Fatalf("%s opened %v", menu, app.OpenedURLs[before:])
	}
	if got := app.OpenedURLs[before]; !regexp.MustCompile(want + "$").MatchString(got) {
		t.Errorf("%s opened %s, want %s", menu, got, want)
	}
}

// TestDashboard leads from each service's first page to the same place in Cloudflare's dashboard, wide and on a phone.
func TestDashboard(t *testing.T) {
	headless(t)
	want := map[string]string{
		"home": dash + "home", "zones": dash + "domains/overview", "workers": dash + "workers-and-pages", "durableobjects": dash + "workers/durable-objects", "workflows": dash + "workers/workflows", "containers": dash + "workers/containers", "pages": dash + "workers-and-pages",
		"queues": dash + "workers/queues", "flagship": dash + "flagship", "browser": dash + "workers/browser-run", "r2": dash + "r2/overview", "d1": dash + "workers/d1", "kv": dash + "workers/kv/namespaces", "hyperdrive": dash + "workers/hyperdrive", "vectorize": dash + "ai/vectorize", "analyticsengine": dash + "workers/analytics-engine", "pipelines": dash + "pipelines/overview",
		"workersai": dash + "ai/workers-ai", "aigateway": dash + "ai/ai-gateway", "access": one + "access/apps", "tunnels": dash + "tunnels", "vpc": dash + "workers/vpc", "turnstile": dash + "turnstile", "tokens": `^https://dash\.cloudflare\.com/profile/api-tokens`, "audit": dash + "audit-log", "logpush": dash + "logs",
		"registrar": dash + "domains/registrations", "webanalytics": dash + "web-analytics", "secretsstore": dash + "secrets-store", "aisearch": dash + "ai/ai-search", "gateway": one + "gateway/policies", "devices": one + "team-resources/devices", "lists": dash + "configurations", "securitycenter": dash + "security-center", "urlscanner": dash + "security-center/investigate",
		"account": dash + "configurations", "members": dash + "members", "notifications": dash + "notifications", "billing": dash + "billing", "images": dash + "images/hosted", "stream": dash + "stream/videos", "realtime": dash + "realtime/sfu",
	}
	for _, width := range []core.Points{1000, 360} {
		app := start(t, width, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
		for _, s := range console.Services() {
			if s.ID == "k2" {
				// Cloudflare documents no page of the dashboard for it.
				continue
			}
			if want[s.ID] == "" {
				t.Errorf("nothing says where %s leads", s.ID)
				continue
			}
			app.WaitFor("id:service-"+s.ID, 5*time.Second)
			app.Press("id:service-" + s.ID)
			app.Advance(time.Second)
			menu := "id:menu"
			if s.ID == "r2" || s.ID == "secretsstore" || s.ID == "aigateway" || s.ID == "workers" || s.ID == "browser" || s.ID == "urlscanner" {
				// These menus have more than the link.
				menu = "id:more"
			}
			opens(t, app, menu, want[s.ID])
			if width < 720 {
				app.Press("id:leave")
				app.Advance(time.Second)
			}
		}
	}
}

// TestParseDashboardURL finds the places that addresses of Cloudflare's dashboard are about.
func TestParseDashboardURL(t *testing.T) {
	const dash, one = "https://dash.cloudflare.com/", "https://one.dash.cloudflare.com/"
	for path, want := range map[string]console.Place{
		"/example.com":                                        {Service: "zones", Item: "example.com"},
		"/example.com/dns/records?type=A":                     {Service: "zones", Item: "example.com", Page: "dns"},
		"/example.com/security/security-rules":                {Service: "zones", Item: "example.com", Page: "firewall"},
		"/example.com/security/settings":                      {Service: "zones", Item: "example.com", Page: "security"},
		"/example.com/ssl-tls/custom-hostnames":               {Service: "zones", Item: "example.com", Page: "customhostnames"},
		"/example.com/traffic/load-balancing":                 {Service: "zones", Item: "example.com", Page: "loadbalancing"},
		"/example.com/ai":                                     {Service: "zones", Item: "example.com", Page: "crawlers"},
		"/example.com/speed/test":                             {Service: "zones", Item: "example.com", Page: "speedtests"},
		"/example.com/traffic/waiting-rooms":                  {Service: "zones", Item: "example.com", Page: "waitingrooms"},
		"/example.com/web3":                                   {Service: "zones", Item: "example.com"},
		"/workers/services/view/acme-api/production/settings": {Service: "workers", Item: "acme-api"},
		"/workers/workflows/onboarding/instance/42":           {Service: "workflows", Item: "onboarding"},
		"/r2/default/buckets/acme-assets":                     {Service: "r2", Item: "acme-assets"},
		"/r2/eu/buckets/acme-customer-records/settings":       {Service: "r2", Item: "eu/acme-customer-records"},
		"/r2/overview":                                        {Service: "r2"},
		"/workers/containers/app/1":                           {Service: "containers"},
		"/workers/vpc/services":                               {Service: "vpc"},
		"/flagship":                                           {Service: "flagship"},
		"/logs/logpush":                                       {Service: "logpush"},
		"/example.com/analytics/logs":                         {Service: "zones", Item: "example.com", Page: "logpush"},
		"/workers/analytics-engine":                           {Service: "analyticsengine"},
		"/pipelines/overview":                                 {Service: "pipelines"},
		"/pipelines/sinks":                                    {Service: "pipelines"},
		"/workers/d1/databases/" + cftest.D1DatabaseID:        {Service: "d1", Item: cftest.D1DatabaseID},
		"/workers/browser-run":                                {Service: "browser"},
		"/security-center/investigate":                        {Service: "urlscanner"},
		"/security-center/security-insights":                  {Service: "securitycenter"},
		"/images/variants":                                    {Service: "images"},
		"/stream/inputs":                                      {Service: "stream"},
		"/realtime/turn":                                      {Service: "realtime"},
	} {
		if got, place, ok := console.ParseDashboardURL(dash + cftest.AccountID + path); !ok || got != cftest.AccountID || place != want {
			t.Errorf("%s is %+v of %q, want %+v", path, place, got, want)
		}
	}
	for address, want := range map[string]console.Place{
		dash + "profile/api-tokens":                     {Service: "tokens"},
		dash + "?to=/:account/workers/d1":               {Service: "d1"},
		" " + one + "?to=/:account/access/policies\n":   {Service: "access"},
		one + "?to=/:account/team-resources/devices/xy": {Service: "devices"},
	} {
		if got, place, ok := console.ParseDashboardURL(address); !ok || got != "" || place != want {
			t.Errorf("%s is %+v of %q, want %+v of none", address, place, got, want)
		}
	}
	for _, address := range []string{"", "acme-api", dash, dash + cftest.AccountID, dash + cftest.AccountID + "/magic-transit", "http://dash.cloudflare.com/" + cftest.AccountID + "/r2/overview", "https://dash.cloudflare.com.example.net/" + cftest.AccountID + "/r2/overview", "https://example.com/" + cftest.AccountID + "/example.com/dns"} {
		if _, place, ok := console.ParseDashboardURL(address); ok {
			t.Errorf("%q is %+v", address, place)
		}
	}
}

// TestDashboardDetail does the same from the page of one thing.
func TestDashboardDetail(t *testing.T) {
	headless(t)
	const id = `[0-9a-f-]{32,36}`
	for _, c := range []struct{ service, row, menu, want string }{
		{"zones", "id:zone-" + cftest.ZoneID, "id:zone-page >> id:more", dash + `example\.com`},
		{"workers", "id:script-acme-api", "id:more", dash + "workers/services/view/acme-api/production"},
		{"durableobjects", "id:namespace-" + cftest.DurableObjectsID, "id:namespace-page >> id:menu", dash + "workers/durable-objects/view/" + cftest.DurableObjectsID},
		{"workflows", "id:workflow-onboarding", "id:workflow-page >> id:more", dash + "workers/workflows/onboarding"},
		{"containers", "id:app-" + cftest.ContainerID, "id:app-page >> id:menu", dash + "workers/containers"},
		{"pages", "id:project-acme-docs", "id:project >> id:menu", dash + "pages/view/acme-docs"},
		{"queues", "text:newsletter", "id:queue-page >> id:more", dash + "workers/queues/" + id},
		{"flagship", "id:app-" + cftest.FlagshipAppID, "id:flags-page >> id:more", dash + "flagship"},
		{"r2", "id:bucket-acme-assets", "id:more", dash + "r2/default/buckets/acme-assets"},
		{"d1", "id:database-" + cftest.D1DatabaseID, "id:database >> id:menu", dash + "workers/d1/databases/" + cftest.D1DatabaseID},
		{"kv", "text:sessions", "id:keys >> id:more", dash + "workers/kv/namespaces/" + id},
		{"hyperdrive", "text:acme-billing", "id:config-page >> id:more", dash + "workers/hyperdrive/" + id},
		{"vectorize", "id:index-acme-docs-search", "id:index-page >> id:more", dash + "ai/vectorize"},
		{"analyticsengine", "text:api_events", "id:dataset-page >> id:menu", dash + "workers/analytics-engine"},
		{"pipelines", "id:pipeline-clicks_to_lakehouse", "id:pipeline-page >> id:more", dash + "pipelines/overview"},
		{"aigateway", "id:gateway-production", "id:gateway-page >> id:more", dash + "ai/ai-gateway/gateways/production"},
		{"access", "text:Grafana", "id:app-page >> id:more", one + "access/apps"},
		{"tunnels", "text:office-gateway", "id:tunnel-page >> id:more", dash + "tunnels/" + id},
		{"vpc", "id:service-" + cftest.VPCServiceID, "id:service-page >> id:more", dash + "workers/vpc"},
		{"turnstile", "text:Checkout", "id:widget-page >> id:more", dash + "turnstile/widget/0x4[0-9A-Za-z_-]+"},
		{"tokens", "text:DNS automation", "id:token-page >> id:more", `^https://dash\.cloudflare\.com/profile/api-tokens`},
		{"registrar", "text:example.net", "id:domain-page >> id:menu", dash + "domains/registrations"},
		{"registrar", "id:find", "id:find-page >> id:menu", dash + "registrar/register"},
		{"webanalytics", "text:example.com", "id:site-page >> id:more", dash + "web-analytics"},
		{"secretsstore", "id:secret >> text:STRIPE_API_KEY", "id:secret-page >> id:more", dash + "secrets-store"},
		{"aisearch", "id:instance >> text:acme-docs", "id:instance-page >> id:more", dash + "ai/ai-search"},
		{"images", "label:/^logo.png/", "id:image-page >> id:more", dash + "images/hosted"},
		{"stream", "id:video >> label:/^Product launch/", "id:video-page >> id:more", dash + "stream/videos"},
		{"realtime", "text:acme-calls-staging", "id:app-page >> id:more", dash + "realtime/sfu"},
		{"devices", "text:ACME-LT-014", "id:device-page >> id:more", one + "team-resources/devices"},
		{"lists", "text:office_ips", "id:items >> id:more", dash + "configurations"},
		{"securitycenter", "text:old.example.com", "id:insight-page >> id:menu", dash + "security-center"},
		{"urlscanner", "id:scan >> label:/^https:..shop.example.com/", "id:report-page >> id:more", dash + "security-center/investigate"},
		{"members", "text:Lee Park", "id:member-page >> id:more", dash + "members"},
		{"logpush", "text:worker-traces", "id:job-page >> id:more", dash + "logs"},
		{"notifications", "id:add", "id:types >> id:menu", dash + "notifications"},
		{"billing", "id:product-Workers AI Neurons", "id:product-page >> id:menu", dash + "billing"},
	} {
		t.Run(c.service+" "+c.row, func(t *testing.T) {
			app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
			app.WaitFor("id:service-"+c.service, 5*time.Second)
			app.Press("id:service-" + c.service)
			app.WaitFor(c.row, 5*time.Second)
			app.Press(c.row)
			opens(t, app, c.menu, c.want)
		})
	}
}

// TestDashboardTabs follows the tabs of the services whose parts have places of their own in Cloudflare's dashboard, and what they open.
func TestDashboardTabs(t *testing.T) {
	headless(t)
	for _, c := range []struct {
		service    string
		steps      []string
		menu, want string
	}{
		{"account", []string{"id:tab-profile"}, "id:menu", `^https://dash\.cloudflare\.com/profile`},
		{"account", []string{"id:tab-memberships"}, "id:menu", `^https://dash\.cloudflare\.com/`},
		{"pipelines", []string{"id:tab-sinks"}, "id:menu", dash + "pipelines/sinks"},
		{"r2", []string{"id:more", "id:migrations"}, "id:migrations >> id:menu", dash + "r2/slurper"},
		{"lists", []string{"id:tab-rules"}, "id:menu", dash + "bulk-redirects"},
		{"lists", []string{"text:old_shop"}, "id:items >> id:more", dash + "bulk-redirects"},
		{"notifications", []string{"id:tab-history", "id:record >> role:button >> nth=0"}, "id:record-page >> id:menu", dash + "notifications"},
		{"gateway", []string{"id:tab-http"}, "id:menu", one + "gateway/policies"},
		{"gateway", []string{"id:tab-locations"}, "id:menu", one + "gateway/locations"},
		{"gateway", []string{"id:tab-locations", "text:Berlin office"}, "id:location-page >> id:more", one + "gateway/locations"},
		{"gateway", []string{"id:tab-lists"}, "id:menu", one + "team/lists"},
		{"gateway", []string{"id:tab-lists", "text:Office networks"}, "id:list-page >> id:more", one + "team/lists"},
		{"gateway", []string{"id:tab-activity"}, "id:menu", one + "analytics/dashboards/dns-query"},
		{"devices", []string{"id:tab-profiles"}, "id:menu", one + "team-resources/devices/device-profiles"},
		{"devices", []string{"id:tab-profiles", "text:Engineers"}, "id:profile-page >> id:more", one + "team-resources/devices/device-profiles"},
		{"devices", []string{"id:tab-profiles", "text:Default"}, "id:profile-page >> id:menu", one + "team-resources/devices/device-profiles"},
		{"devices", []string{"id:tab-profiles", "text:Engineers", "id:split"}, "id:split-page >> id:more", one + "team-resources/devices/device-profiles"},
		{"devices", []string{"id:tab-profiles", "text:Engineers", "id:locals"}, "id:locals-page >> id:menu", one + "team-resources/devices/device-profiles"},
	} {
		t.Run(c.service+" "+c.steps[len(c.steps)-1], func(t *testing.T) {
			app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
			walk(app, append([]string{"id:service-" + c.service}, c.steps...)...)
			opens(t, app, c.menu, c.want)
		})
	}
}

// TestDashboardZonePages names the account and the website, which a page of a website knows from the website itself.
func TestDashboardZonePages(t *testing.T) {
	headless(t)
	app := start(t, 360, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
	app.WaitFor("id:service-zones", 5*time.Second)
	app.Press("id:service-zones")
	app.WaitFor("id:zone-"+cftest.ZoneID, 5*time.Second)
	app.Press("id:zone-" + cftest.ZoneID)
	for page, want := range map[string]string{"dns": "dns/records", "email": "email/routing", "caching": "caching/configuration", "ssl": "ssl-tls", "speed": "speed/optimization", "speedtests": "speed/test", "health": "traffic/health-checks", "crawlers": "ai", "rules": "rules/overview", "firewall": "security/security-rules", "loadbalancing": "load-balancing", "customhostnames": "ssl-tls/custom-hostnames", "zaraz": "tag-management/zaraz", "waitingrooms": "traffic/waiting-rooms", "logpush": "analytics/logs"} {
		app.WaitFor("id:page-"+page, 5*time.Second)
		app.ScrollIntoView("id:page-" + page)
		app.Press("id:page-" + page)
		app.WaitForGone("id:page-dns", 5*time.Second)
		app.Advance(time.Second)
		at := dash + `example\.com/` + want
		if page == "loadbalancing" || page == "zaraz" {
			// The dashboard has them among the account's pages: the pools are the account's, and Zaraz asks for the website there.
			at = dash + want
		}
		opens(t, app, "id:"+page+" >> label:More", at)
		app.Back()
	}
}
