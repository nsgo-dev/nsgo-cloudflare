package console_test

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// An app's catalog decides which languages show; this one has both.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

func words(s string) func(*core.Scope) string { return func(*core.Scope) string { return s } }

// own are services of an app's own: a console shows any view.
func own() []console.Service {
	page := func(name string) func(*session.Session, session.Account) core.Node {
		return func(_ *session.Session, a session.Account) core.Node {
			return core.Text{Content: name + " of " + a.Name}
		}
	}
	return []console.Service{
		{ID: "one", Section: words("First"), Title: words("One"), Icon: lucide.Globe, View: page("One")},
		{ID: "two", Section: words("First"), Title: words("Two"), Icon: lucide.Box, View: page("Two")},
	}
}

func start(t *testing.T, width core.Points, v console.View) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return v }, nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

func TestSelect(t *testing.T) {
	app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: own(), TestID: "console"})
	app.WaitFor("text:One of Acme Labs", 5*time.Second)
	app.Press("id:service-two")
	app.WaitFor("text:Two of Acme Labs", 5*time.Second)
	app.Press("id:account")
	app.Press("text:Side Projects")
	app.WaitFor("text:Two of Side Projects", 5*time.Second)
}

// TestServicesChange orders the sidebar while the console shows, and leaves the page in front as it is.
func TestServicesChange(t *testing.T) {
	var services *core.Signal[[]string]
	made := 0
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		services = core.NewSignalFunc(cx, []string{"one", "two"}, nil)
		return console.View{Session: cftest.Demo().Session(), ServicesFunc: func() (all []console.Service) {
			for _, id := range services.Get() {
				v := own()[0]
				v.ID, v.View = id, func(*session.Session, session.Account) core.Node {
					made++
					return core.Text{Content: "Page " + id}
				}
				all = append(all, v)
			}
			return all
		}}
	}, nsgotest.Size(1000, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("text:Page one", 5*time.Second)
	app.Press("id:service-one")
	app.Key(console.ServiceShortcut(1))
	app.WaitFor("text:Page two", 5*time.Second)
	app.Post(func() { services.Set([]string{"two", "three"}) })
	app.WaitFor("id:service-three", 5*time.Second)
	if made != 2 || app.Exists("id:service-one") {
		t.Fatalf("%d pages were made", made)
	}
	app.Key(console.ServiceShortcut(1))
	app.WaitFor("text:Page three", 5*time.Second)
}

// TestOpened starts a narrow window with the selected service, from where the sidebar is a step back.
func TestOpened(t *testing.T) {
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return console.View{Session: cftest.Demo().Session(), Services: own(), Selected: core.NewSignal(cx, "two"), Opened: true}
	}, nsgotest.Size(360, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("text:Two of Acme Labs", 5*time.Second)
	if app.Exists("id:service-one") {
		t.Fatal("the sidebar shows")
	}
}

// TestPlainService shows a service with no more than it needs.
func TestPlainService(t *testing.T) {
	plain := console.Service{ID: "plain", Title: words("Plain"), View: own()[1].View}
	app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: append(own(), plain)})
	app.WaitFor("id:service-plain", 5*time.Second)
	app.Press("id:service-plain")
	app.WaitFor("text:Two of Acme Labs", 5*time.Second)
}

