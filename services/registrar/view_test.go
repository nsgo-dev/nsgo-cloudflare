package registrar_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/registrar"
)

func TestMain(m *testing.M) {
	registrar.Hurry()
	nsgotest.Main(m)
}

const wait = 5 * time.Second

func start(t *testing.T, s *cftest.Server, width core.Points, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return registrar.View{Session: s.Session(), AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Dark: dark}))
}

// open goes to a registered domain's page.
func open(t *testing.T, s *cftest.Server, width core.Points, name string) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, false)
	app.WaitFor("text:"+name, wait)
	app.Press("text:" + name)
	app.WaitFor("id:registered", wait)
	app.WaitForGone("id:loading", wait)
	return app
}

// look searches for query.
func look(t *testing.T, app *nsgotest.App, query string) {
	t.Helper()
	app.WaitFor("id:find", wait)
	app.Press("id:find")
	app.WaitFor("id:find-hint", wait)
	app.Type("id:find-query", query)
	app.Press("id:find-submit")
	app.WaitFor("id:offer", wait)
}

func TestList(t *testing.T) {
	app := start(t, cftest.Demo(), 900, false)
	app.WaitFor("text:example.com", wait)
	for _, badge := range []string{"Active", "Expires soon", "Expired", "Redemption"} {
		if !app.Exists("id:status >> text:" + badge) {
			t.Errorf("no domain is %s", badge)
		}
	}
	app.Type("id:search", "events")
	app.WaitForGone("text:example.com", wait)
	if !app.Exists("text:acme-events.example") {
		t.Fatal("the search dropped its match")
	}
	app.Type("id:search", "zzz")
	app.WaitFor("id:no-match", wait)
}

func TestDetail(t *testing.T) {
	app := open(t, cftest.Demo(), 900, "example.org")
	for _, text := range []string{"Locked", "Redacted", "Registrant, Administrator, and Billing", "/Acme Labs\n100 Example Street\nAustin, TX 78701\nUS\ndana@example.com/", "/Lee Park/"} {
		app.WaitFor("text:"+text, wait)
	}
	if n := len(app.Query("id:contact")); n != 2 {
		t.Fatalf("the contacts take %d rows", n)
	}
	app.Press("id:open-dashboard")
	if len(app.OpenedURLs) != 1 || app.OpenedURLs[0] != "https://dash.cloudflare.com/"+cftest.AccountID+"/domains/registrations" {
		t.Fatalf("opened %v", app.OpenedURLs)
	}
}

// TestAutoRenew asks before either change, as one lets Cloudflare charge the account and the other loses the domain.
func TestAutoRenew(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 900, "example.org")
	if !app.Enabled("id:auto-renew") || app.Find("id:auto-renew").Props.Checked {
		t.Fatal("auto-renew is on before anyone turned it on")
	}
	writes := func() (n int) {
		for _, r := range s.Requests() {
			if strings.HasPrefix(r, "PATCH ") {
				n++
			}
		}
		return n
	}
	app.Press("id:auto-renew")
	app.WaitFor("text:/expires within 30 days, so Cloudflare may charge the account right away/", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)
	if n := writes(); n != 0 {
		t.Fatalf("%d changes were sent before the user agreed", n)
	}
	app.Press("id:auto-renew")
	app.Press("id:confirm-action")
	app.WaitFor("text:Auto-renew is on", wait)
	app.WaitUntil(wait, func() bool { return app.Find("id:auto-renew").Props.Checked })
	app.Press("id:auto-renew")
	app.WaitFor("text:/unless it is renewed in the dashboard before then/", wait)
	app.Press("id:confirm-action")
	app.WaitUntil(wait, func() bool { return !app.Find("id:auto-renew").Props.Checked })
	if n := writes(); n != 2 {
		t.Fatalf("%d changes were sent", n)
	}
}

