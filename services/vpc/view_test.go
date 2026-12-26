package vpc_test

import (
	"net/http"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vpc"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait = 5 * time.Second
	row  = "id:service-" + cftest.VPCServiceID
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return vpc.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

func open(t *testing.T, s *session.Session, row string) *nsgotest.App {
	t.Helper()
	app := start(t, s, 900, "en-US", false)
	app.WaitFor(row, wait)
	app.Press(row)
	app.WaitFor("id:service-page", wait)
	return app
}

// choose picks an option of a select once it is there.
func choose(app *nsgotest.App, field, option string) {
	app.WaitUntil(wait, func() bool { return app.Enabled(field) })
	app.Press(field)
	app.WaitFor(option, wait)
	app.Press(option)
	app.WaitUntil(wait, func() bool { return !app.Exists("role:option") })
}

func retype(app *nsgotest.App, field, text string) {
	app.Clear(field)
	app.Type(field, text)
}

func TestServices(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(row+" >> text:office-gateway", wait)
	for _, want := range []string{"text:orders.db.internal:5432", "text:PostgreSQL", "text:10.0.4.20:8443"} {
		if !app.Exists(want) {
			t.Errorf("%s is missing", want)
		}
	}
	app.Type("id:search", "wiki")
	app.WaitForGone(row, wait)
	app.Type("id:search", "zzz")
	app.WaitFor("id:no-match", wait)
}

// TestDetail names the tunnel and the certificate instead of their IDs, and an address of its own that needs no DNS.
func TestDetail(t *testing.T) {
	app := open(t, cftest.Demo().Session(), row)
	for _, want := range []string{"text:office-gateway", "text:10.0.0.53", "text:acme-database-ca", "text:5432", "text:Verify fully"} {
		app.WaitFor("id:service-page >> "+want, wait)
	}
	app.Press("id:service-page >> label:Back")
	app.WaitForGone("id:service-page", wait)
	app.Press("text:wiki")
	app.WaitFor("text:80, 443", wait)
	if app.Exists("id:service-page >> text:DNS servers") {
		t.Error("an address has DNS servers")
	}
}

func TestCreateDatabase(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor("id:add", wait)
	app.Press("id:add")
	app.WaitFor("id:service-form", wait)
	app.Type("id:service-name", "reports")
	choose(app, "id:service-tunnel", "text:home-lab")
	app.Type("id:service-host", "reports.internal, 10.0.0.5")
	app.WaitFor("text:A hostname, or an IPv4 and an IPv6 address", wait)
	if app.Exists("id:service-resolvers") {
		t.Error("what is no hostname has DNS servers")
	}
	retype(app, "id:service-host", "reports.internal")
	app.WaitFor("id:service-resolvers", wait)
	// What is typed and not entered counts.
	app.Type("id:service-resolvers", "10.0.0.53")
	app.WaitFor("text:/^Without a port/", wait)
	app.Type("id:service-https", "8443")
	app.WaitFor("text:Only HTTPS is allowed.", wait)
	app.Press("id:kind-tcp")
	app.WaitFor("id:service-port", wait)
	if app.Enabled("id:service-form-submit") {
		t.Error("a TCP service needs no port")
	}
	app.Type("id:service-port", "70000")
	app.WaitFor("text:1 to 65535", wait)
	retype(app, "id:service-port", "5432")
	choose(app, "id:service-protocol", "id:protocol-postgresql")
	choose(app, "id:service-ca", "text:acme-database-ca")
	app.Press("id:service-form-submit")
	for _, want := range []string{"text:/^reports$/", "text:PostgreSQL", "text:home-lab", "text:10.0.0.53", "text:acme-database-ca"} {
		app.WaitFor("id:service-page >> "+want, wait)
	}
	if app.Exists("id:service-page >> text:8443") {
		t.Error("the port of the other type was kept")
	}
}

func TestEdit(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := open(t, s.Session(), row)
	app.WaitFor("id:service-page >> text:acme-database-ca", wait)
	app.Press("id:edit")
	app.WaitFor("id:service-form", wait)
	if app.Enabled("id:service-form-submit") || app.Exists("id:service-kind") {
		t.Error("an unchanged service can be saved, or its type changed")
	}
	choose(app, "id:service-mode", "id:mode-disabled")
	app.WaitForGone("id:service-ca", wait)
	retype(app, "id:service-host", "10.0.0.9")
	no := s.Fail(faulty.Writes, faulty.Refused(http.StatusBadRequest, 1001, "Invalid host"))
	app.Press("id:service-form-submit")
	app.WaitFor("id:service-form-error", wait)
	no.Stop()
	app.Press("id:service-form-submit")
	app.WaitForGone("id:service-form", wait)
	app.WaitFor("id:verification >> text:Do not verify", wait)
	app.WaitFor("id:service-page >> text:10.0.0.9", wait)
	if app.Exists("id:service-page >> text:10.0.0.53") || app.Exists("id:service-page >> text:acme-database-ca") {
		t.Error("what the new settings have no use for is still there")
	}
}

// TestEditElsewhere refuses to undo a change made meanwhile, and keeps one of something else.
func TestEditElsewhere(t *testing.T) {
	s := cftest.Demo()
	c := vpc.NewClient(s.Session())
	app := open(t, s.Session(), row)
	elsewhere := func(change func(*vpc.Service)) {
		t.Helper()
		if _, err := c.Update(t.Context(), cftest.AccountID, cftest.VPCServiceID, func(s *vpc.Service) error { change(s); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	app.Press("id:edit")
	app.WaitFor("id:service-form", wait)
	elsewhere(func(s *vpc.Service) { s.TCPPort = 6432 })
	retype(app, "id:service-name", "orders")
	app.Press("id:service-form-submit")
	app.WaitForGone("id:service-form", wait)
	app.WaitFor("id:service-page >> text:6432", wait)
	app.Press("id:edit")
	app.WaitFor("id:service-form", wait)
	elsewhere(func(s *vpc.Service) { s.Name = "orders-2" })
	retype(app, "id:service-name", "orders-3")
	app.Press("id:service-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
}

// TestEditLost shows what became of a change whose answer never came.
func TestEditLost(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(row, wait)
	app.Press(row)
	app.WaitFor("id:edit", wait)
	app.Press("id:edit")
	retype(app, "id:service-port", "6433")
	lost := s.Fail(faulty.Writes, faulty.Lost)
	app.Press("id:service-form-submit")
	app.WaitFor("text:/It may have been done all the same/", wait)
	lost.Stop()
	app.Press("id:service-form-cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:service-page >> text:6433", wait)
}

func TestDeleteService(t *testing.T) {
	app := open(t, cftest.Demo().Session(), row)
	app.Press("id:more")
	app.WaitFor("id:delete", wait)
	app.Press("id:delete")
	app.WaitFor("text:/Hyperdrive configurations that use this service/", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:service-page", wait)
	app.WaitForGone(row, wait)
}

// TestFailure shows the services without the names of their tunnels where the token may not read those, and takes IDs in the form.
func TestFailure(t *testing.T) {
	s := faulty.New(cftest.Demo())
	refused := faulty.Refused(http.StatusForbidden, 10000, "Authentication error")
	s.Fail(faulty.At(http.MethodGet, "/cfd_tunnel"), refused)
	s.Fail(faulty.At(http.MethodGet, "/mtls_certificates"), refused)
	list := s.Fail(faulty.At(http.MethodGet, "/directory/services"), refused)
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:/lacks the permission/", wait)
	list.Stop()
	app.Press("id:retry")
	app.WaitFor(row+" >> text:"+cftest.TunnelID, wait)
	app.Press("id:add")
	app.WaitFor("id:service-tunnel-id", wait)
	app.Type("id:service-name", "nas")
	app.Type("id:service-tunnel-id", cftest.TunnelID)
	app.Type("id:service-host", "nas")
	app.Type("id:service-client-id", "7b0c1f5e-93a4-4f0b-a1a5-0d5f3a4a6c11")
	app.Press("id:service-form-submit")
	app.WaitFor("id:service-page >> text:7b0c1f5e-93a4-4f0b-a1a5-0d5f3a4a6c11", wait)
}

// TestPhone keeps every control of the pages and the dialog within 360 points, each with a name.
func TestPhone(t *testing.T) {
	const width = 360
	app := start(t, cftest.Demo().Session(), width, "zh-Hans", false)
	within := func(where string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			app.WaitFor(id, wait)
			if f := app.Find(id).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > width {
				t.Errorf("%s: %s reaches from %v to %v", where, id, f.Origin.X, f.Origin.X+f.Size.Width)
			}
		}
	}
	app.WaitFor(row, wait)
	within("list", "id:search", "id:menu", "label:创建服务", row+" >> text:PostgreSQL")
	app.Press(row)
	within("service", "label:编辑", "label:更多", "label:复制 隧道")
	app.Press("id:edit")
	within("form", "label:名称", "label:隧道", "label:主机", "label:DNS 服务器", "id:service-port", "id:service-protocol", "label:TLS 证书", "id:service-ca", "id:service-client", "id:service-form-submit")
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
		dark   bool
	}{"": {900, "en-US", false}, "phone-": {360, "en-US", false}, "dark-": {900, "en-US", true}, "zh-": {900, "zh-Hans", false}, "zh-phone-": {360, "zh-Hans", false}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo().Session(), look.width, look.locale, look.dark)
			shoot := func(picture string) {
				app.Advance(time.Second)
				app.Screenshot(name + picture)
			}
			app.WaitFor(row, wait)
			shoot("services")
			app.Press("id:add")
			app.WaitFor("id:service-form", wait)
			shoot("create-http")
			app.Press("id:service-form-cancel")
			app.WaitForGone("id:service-form", wait)
			app.Press(row)
			app.WaitFor("id:service-page >> text:acme-database-ca", wait)
			shoot("service")
			app.Press("id:edit")
			app.WaitFor("id:service-form", wait)
			shoot("edit-tcp")
		})
	}
}