func TestNoAccount(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	s.Handle("GET /zones", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app := start(t, 1000, console.View{Session: s.Session(), Services: own(), Footer: []core.Node{core.Text{Content: "Sign out"}}})
	app.WaitFor("id:no-account", 5*time.Second)
	app.WaitFor("text:Sign out", 5*time.Second)
}

// TestRefused keeps the footer, a phone's only way out of credentials that no longer work.
func TestRefused(t *testing.T) {
	s := cftest.Demo()
	refuse := true
	s.Handle("GET /accounts", func(r *cftest.Request) cftest.Response {
		if refuse {
			return cftest.Refuse(http.StatusUnauthorized, session.CodeAuthentication, "Authentication error")
		}
		return cftest.Page(r, []map[string]any{{"id": cftest.AccountID, "name": "Acme Labs"}})
	})
	app := start(t, 390, console.View{Session: s.Session(), Services: own(), Footer: []core.Node{core.Text{Content: "Sign out"}}})
	app.WaitFor("text:/no longer be valid/", 5*time.Second)
	app.WaitFor("text:Sign out", 5*time.Second)
	refuse = false
	app.Press("id:retry")
	app.WaitFor("id:services", 5*time.Second)
	if n := len(app.Query("text:Sign out")); n != 1 {
		t.Fatalf("the footer shows %d times", n)
	}
}

// TestNoServices shows an empty sidebar, as when an app's own filter leaves none.
func TestNoServices(t *testing.T) {
	app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: []console.Service{}})
	app.WaitFor("id:account", 5*time.Second)
}

// TestBack goes to the sidebar from a service's first page in a narrow window, after the pages over it.
func TestBack(t *testing.T) {
	services := append(console.Services(), console.Service{ID: "own", Section: words("Own"), Title: words("Own"), Icon: lucide.Box, View: func(*session.Session, session.Account) core.Node {
		return console.Page{Title: "Own", Body: core.Text{Content: "An app's page"}, TestID: "own-page"}
	}})
	app := start(t, 390, console.View{Session: cftest.Demo().Session(), Services: services})
	app.WaitFor("id:service-own", 5*time.Second)
	for _, leave := range []func(){app.Back, func() { app.Press("id:leave") }} {
		app.Press("id:service-own")
		app.WaitFor("id:own-page", 5*time.Second)
		leave()
		app.WaitForGone("id:own-page", 5*time.Second)
		app.WaitFor("id:service-own", 5*time.Second)
	}
	app.Press("id:service-aigateway")
	app.WaitFor("id:gateway-production", 5*time.Second)
	app.Press("id:gateway-production")
	app.WaitFor("id:gateway-page", 5*time.Second)
	app.Back()
	app.WaitForGone("id:gateway-page", 5*time.Second)
	app.WaitFor("id:gateway-production", 5*time.Second)
	app.Back()
	app.WaitForGone("id:gateway-production", 5*time.Second)
	app.WaitFor("id:service-own", 5*time.Second)

	// A view in a page of another's stack is a page over the first one too.
	app.Press("id:service-zones")
	app.WaitFor("id:zone-"+cftest.ZoneID, 5*time.Second)
	app.Press("id:zone-" + cftest.ZoneID)
	app.WaitFor("id:page-dns", 5*time.Second)
	app.Press("id:page-dns")
	app.WaitFor("id:dns", 5*time.Second)
	app.Back()
	app.WaitForGone("id:dns", 5*time.Second)
	if app.Exists("id:service-own") {
		t.Fatal("back from a page in a page goes to the sidebar")
	}
}

// TestServices opens every service, wide and narrow: none may fail to load or lack an answer in the demo.
func TestServices(t *testing.T) { openServices(t, "en-US") }

// TestServicesChinese is TestServices in the other language, apart from it because the two together take longer in a window on macOS than the three minutes a test has.
func TestServicesChinese(t *testing.T) { openServices(t, "zh-Hans-CN") }

func openServices(t *testing.T, locale string) {
	t.Helper()
	for _, width := range []core.Points{1000, 390} {
		t.Run(strconv.Itoa(int(width)), func(t *testing.T) {
			app := nsgotest.Start(t, func(*core.Scope) core.Node {
				return console.View{Session: cftest.Demo().Session(), Services: console.Services()}
			},
				nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: locale}))
			for _, s := range console.Services() {
				app.WaitFor("id:service-"+s.ID, 5*time.Second)
				app.Press("id:service-" + s.ID)
				app.Advance(time.Second)
				if app.Exists("id:failure") {
					t.Errorf("%s fails to load", s.ID)
				}
				if width < 720 {
					app.Press("id:leave")
					app.Advance(time.Second)
				}
			}
		})
	}
}

