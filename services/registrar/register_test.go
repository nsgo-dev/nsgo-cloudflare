package registrar_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/registrar"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// shop is a domain nobody has.
const shop = "acme-shop.xyz"

func offerOf(t *testing.T, c *registrar.Client, name string) registrar.Offer {
	t.Helper()
	found, err := c.Check(t.Context(), cftest.AccountID, name)
	if err != nil || len(found) != 1 {
		t.Fatalf("Check(%s) = %+v, %v", name, found, err)
	}
	return found[0]
}

// orders counts the orders s got.
func orders(s *cftest.Server) (n int) {
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, "POST ") && strings.HasSuffix(r, "/registrar/registrations") {
			n++
		}
	}
	return n
}

func TestTotal(t *testing.T) {
	for _, c := range []struct {
		price, renewal string
		years          int
		want           string
	}{
		{"10.46", "10.46", 1, "10.46"}, {"2.04", "11.18", 3, "24.40"}, {"0.1", "0.2", 10, "1.9"}, {"8.57", "", 1, "8.57"}, {"5", "7.125", 2, "12.125"},
		{"8.57", "", 2, ""}, {"", "", 1, ""}, {"free", "1", 1, ""}, {"8.57", "8.57", 0, ""},
	} {
		if got := (registrar.Order{Offer: registrar.Offer{Price: c.price, Renewal: c.renewal}, Years: c.years}).Total(); got != c.want {
			t.Errorf("%s and %s for %d years are %q, want %q", c.price, c.renewal, c.years, got, c.want)
		}
	}
}

func TestTerms(t *testing.T) {
	s := cftest.Demo()
	c := registrar.NewClient(s.Session())
	for name, want := range map[string]registrar.Terms{
		"acme-shop.com":   {MinYears: 1, MaxYears: 10},
		"acme-shop.ai":    {MinYears: 2, MaxYears: 10},
		"acme-shop.co.uk": {MinYears: 1, MaxYears: 10, NoPrivacy: true, More: true},
		"acme-shop.shop":  {MinYears: 1, MaxYears: 10},
	} {
		if got, err := c.Terms(t.Context(), cftest.AccountID, name); err != nil || got != want {
			t.Errorf("Terms(%s) = %+v, %v", name, got, err)
		}
	}
	// The schemas are described nowhere, so one that is another than expected leaves the decision to Cloudflare.
	for _, schema := range []any{nil, []any{}, map[string]any{"properties": map[string]any{"years": true}}} {
		s.Handle("GET /accounts/{account}/registrar/extensions/{extension}", func(*cftest.Request) cftest.Response {
			return cftest.Result(map[string]any{"registration_schema": schema})
		})
		if got, err := c.Terms(t.Context(), cftest.AccountID, "acme-shop.com"); err != nil || got != (registrar.Terms{MinYears: 1, MaxYears: 10}) {
			t.Errorf("Terms with the schema %v = %+v, %v", schema, got, err)
		}
	}
}

func TestRegister(t *testing.T) {
	s := cftest.Demo()
	c := registrar.NewClient(s.Session())
	o := registrar.Order{Offer: offerOf(t, c, shop), Years: 2, AutoRenew: true}
	if p, err := c.Register(t.Context(), cftest.AccountID, o); err != nil || p.Stage != registrar.Done {
		t.Fatalf("Register = %+v, %v", p, err)
	}
	d, err := c.Get(t.Context(), cftest.AccountID, shop)
	if err != nil || !d.AutoRenew || !d.Private || d.Expires.Year() != time.Now().UTC().Year()+2 {
		t.Fatalf("Get = %+v, %v", d, err)
	}
	// The same order again finds the domain taken, and buys nothing.
	_, err = c.Register(t.Context(), cftest.AccountID, o)
	if changed, ok := errors.AsType[*registrar.ChangedError](err); !ok || changed.Offer.Available || orders(s) != 1 {
		t.Fatalf("a second order: %v, after %d", err, orders(s))
	}
	o = registrar.Order{Offer: offerOf(t, c, "acme-shop.com"), Years: 1, Public: true}
	if _, err := c.Register(t.Context(), cftest.AccountID, o); err != nil {
		t.Fatal(err)
	}
	if d, err := c.Get(t.Context(), cftest.AccountID, "acme-shop.com"); err != nil || d.Private || d.AutoRenew {
		t.Fatalf("Get = %+v, %v", d, err)
	}
}