// TestChangeDuringRefresh turns auto-renew on while an answer from before that is on its way. The switch showing off again would have the user leave a domain to be charged for.
func TestChangeDuringRefresh(t *testing.T) {
	s := late.New(cftest.Demo())
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return registrar.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("text:example.org", wait)
	app.Press("text:example.org")
	app.WaitFor("id:registered", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	old := s.Hold(http.MethodGet, "/registrations/example.org")
	app.Press("id:refresh")
	old.Given()
	app.Press("id:auto-renew")
	app.Press("id:confirm-action")
	app.WaitUntil(wait, func() bool { return app.Find("id:auto-renew").Props.Checked })
	old.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	if !app.Find("id:auto-renew").Props.Checked {
		t.Fatal("the older answer brought the old state back")
	}
}

// TestRefusedChange says what Cloudflare said in the dialog, and leaves the switch where it is.
func TestRefusedChange(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 900, "example.com")
	s.Handle("PATCH "+registrations+"/{domain}", func(*cftest.Request) cftest.Response {
		return flow("failed", map[string]any{"error": map[string]any{"code": "registry_error", "message": "The registry refused the change"}})
	})
	app.Press("id:auto-renew")
	app.Press("id:confirm-action")
	app.WaitFor("text:/The registry refused the change/", wait)
	app.Press("id:confirm-cancel")
	app.WaitUntil(wait, func() bool { return app.Find("id:auto-renew").Props.Checked })
}

// TestExpired has no switch for a domain Cloudflare no longer renews by itself.
func TestExpired(t *testing.T) {
	app := open(t, cftest.Demo(), 900, "acme-events.example")
	if app.Enabled("id:auto-renew") {
		t.Fatal("auto-renew can be turned on after the domain expired")
	}
	if !app.Exists("text:Public") {
		t.Fatal("the page does not say that the contacts are public")
	}
}

// TestNoContacts shows the registration when its contacts cannot be read.
func TestNoContacts(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, false)
	app.WaitFor("text:example.com", wait)
	s.Handle("GET "+registrations+"/{domain}/contacts", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app.Press("text:example.com")
	app.WaitFor("text:/lacks the permission/", wait)
	if !app.Exists("id:expires") {
		t.Fatal("the registration is gone with the contacts")
	}
	s.Handle("GET "+registrations+"/{domain}/contacts", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"contacts": map[string]any{}})
	})
	app.Press("id:retry")
	app.WaitFor("text:None on file", wait)
}

// TestFind puts the domain that was typed first, though it is taken, and shows prices as Cloudflare writes them.
func TestFind(t *testing.T) {
	app := start(t, cftest.Demo(), 900, false)
	look(t, app, "https://Acme.com/")
	app.WaitFor("id:offer-acme.com", wait)
	if !app.Exists("id:standing >> text:Taken") || !app.Exists("text:10.46 USD") {
		t.Fatal("the domain that was typed is not there with the others' prices")
	}
	app.Press("text:getacme.xyz")
	app.WaitFor("id:offer-page", wait)
	app.WaitFor("id:price >> text:2.04 USD", wait)
	if !app.Exists("id:renewal >> text:11.18 USD") {
		t.Fatal("what the years after the first cost is not said")
	}
	app.Press("label:Back")
	app.WaitFor("id:find-page", wait)
	if app.Find("id:find-query").Text != "https://Acme.com/" || !app.Exists("text:getacme.xyz") {
		t.Fatal("the search is gone after a look at one domain")
	}
}

// TestFindOdd finds what one of the two requests of a search is answered with when Cloudflare refuses the other: it checks no name that is no domain's, and searches for none in Punycode.
func TestFindOdd(t *testing.T) {
	for query, found := range map[string]string{"acme@shop.com": "id:offer-getacmeshop.com", "bücher.com": "id:offer-xn--bcher-kva.com"} {
		t.Run(query, func(t *testing.T) {
			app := start(t, cftest.Demo(), 900, false)
			app.WaitFor("id:find", wait)
			app.Press("id:find")
			app.WaitFor("id:find-hint", wait)
			app.Type("id:find-query", query)
			app.Press("id:find-submit")
			app.WaitFor(found, wait)
		})
	}
}