// TestZonePages opens every page of a zone, which shows its own header with a way back.
func TestZonePages(t *testing.T) {
	for _, width := range []core.Points{1000, 390} {
		app := start(t, width, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
		app.WaitFor("id:service-zones", 5*time.Second)
		app.Press("id:service-zones")
		app.WaitFor("id:zone-"+cftest.ZoneID, 5*time.Second)
		app.Press("id:zone-" + cftest.ZoneID)
		for _, page := range []string{"dns", "email", "caching", "ssl", "security", "speed", "speedtests", "health", "crawlers", "rules", "firewall", "loadbalancing", "customhostnames", "zaraz", "waitingrooms", "logpush"} {
			app.WaitFor("id:page-"+page, 5*time.Second)
			app.ScrollIntoView("id:page-" + page)
			app.Press("id:page-" + page)
			app.WaitForGone("id:page-dns", 5*time.Second)
			app.Advance(time.Second)
			if app.Exists("id:failure") {
				t.Errorf("%s fails to load", page)
			}
			app.Back()
		}
	}
}

// TestEmailName calls the email page of a zone by its own title.
func TestEmailName(t *testing.T) {
	for locale, name := range map[string]string{"en-US": "Email", "zh-CN": "电子邮件"} {
		app := nsgotest.Start(t, func(*core.Scope) core.Node {
			return console.View{Session: cftest.Demo().Session(), Services: console.Services()}
		}, nsgotest.Size(1000, 760), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: locale}))
		walk(app, "id:service-zones", "id:zone-"+cftest.ZoneID)
		app.WaitFor("id:page-email", 5*time.Second)
		if label := app.Find("id:page-email").Props.Label; label != name {
			t.Errorf("the page is called %q", label)
		}
		app.Press("id:page-email")
		app.WaitFor("id:email >> text:/^"+name+"$/", 5*time.Second)
	}
}