// TestChangedOffer buys nothing at a price the buyer has not seen.
func TestChangedOffer(t *testing.T) {
	s := cftest.Demo()
	c := registrar.NewClient(s.Session())
	seen := offerOf(t, c, shop)
	for name, change := range map[string]func(*registrar.Offer){
		"price": func(o *registrar.Offer) { o.Price = "1.99" }, "renewal": func(o *registrar.Offer) { o.Renewal = "9.99" }, "currency": func(o *registrar.Offer) { o.Currency = "EUR" },
	} {
		o := seen
		change(&o)
		_, err := c.Register(t.Context(), cftest.AccountID, registrar.Order{Offer: o, Years: 1})
		if changed, ok := errors.AsType[*registrar.ChangedError](err); !ok || changed.Offer != seen {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := c.Register(t.Context(), cftest.AccountID, registrar.Order{Offer: seen}); err == nil {
		t.Error("an order for no years went through")
	}
	if n := orders(s); n != 0 {
		t.Errorf("%d orders were sent", n)
	}
}

// ordering has s take orders as answer says, and look for one in state, or none when it is empty.
func ordering(s *cftest.Server, state string, more map[string]any, answer func() cftest.Response) {
	sent := false
	s.Handle("POST "+registrations, func(*cftest.Request) cftest.Response {
		sent = true
		return answer()
	})
	s.Handle("GET "+registrations+"/{domain}/registration-status", func(*cftest.Request) cftest.Response {
		if !sent || state == "" {
			return cftest.Refuse(http.StatusNotFound, 10000, "No workflow found for "+shop)
		}
		return flow(state, more)
	})
}

// silent has s lose the answer to an order, and say nothing of any registration after it.
func silent(s *cftest.Server) {
	sent := false
	s.Handle("POST "+registrations, func(*cftest.Request) cftest.Response {
		sent = true
		return badGateway()
	})
	s.Handle("GET "+registrations+"/{domain}/registration-status", func(*cftest.Request) cftest.Response {
		if sent {
			return cftest.Refuse(http.StatusBadRequest, 1, "Not now")
		}
		return cftest.Refuse(http.StatusNotFound, 10000, "No workflow found for "+shop)
	})
}

func badGateway() cftest.Response { return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway") }

// TestLostOrder sends an order once, whatever comes back, and tells what became of it.
func TestLostOrder(t *testing.T) {
	for name, c := range map[string]struct {
		state string
		more  map[string]any
		want  func(registrar.Purchase, error) bool
	}{
		"under way": {"in_progress", nil, func(p registrar.Purchase, err error) bool { return err == nil && p.Stage == registrar.Working }},
		"waiting": {"action_required", map[string]any{"context": map[string]any{"action": registrar.ConfirmEmail, "confirmation_sent_to": "d***@example.com"}}, func(p registrar.Purchase, err error) bool {
			return err == nil && p == registrar.Purchase{Stage: registrar.NeedsYou, Action: registrar.ConfirmEmail, SentTo: "d***@example.com"}
		}},
		"failed": {"failed", map[string]any{"error": map[string]any{"code": "payment_failed", "message": "The payment was declined"}}, func(_ registrar.Purchase, err error) bool {
			f, ok := errors.AsType[*registrar.Failure](err)
			return ok && f.Message == "The payment was declined"
		}},
		"never arrived":                   {"", nil, func(_ registrar.Purchase, err error) bool { return errors.Is(err, registrar.ErrNotRegistered) }},
		"gone through without the domain": {"succeeded", nil, func(_ registrar.Purchase, err error) bool { return errors.Is(err, registrar.ErrUnsure) }},
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			ordering(s, c.state, c.more, badGateway)
			client := registrar.NewClient(s.Session())
			if p, err := client.Register(t.Context(), cftest.AccountID, registrar.Order{Offer: offerOf(t, client, shop), Years: 1}); !c.want(p, err) {
				t.Errorf("Register = %+v, %v", p, err)
			}
			if n := orders(s); n != 1 {
				t.Errorf("%d orders were sent", n)
			}
		})
	}
}

// TestLostAndDone finds a domain that was bought though the answer was lost.
func TestLostAndDone(t *testing.T) {
	s := cftest.Demo()
	c := registrar.NewClient(s.Session())
	offer := offerOf(t, c, shop)
	ordering(s, "succeeded", nil, badGateway)
	s.Handle("GET "+registrations+"/{domain}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"domain_name": shop, "status": "active"})
	})
	if p, err := c.Register(t.Context(), cftest.AccountID, registrar.Order{Offer: offer, Years: 1}); err != nil || p.Stage != registrar.Done || orders(s) != 1 {
		t.Fatalf("Register = %+v, %v after %d orders", p, err, orders(s))
	}
}

