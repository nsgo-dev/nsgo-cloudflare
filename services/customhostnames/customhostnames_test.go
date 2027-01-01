package customhostnames_test

import (
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/customhostnames"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// An app shows the languages its own catalog has.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait = 5 * time.Second
	// free is a zone without Cloudflare for SaaS.
	free = "9a7806061c88ada191ed06f989cc3dac"
)

func show(t *testing.T, s *cftest.Server, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	return showZone(t, s, cftest.ZoneID, "example.com", width, options...)
}

func showZone(t *testing.T, s *cftest.Server, zone, name string, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	options = append([]nsgotest.Option{nsgotest.Size(width, 900), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"})}, options...)
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return customhostnames.View{Session: s.Session(), AccountID: cftest.AccountID, ZoneID: zone, ZoneName: name}
	}, options...)
}

func named(t *testing.T, c *customhostnames.Client, name string) customhostnames.Hostname {
	t.Helper()
	p, err := c.List(t.Context(), cftest.ZoneID, name, 1)
	if err != nil || len(p.Hostnames) != 1 {
		t.Fatalf("List %s = %+v, %v", name, p, err)
	}
	return p.Hostnames[0]
}

func TestClient(t *testing.T) {
	c, ctx := customhostnames.NewClient(cftest.Demo().Session()), t.Context()
	p, err := c.List(ctx, cftest.ZoneID, "", 1)
	if err != nil || len(p.Hostnames) != 5 || p.Total != 5 || p.More {
		t.Fatalf("List = %+v, %v", p, err)
	}
	tea := p.Hostnames[0]
	if tea.Status != customhostnames.StatusPending || tea.Ownership.Type != "TXT" || tea.Ownership.Value == "" || tea.Page.URL == "" || len(tea.Certificate.Records) != 1 || len(tea.Certificate.Delegation) != 1 || tea.Ready() {
		t.Errorf("one that waits is %+v", tea)
	}
	if books := named(t, c, "harborbooks"); !books.Ready() || books.Certificate.MinTLS != "1.2" || books.Certificate.Expires.IsZero() {
		t.Errorf("one that is done is %+v", books)
	}
	made, err := c.Create(ctx, cftest.ZoneID, customhostnames.Add{Name: "new.brand.example", Origin: "docs.example.com", Method: customhostnames.ByTXT, MinTLS: "1.3"})
	if err != nil || made.ID == "" || made.Origin != "docs.example.com" || made.Certificate.MinTLS != "1.3" || len(made.Certificate.Records) != 0 {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if made, err = c.Get(ctx, cftest.ZoneID, made.ID); err != nil || len(made.Certificate.Records) != 1 {
		t.Fatalf("Get = %+v, %v", made, err)
	}
	made, err = c.Update(ctx, cftest.ZoneID, made.ID, func(h *customhostnames.Hostname) error {
		h.Origin, h.Certificate.Method, h.Certificate.MinTLS = "", customhostnames.ByHTTP, ""
		return nil
	})
	if err != nil || made.Origin != "" || made.Certificate.MinTLS != "" || len(made.Certificate.Pages) != 1 {
		t.Fatalf("Update = %+v, %v", made, err)
	}
	for range 2 {
		if err := c.Delete(ctx, cftest.ZoneID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	for add, want := range map[customhostnames.Add]string{
		{Name: "shop.example.com", Method: "http"}:                                        "prohibited",
		{Name: "shop.harborbooks.example", Method: "http"}:                                "Duplicate",
		{Name: "a.brand.example", Origin: "nowhere.example.com", Method: "http"}:          "does not exist on Cloudflare as a DNS record",
		{Name: strings.Repeat("a", 80) + ".brand.example", Method: "carrier-pigeon-post"}: "validation method",
	} {
		if _, err := c.Create(ctx, cftest.ZoneID, add); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Create %+v = %v, want %s", add, err, want)
		}
	}
	if q, err := c.Quota(ctx, cftest.ZoneID); err != nil || q.Allocated != 100 || q.Used != 5 {
		t.Errorf("Quota = %+v, %v", q, err)
	}
}

// TestFallback sets and removes the fallback origin, whose absence is no error.
func TestFallback(t *testing.T) {
	s := cftest.Demo()
	c, ctx := customhostnames.NewClient(s.Session()), t.Context()
	if f, err := c.Fallback(ctx, cftest.ZoneID); err != nil || f.Origin != "www.example.com" || f.Status != customhostnames.StatusActive {
		t.Fatalf("Fallback = %+v, %v", f, err)
	}
	if f, err := c.SetFallback(ctx, cftest.ZoneID, "docs.example.com"); err != nil || f.Origin != "docs.example.com" {
		t.Fatalf("SetFallback = %+v, %v", f, err)
	}
	for range 2 {
		if err := c.DeleteFallback(ctx, cftest.ZoneID); err != nil {
			t.Fatal(err)
		}
	}
	if f, err := c.Fallback(ctx, cftest.ZoneID); err != nil || f.Origin != "" {
		t.Errorf("without one Fallback = %+v, %v", f, err)
	}
	s.Handle("GET /zones/{zone}/custom_hostnames/fallback_origin", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if f, err := c.Fallback(ctx, cftest.ZoneID); err != nil || f.Origin != "" {
		t.Errorf("null is %+v, %v", f, err)
	}
	s.Handle("GET /zones/{zone}/custom_hostnames/fallback_origin", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	if _, err := c.Fallback(ctx, cftest.ZoneID); session.KindOf(err) != session.KindForbidden {
		t.Errorf("refused, Fallback = %v", err)
	}
}

// TestKept sends the certificate's settings that Hostname does not hold with a change, since Cloudflare replaces them as one, and takes answers with parts missing.
func TestKept(t *testing.T) {
	s := cftest.New()
	now := `{"id":"x","hostname":"a.example","status":"moved","ssl":{"method":"http","type":"dv","wildcard":false,"bundle_method":"force","certificate_authority":"google","settings":{"min_tls_version":"1.0","http2":"on","ciphers":["A"]}}}`
	s.Handle("GET /zones/{zone}/custom_hostnames/{hostname}", func(*cftest.Request) cftest.Response { return cftest.Result(json.RawMessage(now)) })
	var body string
	s.Handle("PATCH /zones/{zone}/custom_hostnames/{hostname}", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Result(nil)
	})
	c, ctx := customhostnames.NewClient(s.Session()), t.Context()
	update := func(change func(h *customhostnames.Hostname)) {
		t.Helper()
		body = ""
		if _, err := c.Update(ctx, "z", "x", func(h *customhostnames.Hostname) error { change(h); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	update(func(h *customhostnames.Hostname) { h.Certificate.MinTLS = "1.2" })
	if want := `{"ssl":{"bundle_method":"force","method":"http","settings":{"ciphers":["A"],"http2":"on","min_tls_version":"1.2"},"type":"dv","wildcard":false}}`; body != want {
		t.Errorf("sent %s, want %s", body, want)
	}
	if update(func(h *customhostnames.Hostname) { h.Origin = "b.example" }); body != `{"custom_origin_server":"b.example"}` {
		t.Errorf("sent %s for another origin", body)
	}
	if update(func(*customhostnames.Hostname) {}); body != "" {
		t.Errorf("sent %s for no change", body)
	}
	if _, err := c.Refresh(ctx, "z", "x"); err != nil || !strings.Contains(body, `"method":"http"`) || !strings.Contains(body, `"ciphers":["A"]`) {
		t.Errorf("Refresh sent %s, %v", body, err)
	}
	stop := errors.New("stop")
	if _, err := c.Update(ctx, "z", "x", func(*customhostnames.Hostname) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("Update = %v", err)
	}
	now = `{"id":"x","hostname":"` + strings.Repeat("a", 60) + `.example","ssl":{"method":"http","type":"dv","custom_csr_id":"7b16","settings":{}}}`
	if _, err := c.Refresh(ctx, "z", "x"); err != nil || body != `{"ssl":{"cloudflare_branding":true,"custom_csr_id":"7b16","method":"http","type":"dv"}}` {
		t.Errorf("for a long name Refresh sent %s, %v", body, err)
	}
	// A method has Cloudflare issue a certificate in the place of the uploaded one.
	for _, own := range []string{`"custom_certificate":"-----BEGIN CERTIFICATE-----"`, `"custom_cert_bundle":[{"custom_certificate":"-----BEGIN CERTIFICATE-----"}]`} {
		now = `{"id":"x","hostname":"a.example","ssl":{"method":"http","type":"dv",` + own + `,"settings":{}}}`
		if _, err := c.Refresh(ctx, "z", "x"); err != nil || body != "{}" {
			t.Errorf("with an uploaded certificate Refresh sent %s, %v", body, err)
		}
		body = ""
		if _, err := c.Update(ctx, "z", "x", func(h *customhostnames.Hostname) error { h.Certificate.MinTLS = "1.2"; return nil }); err == nil || body != "" {
			t.Errorf("Update sent %s in the place of an uploaded certificate, %v", body, err)
		}
		if update(func(h *customhostnames.Hostname) { h.Origin = "b.example" }); body != `{"custom_origin_server":"b.example"}` {
			t.Errorf("sent %s for another origin", body)
		}
	}
	now = `{"id":"x","hostname":"a.example","created_at":"","ssl":null,"verification_errors":null,"ownership_verification":null}`
	if h, err := c.Get(ctx, "z", "x"); err != nil || h.Certificate.Method != "" {
		t.Errorf("Get = %+v, %v", h, err)
	}
	if _, err := c.Refresh(ctx, "z", "x"); err != nil || body != "{}" {
		t.Errorf("Refresh without a certificate sent %s, %v", body, err)
	}
	s.Handle("GET /zones/{zone}/custom_hostnames", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if p, err := c.List(ctx, "z", "", 1); err != nil || len(p.Hostnames) != 0 || p.More {
		t.Errorf("null is %+v, %v", p, err)
	}
}

// TestAdd adds a hostname, which opens with the records its owner adds as soon as Cloudflare has them.
func TestAdd(t *testing.T) {
	s := cftest.Demo()
	app := show(t, s, 900)
	app.WaitFor("text:shop.harborbooks.example", wait)
	app.WaitFor("text:5 of 100", wait)
	app.Press("id:add")
	app.WaitFor("id:hostname-form", wait)
	if app.Enabled("id:hostname-form-submit") {
		t.Fatal("a hostname without a name can be added")
	}
	app.Type("id:hostname-name", "shop.example.com")
	app.WaitFor("text:/outside this website/", wait)
	app.Clear("id:hostname-name")
	app.Type("id:hostname-name", "https://Shop.Brand.example/")
	app.Press("id:hostname-method")
	app.Press("role:option TXT record")
	app.Type("id:hostname-origin", "nowhere.example.com")
	app.Press("id:hostname-form-submit")
	app.WaitFor("text:/does not exist on Cloudflare as a DNS record/", wait)
	app.Clear("id:hostname-origin")
	app.Press("id:hostname-form-submit")
	app.WaitFor("id:hostname-page", wait)
	app.WaitFor("text:_acme-challenge.shop.brand.example >> nth=0", 10*time.Second)
	app.WaitFor("text:_cf-custom-hostname.shop.brand.example", wait)
	app.WaitFor("id:point >> text:www.example.com", wait)
	app.Press("id:ownership >> label:Copy TXT name")
	if app.Clipboard != "_cf-custom-hostname.shop.brand.example" {
		t.Errorf("copied %q", app.Clipboard)
	}
	h := named(t, customhostnames.NewClient(s.Session()), "shop.brand.example")
	if h.Certificate.Method != customhostnames.ByTXT || h.Origin != "" || h.Certificate.MinTLS != "" {
		t.Errorf("made %+v", h)
	}
}

// TestChange checks a hostname again, changes it, and deletes it after its name is typed.
func TestChange(t *testing.T) {
	s := cftest.Demo()
	c := customhostnames.NewClient(s.Session())
	app := show(t, s, 900)
	app.WaitFor("text:Moved away", wait)
	app.Press("text:booking.oldtown.example")
	app.WaitFor("text:custom hostname does not CNAME to this zone.", wait)
	app.Press("id:check")
	app.WaitForGone("id:hostname-problem", wait)
	if h := named(t, c, "booking.oldtown"); h.Status != customhostnames.StatusPending {
		t.Errorf("checked again it is %s", h.Status)
	}
	app.Press("id:edit")
	app.WaitFor("id:hostname-form", wait)
	if app.Exists("id:hostname-name") || app.Enabled("id:hostname-form-submit") {
		t.Fatal("the name can change, or nothing can be saved")
	}
	app.Press("id:hostname-tls")
	app.Press("role:option TLS 1.3")
	app.Press("id:hostname-form-submit")
	app.WaitForGone("id:hostname-form", wait)
	app.WaitFor("id:settings >> text:TLS 1.3", wait)
	if h := named(t, c, "booking.oldtown"); h.Certificate.MinTLS != "1.3" {
		t.Errorf("saved %+v", h)
	}
	// A change made elsewhere is not written over.
	id := named(t, c, "booking.oldtown").ID
	if _, err := c.Update(t.Context(), cftest.ZoneID, id, func(h *customhostnames.Hostname) error { h.Origin = "docs.example.com"; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("id:edit")
	app.WaitFor("id:hostname-form", wait)
	app.Press("id:hostname-tls")
	app.Press("role:option TLS 1.2")
	app.Press("id:hostname-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	app.Press("id:hostname-form-cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:hostname-form", wait)
	app.Press("id:more")
	app.Press("id:delete")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "booking.oldtown.example")
	app.Press("id:confirm-action")
	app.WaitForGone("id:hostname-page", wait)
	app.WaitForGone("text:booking.oldtown.example", wait)
}

// TestUploaded has nothing to change in a certificate that was uploaded, and still changes the origin.
func TestUploaded(t *testing.T) {
	s := cftest.Demo()
	host := map[string]any{"id": "x", "hostname": "own.brand.example", "status": "active", "ssl": map[string]any{"status": "active", "method": "http", "type": "dv", "custom_certificate": "-----BEGIN CERTIFICATE-----"}}
	s.Handle("GET /zones/{zone}/custom_hostnames", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []map[string]any{host}) })
	s.Handle("GET /zones/{zone}/custom_hostnames/{hostname}", func(*cftest.Request) cftest.Response { return cftest.Result(host) })
	app := show(t, s, 900)
	app.WaitFor("text:own.brand.example", wait)
	app.Press("text:own.brand.example")
	app.WaitFor("id:settings", wait)
	if app.Exists("id:settings >> text:Certificate validation") {
		t.Error("an uploaded certificate is validated")
	}
	app.Press("id:edit")
	app.WaitFor("id:hostname-origin", wait)
	if app.Exists("id:hostname-method") || app.Exists("id:hostname-tls") {
		t.Error("the form would replace the certificate")
	}
}

// TestFallbackView changes the fallback origin, and removes it after a question.
func TestFallbackView(t *testing.T) {
	s := cftest.Demo()
	app := show(t, s, 900)
	app.WaitFor("id:fallback >> text:www.example.com", wait)
	app.Press("id:fallback")
	app.WaitFor("id:fallback-form", wait)
	app.Clear("id:fallback-origin")
	app.Type("id:fallback-origin", "192.0.2.1")
	if app.Enabled("id:fallback-form-submit") {
		t.Error("an address passes for the name of a record")
	}
	app.Clear("id:fallback-origin")
	app.Type("id:fallback-origin", "docs.example.com")
	app.Press("id:fallback-form-submit")
	app.WaitFor("id:fallback >> text:docs.example.com", wait)
	app.Press("id:fallback")
	app.WaitFor("id:fallback-remove", wait)
	app.Press("id:fallback-remove")
	app.WaitFor("text:Remove the fallback origin?", wait)
	app.Press("id:confirm-action")
	app.WaitFor("text:Not set", wait)
}

// TestPages loads the rest of a long list as it is scrolled, and has Cloudflare search it.
func TestPages(t *testing.T) {
	s := cftest.Demo()
	all := make([]map[string]any, 120)
	for i := range all {
		all[i] = map[string]any{"id": fmt.Sprint("h", i), "hostname": fmt.Sprintf("shop-%03d.brand.example", i), "status": "active", "ssl": map[string]any{"status": "active"}}
	}
	s.Handle("GET /zones/{zone}/custom_hostnames", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, slices.DeleteFunc(slices.Clone(all), func(h map[string]any) bool {
			return !strings.Contains(h["hostname"].(string), r.URL.Query().Get("hostname.contain"))
		}))
	})
	c := customhostnames.NewClient(s.Session())
	if p, err := c.List(t.Context(), cftest.ZoneID, "", 3); err != nil || len(p.Hostnames) != 20 || p.More || p.Total != 120 {
		t.Fatalf("the last page is %+v, %v", p, err)
	}
	app := show(t, s, 900)
	app.WaitFor("text:shop-000.brand.example", wait)
	app.WaitUntil(wait, func() bool {
		patient.ScrollOn(app, "id:hostname", 5000)
		return app.Exists("text:shop-119.brand.example")
	})
	app.Type("id:search", "SHOP-07")
	app.WaitFor("text:shop-079.brand.example", wait)
	app.WaitForGone("text:shop-119.brand.example", wait)
	app.Type("id:search", "zzz")
	app.WaitFor("id:no-match", wait)
}

// TestOff leads to the dashboard where Cloudflare for SaaS is not on, and shows a failure as one.
func TestOff(t *testing.T) {
	s := cftest.Demo()
	app := showZone(t, s, free, "acme-shop.example", 900)
	app.WaitFor("id:not-on", wait)
	if app.Exists("id:add") {
		t.Error("a hostname can be added where none can be")
	}
	if app.Exists("id:search") {
		t.Error("there is a search over nothing")
	}
	app.Press("id:open-dashboard")
	if len(app.OpenedURLs) != 1 || !strings.HasSuffix(app.OpenedURLs[0], "/acme-shop.example/ssl-tls/custom-hostnames") {
		t.Errorf("opened %v", app.OpenedURLs)
	}
	s.Handle("GET /zones/{zone}/custom_hostnames", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = show(t, s, 900)
	app.WaitFor("text:/lacks the permission/", wait)
}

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

// TestPhone has the list, a hostname and the dialogs within a phone's width, in both languages, every control with a name.
func TestPhone(t *testing.T) {
	for _, locale := range []string{"en-US", "zh-CN"} {
		app := show(t, cftest.Demo(), 360, nsgotest.Size(360, 1600), nsgotest.Locale(locale))
		app.WaitFor("text:store.northwind-tea.example", wait)
		app.WaitFor("id:quota", wait)
		fits(t, app, "id:customhostnames", 360)
		app.Press("id:add")
		app.WaitFor("id:hostname-form", wait)
		app.Advance(time.Second)
		fits(t, app, "id:hostname-form", 360)
		for _, id := range []string{"hostname-name", "hostname-method", "hostname-tls", "hostname-origin"} {
			if app.Find("id:"+id).Props.Label == "" {
				t.Errorf("%s: %s has no name", locale, id)
			}
		}
		app.Press("id:hostname-form-cancel")
		app.WaitForGone("id:hostname-form", wait)
		app.WaitUntil(wait, func() bool { return app.Enabled("id:fallback") })
		app.Press("id:fallback")
		app.WaitFor("id:fallback-form", wait)
		app.Advance(time.Second)
		fits(t, app, "id:fallback-form", 360)
		app.Press("id:fallback-form-cancel")
		app.WaitForGone("id:fallback-form", wait)
		app.Press("text:store.northwind-tea.example")
		app.WaitFor("id:certificate-records", wait)
		app.Advance(time.Second)
		fits(t, app, "id:hostname-page", 360)
	}
}

func TestLook(t *testing.T) {
	for width, name := range map[core.Points]string{940: "", 390: "phone-"} {
		t.Run(name+"hostnames", func(t *testing.T) {
			look := func(zone, domain string, dark bool) *nsgotest.App {
				return nsgotest.Start(t, func(cx *core.Scope) core.Node {
					if dark {
						cx.SetAppearance(core.AppearanceDark)
					}
					return customhostnames.View{Session: cftest.Demo().Session(), AccountID: cftest.AccountID, ZoneID: zone, ZoneName: domain}
				}, nsgotest.Size(width, 980), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
			}
			app := look(cftest.ZoneID, "example.com", false)
			app.WaitFor("text:store.northwind-tea.example", wait)
			app.WaitFor("id:quota", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "list")
			app.Press("id:add")
			app.Type("id:hostname-name", "shop.brand.example")
			app.Advance(time.Second)
			app.Screenshot(name + "add")
			app.Press("id:hostname-form-cancel")
			app.WaitFor("id:confirm-action", wait)
			app.Press("id:confirm-action")
			app.WaitForGone("id:hostname-form", wait)
			app.Press("id:fallback")
			app.WaitFor("id:fallback-form", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "fallback")
			app.Press("id:fallback-form-cancel")
			app.WaitForGone("id:fallback-form", wait)
			app.Press("text:store.northwind-tea.example")
			app.WaitFor("id:certificate-records", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "hostname")
			app = look(cftest.ZoneID, "example.com", true)
			app.WaitFor("text:booking.oldtown.example", wait)
			app.Press("text:booking.oldtown.example")
			app.WaitFor("id:hostname-problem", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "moved-dark")
			app = look(free, "acme-shop.example", false)
			app.WaitFor("id:not-on", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "off")
		})
	}
}