// TestLook saves each service's first page in the console; only a run on a platform draws.
func TestLook(t *testing.T) {
	look := func(name string, width core.Points, locale string, dark bool, only ...string) {
		t.Run(name, func(t *testing.T) {
			app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
				if dark {
					cx.SetAppearance(core.AppearanceDark)
				}
				return console.View{Session: cftest.Demo().Session(), Services: console.Services()}
			}, nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: locale}))
			app.WaitFor("id:service-zones", 5*time.Second)
			if width < 720 {
				app.Screenshot(name + "-sidebar")
			}
			for _, id := range only {
				app.Press("id:service-" + id)
				app.Advance(time.Second)
				app.Screenshot(name + "-" + id)
				if id == "workers" {
					if width >= 720 {
						app.Hover("id:refresh")
						app.Advance(time.Second)
						app.Screenshot(name + "-shortcut")
						app.HoverOut()
						app.Advance(time.Second)
					}
					app.Press("id:more")
					app.Advance(time.Second)
					app.Screenshot(name + "-menu")
					app.Press("id:more")
				}
				if width < 720 {
					app.Press("id:leave")
					app.Advance(time.Second)
				}
			}
		})
	}
	for _, c := range []struct {
		name   string
		width  core.Points
		locale string
	}{{"sign-in", 1180, "en-US"}, {"sign-in-phone", 360, "en-US"}, {"sign-in-chinese", 1180, "zh-Hans-CN"}} {
		t.Run(c.name, func(t *testing.T) {
			app := nsgotest.Start(t, func(*core.Scope) core.Node { return console.SignIn{Name: "Acme"} }, nsgotest.Size(c.width, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: c.locale}))
			app.WaitFor("id:create-read-token", 5*time.Second)
			app.Screenshot(c.name)
		})
	}
	look("light", 1180, "en-US", false, "home", "zones", "registrar", "webanalytics", "workers", "durableobjects", "workflows", "containers", "pages", "queues", "k2", "flagship", "browser", "r2", "d1", "kv", "hyperdrive", "vectorize", "analyticsengine", "pipelines", "secretsstore", "workersai", "aigateway", "aisearch", "images", "stream", "realtime", "access", "gateway", "devices", "tunnels", "vpc", "turnstile", "lists", "securitycenter", "urlscanner", "account", "members", "tokens", "audit", "logpush", "notifications", "billing")
	look("dark", 1180, "en-US", true, "zones", "workers", "workersai")
	look("chinese", 1180, "zh-Hans-CN", false, "home", "zones", "r2", "aigateway")
	look("phone", 390, "en-US", false, "home", "zones", "workers", "tunnels", "access", "tokens")

	for name, width := range map[string]core.Points{"website": 1000, "phone-website": 360} {
		t.Run(name, func(t *testing.T) {
			app := start(t, width, console.View{Session: cftest.Demo().Session(), Services: console.Services()})
			app.WaitFor("id:service-zones", 5*time.Second)
			app.Press("id:service-zones")
			app.WaitFor("id:zone-"+cftest.ZoneID, 5*time.Second)
			app.Press("id:zone-" + cftest.ZoneID)
			app.WaitFor("id:page-email", 5*time.Second)
			app.ScrollIntoView("id:page-email")
			app.Advance(time.Second)
			app.Screenshot(name)
		})
	}
	for name, width := range map[string]core.Points{"details": 1000, "phone-details": 360} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			expiring(s, 12*24*time.Hour+time.Hour)
			app := start(t, width, console.View{Session: s.Session(), Services: console.Services()})
			app.WaitFor("id:account-details", 5*time.Second)
			app.Press("id:account-details")
			app.WaitFor("id:credential", 5*time.Second)
			app.Advance(time.Second)
			app.Screenshot(name)
		})
	}

	for name, width := range map[string]core.Points{"alone": 1000, "phone-alone": 360} {
		t.Run(name, func(t *testing.T) {
			app := nsgotest.Start(t, func(*core.Scope) core.Node { return alone["workers"](cftest.Demo().Session(), "", func() {}) }, nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
			app.WaitFor("id:script-acme-api", 5*time.Second)
			app.Advance(time.Second)
			app.Screenshot(name)
		})
	}

	for name, width := range map[string]core.Points{"find": 1000, "find-phone": 360} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			s.Handle("GET /accounts/{account}/queues", func(*cftest.Request) cftest.Response {
				return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
			})
			app := start(t, width, console.View{Session: s.Session(), Services: console.Services()})
			search(app, "")
			app.Advance(time.Second)
			app.Screenshot(name)
			app.Type("id:finder", "acme")
			app.WaitFor("role:option /^acme-api$/", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "-typed")
		})
	}

	t.Run("own page", func(t *testing.T) {
		services := append(console.Services()[:2:2], console.Service{ID: "own", Section: words("Own"), Title: words("On call"), Icon: lucide.Phone, View: func(*session.Session, session.Account) core.Node {
			return console.Page{Title: "On call", Body: core.Text{Content: "An app's page", Style: core.Style{Margin: core.All(16)}}}
		}})
		app := start(t, 390, console.View{Session: cftest.Demo().Session(), Services: services})
		app.WaitFor("id:service-own", 5*time.Second)
		app.Press("id:service-own")
		app.Advance(time.Second)
		app.Screenshot("phone-own")
	})

	for name, width := range map[string]core.Points{"read-only": 1000, "read-only-phone": 360} {
		t.Run(name, func(t *testing.T) {
			app := start(t, width, console.View{Session: readOnly(cftest.Demo()), Services: console.Services()})
			app.WaitFor("id:service-zones", 5*time.Second)
			app.Press("id:service-zones")
			walk(app, "id:zone-"+cftest.ZoneID, "id:page-dns")
			app.WaitFor("text:/192.0.2.24/", 5*time.Second)
			app.Advance(time.Second)
			app.Screenshot(name)
			app.Press("text:/192.0.2.24/")
			app.WaitFor("id:record-form", 5*time.Second)
			app.Advance(time.Second)
			app.Screenshot(name + "-form")
		})
	}

	for name, width := range map[string]core.Points{"website-own": 1000, "website-own-phone": 360} {
		t.Run(name, func(t *testing.T) {
			app := start(t, width, console.View{Session: cftest.Demo().Session(), Services: console.Services(deploys())})
			app.WaitFor("id:service-zones", 5*time.Second)
			app.Press("id:service-zones")
			app.WaitFor("id:zone-"+cftest.ZoneID, 5*time.Second)
			app.Press("id:zone-" + cftest.ZoneID)
			app.WaitFor("id:page-deploys", 5*time.Second)
			app.ScrollIntoView("id:page-deploys")
			app.Advance(time.Second)
			app.Screenshot(name)
			app.Press("id:page-deploys")
			app.WaitFor("id:deploys", 5*time.Second)
			app.Advance(time.Second)
			app.Screenshot(name + "-page")
		})
	}
}