// TestUnsureOrder cannot tell, and says so, when nothing answers after the order.
func TestUnsureOrder(t *testing.T) {
	s := cftest.Demo()
	c := registrar.NewClient(s.Session())
	offer := offerOf(t, c, shop)
	silent(s)
	if _, err := c.Register(t.Context(), cftest.AccountID, registrar.Order{Offer: offer, Years: 1}); !errors.Is(err, registrar.ErrUnsure) || orders(s) != 1 {
		t.Fatalf("Register: %v after %d orders", err, orders(s))
	}
}

// TestUnderway does not order what is being registered already, and nothing at all when it cannot look first.
func TestUnderway(t *testing.T) {
	s := cftest.Demo()
	c := registrar.NewClient(s.Session())
	offer := offerOf(t, c, shop)
	s.Handle("GET "+registrations+"/{domain}/registration-status", func(*cftest.Request) cftest.Response { return flow("blocked", nil) })
	if p, err := c.Register(t.Context(), cftest.AccountID, registrar.Order{Offer: offer, Years: 1}); err != nil || p.Stage != registrar.Blocked {
		t.Errorf("Register = %+v, %v", p, err)
	}
	s.Handle("GET "+registrations+"/{domain}/registration-status", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	if _, err := c.Register(t.Context(), cftest.AccountID, registrar.Order{Offer: offer, Years: 1}); session.KindOf(err) != session.KindForbidden {
		t.Errorf("Register: %v", err)
	}
	if n := orders(s); n != 0 {
		t.Errorf("%d orders were sent", n)
	}
}

// TestNoWorkflow takes the words for a domain that was never registered here as such, whatever status comes with them, and buys it.
func TestNoWorkflow(t *testing.T) {
	s := cftest.Demo()
	c := registrar.NewClient(s.Session())
	s.Handle("GET "+registrations+"/{domain}/registration-status", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10000, "No workflow found for "+shop)
	})
	if p, err := c.Underway(t.Context(), cftest.AccountID, shop); err != nil || p != nil {
		t.Errorf("Underway = %+v, %v", p, err)
	}
	if p, err := c.Register(t.Context(), cftest.AccountID, registrar.Order{Offer: offerOf(t, c, shop), Years: 1}); err != nil || p.Stage != registrar.Done {
		t.Errorf("Register = %+v, %v", p, err)
	}
}

// toOffer opens the page of a domain found by its name.
func toOffer(t *testing.T, s *cftest.Server, width core.Points, name string) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, false)
	look(t, app, name)
	app.WaitFor("id:offer-"+name, wait)
	app.Press("id:offer-" + name)
	app.WaitFor("id:offer-page", wait)
	app.WaitForGone("id:loading", wait)
	return app
}

// pay presses Register and agrees to what is asked.
func pay(t *testing.T, app *nsgotest.App, name string) {
	t.Helper()
	app.Press("id:register")
	app.WaitFor("id:confirm", wait)
	app.Type("id:confirm-name", name)
	app.Press("id:confirm-action")
}

// TestBuy says the exact amount, currency and term, and sends the order once the domain is typed.
func TestBuy(t *testing.T) {
	s := cftest.Demo()
	app := toOffer(t, s, 900, shop)
	if app.Find("id:renews").Props.Checked || !app.Find("id:redact").Props.Checked {
		t.Fatal("the switches do not start as Cloudflare's own")
	}
	app.WaitFor("id:total >> text:2.04 USD", wait)
	app.Press("id:years")
	app.Press("text:3 years")
	app.WaitFor("id:total >> text:24.40 USD", wait)
	app.Press("id:renews")
	app.Press("id:register")
	app.WaitFor("text:/charges 24.40 USD for 3 years to the account's default payment method now/", wait)
	if !app.Exists("text:/renews by itself/") || !app.Exists("text:Pay 24.40 USD") || app.Enabled("id:confirm-action") {
		t.Fatal("the question leaves something out, or can be answered without typing the domain")
	}
	app.Type("id:confirm-name", "acme-shop.com")
	if app.Enabled("id:confirm-action") {
		t.Fatal("another domain's name is enough")
	}
	if n := orders(s); n != 0 {
		t.Fatalf("%d orders were sent before the user agreed", n)
	}
	app.Clear("id:confirm-name")
	app.Type("id:confirm-name", shop)
	app.Press("id:confirm-action")
	app.WaitFor("id:domain-page", wait)
	app.WaitFor("text:"+shop+" is registered", wait)
	if n := orders(s); n != 1 || !app.Find("id:auto-renew").Props.Checked {
		t.Fatalf("%d orders were sent", n)
	}
	app.Press("label:Back")
	app.WaitFor("id:offer-"+shop, wait)
	app.Press("id:offer-" + shop)
	app.WaitFor("id:domain-page", wait)
}

