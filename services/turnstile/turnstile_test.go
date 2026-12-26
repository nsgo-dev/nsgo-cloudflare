package turnstile_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/turnstile"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

func start(t *testing.T, s *cftest.Server, width core.Points, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return turnstile.View{Session: s.Session(), AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Dark: dark}))
}

func TestClient(t *testing.T) {
	s := cftest.Demo()
	c := turnstile.NewClient(s.Session())
	ctx := t.Context()
	made, err := c.Create(ctx, cftest.AccountID, turnstile.Widget{Name: "New", Domains: []string{"example.com"}})
	if err != nil || made.Sitekey == "" || made.Secret == "" || made.Mode != turnstile.Managed || made.Clearance != turnstile.NoClearance {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	old := made.Secret
	if made, err = c.RotateSecret(ctx, cftest.AccountID, made.Sitekey, false); err != nil || made.Secret == old {
		t.Fatalf("RotateSecret = %+v, %v", made, err)
	}
	if err := c.Delete(ctx, cftest.AccountID, made.Sitekey); err != nil {
		t.Fatal(err)
	}
	list, err := c.List(ctx, cftest.AccountID)
	if err != nil || len(list) != 3 || list[0].Name != "Checkout" || list[0].Secret != "" {
		t.Fatalf("List = %+v, %v", list, err)
	}
}

// TestLostAnswer sends neither a rotation nor a new widget twice when Cloudflare's answer does not say whether the first worked.
func TestLostAnswer(t *testing.T) {
	s := cftest.Demo()
	c := turnstile.NewClient(s.Session())
	asked := 0
	lost := func(*cftest.Request) cftest.Response {
		asked++
		return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway")
	}
	s.Handle("POST /accounts/{account}/challenges/widgets", lost)
	s.Handle("POST /accounts/{account}/challenges/widgets/{sitekey}/rotate_secret", lost)
	if _, err := c.Create(t.Context(), cftest.AccountID, turnstile.Widget{Name: "New", Domains: []string{"example.com"}}); err == nil || asked != 1 {
		t.Errorf("Create sent %d requests, %v", asked, err)
	}
	asked = 0
	if _, err := c.RotateSecret(t.Context(), cftest.AccountID, "0x4", false); err == nil || asked != 1 {
		t.Errorf("RotateSecret sent %d requests, %v", asked, err)
	}
}

// TestUpdate sends back the settings Widget does not hold.
func TestUpdate(t *testing.T) {
	s := cftest.Demo()
	c := turnstile.NewClient(s.Session())
	list, err := c.List(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(w turnstile.Widget) bool { return w.Name == "Sign in" })
	if w, err := c.Update(t.Context(), cftest.AccountID, list[i].Sitekey, func(w *turnstile.Widget) error { w.Mode = turnstile.Invisible; return nil }); err != nil || w.Mode != turnstile.Invisible || w.Name != "Sign in" {
		t.Fatalf("Update = %+v, %v", w, err)
	}
	var kept struct{ Offlabel bool }
	if err := s.Session().JSON(t.Context(), "GET", "accounts/"+cftest.AccountID+"/challenges/widgets/"+list[i].Sitekey, nil, nil, &kept); err != nil || !kept.Offlabel {
		t.Fatalf("the update dropped offlabel, %v", err)
	}
}

func TestValidDomain(t *testing.T) {
	for name, want := range map[string]bool{"example.com": true, "a.b.example.com": true, "localhost": true, "127.0.0.1": true, "https://example.com": false, "example.com:443": false, "example.com/x": false, "*.example.com": false, "example": false, "": false, "a..b": false, "a.com，b.com": false, "例子。com": false, "例子.com": true, "a_b.example.com": true} {
		if turnstile.ValidDomain(name) != want {
			t.Errorf("ValidDomain(%q) is %v", name, !want)
		}
	}
}

func TestSnippets(t *testing.T) {
	w := turnstile.Widget{Sitekey: "0xKEY", Secret: "0xSECRET", Region: turnstile.China}
	if got := w.PageSnippet(); !strings.Contains(got, "challenges.cloudflare-cn.com/turnstile/v0/api.js") || !strings.Contains(got, `data-sitekey="0xKEY"`) {
		t.Errorf("PageSnippet = %s", got)
	}
	w.Region = "world"
	for _, l := range turnstile.Languages {
		if got := w.CheckSnippet(l); !strings.Contains(got, "https://challenges.cloudflare.com/turnstile/v0/siteverify") || strings.Contains(got, w.Secret) {
			t.Errorf("CheckSnippet(%q) = %s", l, got)
		}
	}
}

// TestCreate shows the new widget's page with its secret.
func TestCreate(t *testing.T) {
	app := start(t, cftest.Demo(), 900, false)
	app.WaitFor("text:Newsletter", 5*time.Second)
	app.Press("id:add")
	app.Type("id:widget-name", "Comments")
	if app.Enabled("id:widget-form-submit") {
		t.Fatal("a widget without a domain can be created")
	}
	// The domain counts before Return or a comma ends it.
	app.Type("id:widget-domains", "https://blog.example.com/post")
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:widget-form-submit") })
	app.Press("id:widget-form-submit")
	app.WaitFor("id:widget-page", 5*time.Second)
	app.WaitFor("text:blog.example.com", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return strings.HasPrefix(app.Find("id:secret").Text, "0x4") })
}