// deploys is a page that an app adds to each website.
func deploys() zones.Page {
	return zones.Page{ID: "deploys", Title: words("Deploys"), Icon: lucide.Rocket, View: func(_ *session.Session, z zones.Zone, back func()) core.Node {
		return console.Page{Title: "Deploys", Back: back, Body: core.Text{Content: "Deploys of " + z.Name, Style: core.Style{Margin: core.All(16)}}, TestID: "deploys"}
	}}
}

// TestOwnZonePage opens a page of the app's own from a website, after the console's, and leads back out of it by its button and the system's back.
func TestOwnZonePage(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		app := start(t, width, console.View{Session: cftest.Demo().Session(), Services: console.Services(deploys())})
		app.WaitFor("id:service-zones", 5*time.Second)
		app.Press("id:service-zones")
		app.WaitFor("id:zone-"+cftest.ZoneID, 5*time.Second)
		app.Press("id:zone-" + cftest.ZoneID)
		app.WaitFor("role:button Deploys", 5*time.Second)
		for _, page := range append(zones.Pages(), zones.Page{ID: "email"}, zones.Page{ID: "rules"}, zones.Page{ID: "firewall"}, zones.Page{ID: "loadbalancing"}, zones.Page{ID: "customhostnames"}, zones.Page{ID: "zaraz"}, zones.Page{ID: "waitingrooms"}) {
			if !app.Exists("id:page-" + page.ID) {
				t.Errorf("the console's own page %s is gone", page.ID)
			}
		}
		for _, leave := range []func(){app.Back, func() { app.Press("id:deploys >> role:button Back") }} {
			app.Press("id:page-deploys")
			app.WaitFor("text:Deploys of example.com", 5*time.Second)
			leave()
			app.WaitForGone("id:deploys", 5*time.Second)
			app.WaitFor("id:page-deploys", 5*time.Second)
		}
	}
}

// TestHeld asks before a service that would lose something is replaced, by another or for another account.
func TestHeld(t *testing.T) {
	var unsaved *core.Signal[bool]
	services := own()
	services[0].View = func(_ *session.Session, a session.Account) core.Node {
		return editing{account: a.Name, unsaved: &unsaved}
	}
	app := start(t, 1000, console.View{Session: cftest.Demo().Session(), Services: services})
	app.WaitFor("text:Editing for Acme Labs", 5*time.Second)
	app.Press("id:service-two")
	app.WaitFor("text:Two of Acme Labs", 5*time.Second)
	app.Press("id:service-one")
	app.WaitFor("text:Editing for Acme Labs", 5*time.Second)
	app.Post(func() { unsaved.Set(true) })
	// On a device the post may run after the press that follows it.
	app.WaitFor("text:Editing for Acme Labs, unsaved", 5*time.Second)
	app.Press("id:service-two")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	if app.Exists("text:Two of Acme Labs") {
		t.Fatal("the service went although the user stayed")
	}
	app.Press("id:account")
	app.Press("text:Side Projects")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("text:Editing for Side Projects", 5*time.Second)
}

type editing struct {
	account string
	unsaved **core.Signal[bool]
}

func (e editing) Render(cx *core.Scope) core.Node {
	*e.unsaved = core.NewSignal(cx, false)
	console.Hold(cx, (*e.unsaved).Get)
	return core.Text{ContentFunc: func() string {
		if (*e.unsaved).Get() {
			return "Editing for " + e.account + ", unsaved"
		}
		return "Editing for " + e.account
	}}
}