// TestBuyBeforeList goes back to the search while the account's domains are still on their way after an order: the domain is the account's there, and not taken by somebody.
func TestBuyBeforeList(t *testing.T) {
	s := late.New(cftest.Demo())
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return registrar.View{Session: s.Session(), AccountID: cftest.AccountID} },
		nsgotest.Size(900, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	look(t, app, shop)
	app.WaitFor("id:offer-"+shop, wait)
	app.Press("id:offer-" + shop)
	app.WaitFor("id:register", wait)
	list := s.Hold(http.MethodGet, "/registrar/registrations")
	pay(t, app, shop)
	app.WaitFor("id:domain-page", wait)
	list.Given()
	app.Press("label:Back")
	app.WaitFor("id:offer-"+shop, wait)
	app.Press("id:offer-" + shop)
	app.WaitFor("id:domain-page", wait)
	list.Arrive()
}

// TestRefusedOrder says what Cloudflare said, and lets the user try again.
func TestRefusedOrder(t *testing.T) {
	s := cftest.Demo()
	app := toOffer(t, s, 900, shop)
	s.Handle("POST "+registrations, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10000, "Domain limit reached: you cannot register more than 500 domains.")
	})
	pay(t, app, shop)
	app.WaitFor("text:/Domain limit reached/", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:register") })
}

// TestNewPrice shows the price that holds now in place of the one the user agreed to, which is not paid.
func TestNewPrice(t *testing.T) {
	s := cftest.Demo()
	app := toOffer(t, s, 900, shop)
	s.Handle("POST /accounts/{account}/registrar/domain-check", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"domains": []any{map[string]any{"name": shop, "registrable": true, "tier": "standard", "pricing": map[string]any{"currency": "USD", "registration_cost": "11.18", "renewal_cost": "11.18"}}}})
	})
	pay(t, app, shop)
	app.WaitFor("text:The price has changed. Nothing was bought.", wait)
	app.WaitFor("id:total >> text:11.18 USD", wait)
	if n := orders(s); n != 0 {
		t.Fatalf("%d orders were sent", n)
	}
}

// TestLostInView does not offer to buy again until it is known what became of the order.
func TestLostInView(t *testing.T) {
	s := cftest.Demo()
	app := toOffer(t, s, 900, shop)
	silent(s)
	pay(t, app, shop)
	app.WaitFor("text:/may have been bought/", wait)
	if app.Exists("id:register") || !app.Exists("text:Not known yet") {
		t.Fatal("the domain is offered again before anyone looked")
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:look-again") })
	app.Press("id:look-again")
	app.WaitFor("text:Not now", wait)
	if app.Exists("id:register") {
		t.Fatal("the domain is offered again though the look failed")
	}
	s.Handle("GET "+registrations+"/{domain}/registration-status", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusNotFound, 10000, "No workflow found for "+shop)
	})
	app.WaitUntil(wait, func() bool { return app.Enabled("id:look-again") })
	app.Press("id:look-again")
	app.WaitFor("text:The domain is not registered. You can try again.", wait)
	app.WaitUntil(wait, func() bool { return app.Exists("id:register") && app.Enabled("id:register") })
	if n := orders(s); n != 1 {
		t.Fatalf("%d orders were sent", n)
	}
}