// TestBadDomain shows a domain Turnstile would refuse with the reason, and saves nothing until it is gone.
func TestBadDomain(t *testing.T) {
	app := start(t, cftest.Demo(), 900, false)
	app.WaitFor("text:Newsletter", 5*time.Second)
	app.Press("id:add")
	app.Type("id:widget-name", "Comments")
	app.Type("id:widget-domains", "example.com,shop.example.net/cart,*.example.org,")
	app.WaitFor("text:shop.example.net", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool {
		return app.Exists("id:bad-domain") && strings.HasPrefix(app.Find("id:bad-domain").Text, "*.example.org")
	})
	if app.Enabled("id:widget-form-submit") {
		t.Fatal("a widget with a wildcard can be created")
	}
	app.Press("label:Remove *.example.org")
	app.WaitForGone("id:bad-domain", 5*time.Second)
	app.Press("id:widget-form-submit")
	app.WaitFor("id:widget-page", 5*time.Second)
}

func TestEdit(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, false)
	app.WaitFor("text:Checkout", 5*time.Second)
	app.Press("text:Checkout")
	app.WaitFor("text:shop.example.com", 5*time.Second)
	if strings.HasPrefix(app.Find("id:secret").Text, "0x") {
		t.Fatal("the secret shows before anyone asked")
	}
	app.Press("id:edit")
	app.WaitFor("id:widget-form", 5*time.Second)
	if app.Enabled("id:widget-form-submit") {
		t.Fatal("a widget nobody changed can be saved")
	}
	app.Clear("id:widget-name")
	app.Type("id:widget-name", "Pay")
	app.Press("id:widget-form-submit")
	app.WaitForGone("id:widget-form", 5*time.Second)
	app.WaitFor("text:Pay", 5*time.Second)
}