// TestNotSold says why a domain cannot be registered.
func TestNotSold(t *testing.T) {
	for query, why := range map[string]string{"acme.com": "/registered already/", "ai.com": "/premium price/", "acme-shop.lol": "/registered in the dashboard/", "acme-shop.example": "/does not sell this extension/"} {
		t.Run(query, func(t *testing.T) {
			app := start(t, cftest.Demo(), 900, false)
			look(t, app, query)
			app.WaitFor("id:offer-"+query, wait)
			app.Press("id:offer-" + query)
			app.WaitFor("text:"+why, wait)
			if app.Exists("id:price") {
				t.Error("a domain that is not for sale has a price")
			}
		})
	}
}

// TestNotADomain has nothing to show for what Cloudflare leaves out of its answer.
func TestNotADomain(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, false)
	look(t, app, "acme-shop.com")
	s.Handle("POST /accounts/{account}/registrar/domain-check", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"domains": []any{}})
	})
	app.Press("id:offer-acme-shop.com")
	app.WaitFor("text:/acme-shop.com is not a domain that can be checked/", wait)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+registrations, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900, false)
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle("GET "+registrations, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

// within checks that each of ids is whole in a window of width.
func within(t *testing.T, app *nsgotest.App, width core.Points, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if b := app.FindMounted("id:" + id).Bounds(); b.Size.Width <= 0 || b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
			t.Errorf("%s spans %v to %v of %v points", id, b.Origin.X, b.Origin.X+b.Size.Width, width)
		}
	}
}

func TestPhone(t *testing.T) {
	const width = 360
	app := open(t, cftest.Demo(), width, "example.com")
	within(t, app, width, "expires", "registered", "auto-renew", "open-dashboard", "lock", "whois")
	app.Press("label:Back")
	app.WaitFor("id:find", wait)
	within(t, app, width, "find", "search")
	look(t, app, "acme-shop.xyz")
	within(t, app, width, "find-query", "find-submit")
	app.WaitFor("id:offer-acme-shop.xyz", wait)
	if !app.Exists("text:/2.04 USD/") {
		t.Error("the price is missing on a phone")
	}
	app.Press("id:offer-acme-shop.xyz")
	app.WaitFor("id:price", wait)
	within(t, app, width, "price", "renewal", "offer-page >> id:standing")
}

// TestLabels finds the controls as a screen reader names them.
func TestLabels(t *testing.T) {
	app := open(t, cftest.Demo(), 900, "example.com")
	for _, label := range []string{"Back", "Refresh", "Auto-renew", "Open dashboard"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is labelled %s", label)
		}
	}
	app.Press("label:Back")
	app.WaitFor("label:Search domains", wait)
	app.Press("label:Find a domain")
	app.WaitFor("label:Name or domain", wait)
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width core.Points
		dark  bool
	}{"": {900, false}, "phone-": {390, false}, "dark-": {900, true}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo(), look.width, look.dark)
			shot := func(what string) {
				t.Helper()
				app.Advance(time.Second)
				app.Screenshot(name + what)
			}
			app.WaitFor("text:example.com", wait)
			shot("domains")
			app.Press("text:example.org")
			app.WaitFor("text:/Lee Park/", wait)
			shot("domain")
			app.Press("id:auto-renew")
			app.WaitFor("id:confirm", wait)
			shot("auto-renew")
			app.Press("id:confirm-cancel")
			app.WaitForGone("id:confirm", wait)
			app.Press("label:Back")
			app.WaitFor("id:find", wait)
			app.Press("id:find")
			app.Type("id:find-query", "acme.com")
			app.Press("id:find-submit")
			app.WaitFor("text:getacme.xyz", wait)
			shot("find")
			app.Press("text:getacme.xyz")
			app.WaitFor("id:price", wait)
			shot("offer")
		})
	}
}