// TestLeaveWhileOrdering asks before it goes back from an order on its way, and not once that is over.
func TestLeaveWhileOrdering(t *testing.T) {
	s := late.New(cftest.Demo())
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return registrar.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	look(t, app, shop)
	app.WaitFor("id:offer-"+shop, wait)
	app.Press("id:offer-" + shop)
	app.WaitFor("id:register", wait)
	order := s.Hold(http.MethodPost, "/registrar/registrations")
	pay(t, app, shop)
	app.WaitForGone("id:confirm", wait)
	order.Given()
	app.Press("label:Back")
	app.WaitFor("text:Leave while the order is on its way?", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)
	if !app.Exists("id:offer-page") {
		t.Fatal("the page went away though the user stayed")
	}
	app.Press("label:Back")
	app.WaitFor("id:confirm", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:offer-page", wait)
	// The order went through without its page, and the list has the domain.
	app.Press("label:Back")
	app.WaitFor("text:"+shop, wait)
	if n := orders(s.Server); n != 1 {
		t.Fatalf("%d orders were sent", n)
	}
}

// TestPublicContacts says that an extension without redaction makes the contacts public.
func TestPublicContacts(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/registrar/extensions/{extension}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"registration_schema": map[string]any{"properties": map[string]any{"years": map[string]any{"minimum": 1, "maximum": 10}}}})
	})
	app := toOffer(t, s, 900, shop)
	app.WaitFor("id:public >> text:Public", wait)
	if app.Exists("id:redact") {
		t.Fatal("redaction is offered where the registry has none")
	}
}

// TestWaitsForYou shows what is left to do for a registration, here and on the domain's page once it has one.
func TestWaitsForYou(t *testing.T) {
	s := cftest.Demo()
	app := toOffer(t, s, 900, shop)
	context := map[string]any{"context": map[string]any{"action": registrar.ConfirmEmail, "confirmation_sent_to": "d***@example.com"}}
	ordering(s, "action_required", context, func() cftest.Response { return flow("action_required", context) })
	pay(t, app, shop)
	app.WaitFor("text:Confirm the address in the message sent to d***@example.com.", wait)
	if app.Exists("id:register") {
		t.Fatal("a domain that is being registered is for sale")
	}
	s.Handle("GET "+registrations+"/{domain}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"domain_name": shop, "status": "registration_pending"})
	})
	app.WaitUntil(wait, func() bool { return app.Enabled("id:look-again") })
	app.Press("id:look-again")
	app.WaitFor("id:domain-page", wait)
	app.WaitFor("id:domain-page >> id:progress >> text:Waiting for you", wait)
}

// TestMoreAsked leaves a domain whose registry wants to know more to the dashboard.
func TestMoreAsked(t *testing.T) {
	app := toOffer(t, cftest.Demo(), 900, "acme-shop.co.uk")
	app.WaitFor("text:/asks for more about the registrant/", wait)
	if app.Exists("id:register") || !app.Exists("id:open-dashboard") {
		t.Fatal("the domain can be bought without what its registry asks for")
	}
}

// TestLeastTerm starts at the shortest term an extension takes.
func TestLeastTerm(t *testing.T) {
	app := toOffer(t, cftest.Demo(), 900, "acme-shop.ai")
	app.WaitFor("id:total >> text:160.00 USD", wait)
	app.Press("id:years")
	app.WaitFor("text:10 years", wait)
	if app.Exists("text:1 year") {
		t.Fatal("a term is offered that the registry does not take")
	}
}

func TestBuyPhone(t *testing.T) {
	const width = 360
	app := toOffer(t, cftest.Demo(), width, shop)
	within(t, app, width, "years", "renews", "redact", "offer-page >> id:open-dashboard", "total", "register")
	for _, label := range []string{"Term", "Auto-renew", "Redact contacts in WHOIS", "Register"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is labelled %s", label)
		}
	}
	app.Press("id:register")
	app.WaitFor("id:confirm", wait)
	within(t, app, width, "confirm-name", "confirm-cancel", "confirm-action")
}

// TestBuyLook saves how buying looks; only a run on a platform draws.
func TestBuyLook(t *testing.T) {
	for name, width := range map[string]core.Points{"": 900, "phone-": 390} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			app := toOffer(t, s, width, "getacme.xyz")
			shot := func(what string) {
				t.Helper()
				app.Advance(time.Second)
				app.Screenshot(name + what)
			}
			shot("register")
			app.Press("id:renews")
			app.Press("id:register")
			app.WaitFor("id:confirm", wait)
			shot("register-confirm")
			context := map[string]any{"context": map[string]any{"action": registrar.ConfirmEmail, "confirmation_sent_to": "d***@example.com"}}
			ordering(s, "action_required", context, func() cftest.Response { return flow("action_required", context) })
			app.Type("id:confirm-name", "getacme.xyz")
			app.Press("id:confirm-action")
			app.WaitFor("id:look-again", wait)
			shot("register-waits")
		})
	}
}