// TestBackOut leads out of the console from every state it is in, and asks before what is not saved is lost.
func TestBackOut(t *testing.T) {
	var unsaved *core.Signal[bool]
	services := own()
	services[0].View = func(_ *session.Session, a session.Account) core.Node {
		return editing{account: a.Name, unsaved: &unsaved}
	}
	out := 0
	view := console.View{Session: cftest.Demo().Session(), Services: services, Back: func() { out++ }}
	wide := start(t, 1000, view)
	wide.WaitFor("text:Editing for Acme Labs", 5*time.Second)
	wide.Press("id:back")
	wide.Back()
	if out != 2 {
		t.Fatalf("back led out %d times, not twice", out)
	}
	wide.Post(func() { unsaved.Set(true) })
	wide.WaitFor("text:Editing for Acme Labs, unsaved", 5*time.Second)
	wide.Press("id:back")
	wide.WaitFor("id:confirm", 5*time.Second)
	wide.Press("id:confirm-cancel")
	wide.WaitForGone("id:confirm", 5*time.Second)
	if out != 2 {
		t.Fatal("it led out although the user stayed")
	}
	wide.Press("id:back")
	wide.WaitFor("id:confirm", 5*time.Second)
	wide.Press("id:confirm-action")
	wide.WaitUntil(5*time.Second, func() bool { return out == 3 })

	// In one column the sidebar comes first.
	view.Services = append(console.Services(), console.Service{ID: "own", Title: words("Own"), View: func(*session.Session, session.Account) core.Node {
		return console.Page{Title: "Own", TestID: "own-page"}
	}})
	narrow := start(t, 390, view)
	narrow.WaitFor("id:service-own", 5*time.Second)
	narrow.Press("id:service-own")
	narrow.WaitFor("id:own-page", 5*time.Second)
	narrow.Back()
	narrow.WaitForGone("id:own-page", 5*time.Second)
	if out != 3 {
		t.Fatal("back from a service left the console")
	}
	narrow.Back()
	narrow.Press("id:back")
	if out != 5 {
		t.Fatalf("back from the sidebar led out %d times in all, not 5", out)
	}

	// Without accounts there is no sidebar.
	view.Session = cftest.New().Session()
	none := start(t, 390, view)
	none.WaitFor("id:back", 5*time.Second)
	none.Press("id:back")
	if out != 6 {
		t.Fatal("there is no way out of a console without accounts")
	}
}

// TestLeaver asks for an app that closes one service's view, and knows what a console in it holds.
func TestLeaver(t *testing.T) {
	var unsaved *core.Signal[bool]
	var leaver *console.Leaver
	left := 0
	services := own()
	services[0].View = func(_ *session.Session, a session.Account) core.Node {
		return editing{account: a.Name, unsaved: &unsaved}
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		leaver = console.NewLeaver(cx)
		return core.VStack(core.Style{FlexGrow: 1}, leaver,
			ui.Button{Text: "Sign out", OnPress: func() { leaver.Ask(func() { left++ }) }, TestID: "sign-out"},
			console.View{Session: cftest.Demo().Session(), Services: services})
	}, nsgotest.Size(1000, 700))
	app.WaitFor("text:Editing for Acme Labs", 5*time.Second)
	app.Press("id:sign-out")
	app.WaitUntil(5*time.Second, func() bool { return left == 1 })
	app.Post(func() { unsaved.Set(true) })
	app.WaitFor("text:Editing for Acme Labs, unsaved", 5*time.Second)
	app.Press("id:sign-out")
	app.WaitFor("id:confirm", 5*time.Second)
	if left != 1 {
		t.Fatalf("it left %d times before the user agreed", left)
	}
	known := false
	app.Post(func() { known = leaver.Unsaved() })
	app.WaitUntil(5*time.Second, func() bool { return known })
	app.Press("id:confirm-action")
	app.WaitUntil(5*time.Second, func() bool { return left == 2 })
}