// TestEditStale keeps a domain added elsewhere while the widget's page was open, and does not overwrite the domains both changed.
func TestEditStale(t *testing.T) {
	s := cftest.Demo()
	c := turnstile.NewClient(s.Session())
	app := start(t, s, 900, false)
	app.WaitFor("text:Checkout", 5*time.Second)
	app.Press("text:Checkout")
	app.WaitFor("text:shop.example.com", 5*time.Second)
	list, err := c.List(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	add := func(domain string) {
		t.Helper()
		if _, err := c.Update(t.Context(), cftest.AccountID, list[0].Sitekey, func(w *turnstile.Widget) error { w.Domains = append(w.Domains, domain); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	add("a.example.net")
	app.Press("id:edit")
	app.Clear("id:widget-name")
	app.Type("id:widget-name", "Pay")
	app.Press("id:widget-form-submit")
	app.WaitFor("text:shop.example.com, a.example.net", 5*time.Second)
	add("b.example.net")
	app.Press("id:edit")
	app.Type("id:widget-domains", "c.example.net,")
	app.Press("id:widget-form-submit")
	app.WaitFor("text:/changed elsewhere/", 5*time.Second)
	if w, err := c.Get(t.Context(), cftest.AccountID, list[0].Sitekey); err != nil || w.Name != "Pay" || !slices.Equal(w.Domains, []string{"shop.example.com", "a.example.net", "b.example.net"}) {
		t.Fatalf("the widget is now %+v, %v", w, err)
	}
}

func TestRotate(t *testing.T) {
	s := cftest.Demo()
	var body string
	app := start(t, s, 900, false)
	app.WaitFor("text:Checkout", 5*time.Second)
	app.Press("text:Checkout")
	app.WaitFor("id:secret", 5*time.Second)
	s.Handle("POST /accounts/{account}/challenges/widgets/{sitekey}/rotate_secret", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Result(map[string]any{"sitekey": r.PathValue("sitekey"), "name": "Checkout", "secret": "0xNEW"})
	})
	app.Press("id:more")
	app.Press("id:rotate")
	app.Press("id:drop-old")
	app.Press("id:rotate-form-submit")
	app.WaitUntil(5*time.Second, func() bool { return app.Find("id:secret").Text == "0xNEW" })
	if body != `{"invalidate_immediately":true}` {
		t.Fatalf("the request was %s", body)
	}
}

func TestDelete(t *testing.T) {
	app := start(t, cftest.Demo(), 900, false)
	app.WaitFor("text:Checkout", 5*time.Second)
	app.Press("text:Checkout")
	app.WaitFor("id:secret", 5*time.Second)
	app.Press("id:more")
	app.Press("id:delete")
	if app.Enabled("id:confirm-action") {
		t.Fatal("a widget is deleted without its name")
	}
	app.Type("id:confirm-name", "Checkout")
	app.Press("id:confirm-action")
	app.WaitForGone("id:widget-page", 5*time.Second)
	app.WaitForGone("text:Checkout", 5*time.Second)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/challenges/widgets", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900, false)
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	s.Handle("GET /accounts/{account}/challenges/widgets", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", 5*time.Second)
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 390, false)
	app.WaitFor("text:Newsletter", 5*time.Second)
	if app.Exists("text:Site key") {
		t.Fatal("the columns' titles show on a phone")
	}
	app.Press("text:Newsletter")
	app.WaitFor("id:secret", 5*time.Second)
	line := app.Find("text:Site key").Frame.Size.Height
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:reveal") })
	app.Press("id:reveal")
	app.WaitUntil(5*time.Second, func() bool { return strings.HasPrefix(app.Find("id:secret").Text, "0x4") })
	if h := app.Find("text:Secret key").Frame.Size.Height; h > line {
		t.Fatalf("the title beside the secret takes %v points, more than a line's %v", h, line)
	}
	app.Screenshot("phone-secret")
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width core.Points
		dark  bool
	}{"": {900, false}, "phone-": {390, false}, "dark-": {900, true}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo(), look.width, look.dark)
			app.WaitFor("text:Newsletter", 5*time.Second)
			app.Screenshot(name + "widgets")
			app.Press("text:Newsletter")
			app.WaitFor("id:secret", 5*time.Second)
			app.Advance(time.Second)
			app.Screenshot(name + "widget")
			app.Press("id:edit")
			app.Advance(time.Second)
			app.Screenshot(name + "edit")
			app.Press("id:widget-form-cancel")
			app.Advance(time.Second)
			app.Press("id:more")
			app.Press("id:rotate")
			app.Advance(time.Second)
			app.Screenshot(name + "rotate")
		})
	}
}

// TestPastedDomains takes domains as input methods, DNS files and browsers write them.
func TestPastedDomains(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, false)
	app.WaitFor("text:Newsletter", 5*time.Second)
	app.Press("id:add")
	app.Type("id:widget-name", "Comments")
	app.Type("id:widget-domains", "one.example.com，two.example.com、https://three.example.com:8443/x,four.example.com.,Bücher.example.com,")
	for _, d := range []string{"one.example.com", "two.example.com", "three.example.com", "four.example.com", "xn--bcher-kva.example.com"} {
		app.WaitFor("text:"+d, 5*time.Second)
	}
	if app.Exists("id:bad-domain") || !app.Enabled("id:widget-form-submit") {
		t.Fatal("the domains are refused")
	}
}
