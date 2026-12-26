package hyperdrive_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

const wait = 5 * time.Second

// same compares JSON whatever the order of its keys; no body is the empty string.
func same(t *testing.T, got, want string) {
	t.Helper()
	var a, b any
	_ = json.Unmarshal([]byte(got), &a)
	_ = json.Unmarshal([]byte(want), &b)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("the request is\n%s\nnot\n%s", got, want)
	}
}

// start shows the account's configurations in a window of width points. The app it stands for speaks English and Chinese.
func start(t *testing.T, s *cftest.Server, width core.Points, change ...func(*core.Environment)) *nsgotest.App {
	t.Helper()
	return show(t, s.Session(), width, change...)
}

// show is start with a session of the test's own.
func show(t *testing.T, s *session.Session, width core.Points, change ...func(*core.Environment)) *nsgotest.App {
	t.Helper()
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	t.Cleanup(func() { i18n.SetApp(nil) })
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}
	for _, f := range change {
		f(&env)
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node { return hyperdrive.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(env))
}

// open shows the page of the demo's configuration called name.
func open(t *testing.T, app *nsgotest.App, name string) {
	t.Helper()
	app.WaitFor("text:"+name, wait)
	app.Press("text:" + name)
	app.WaitFor("id:config-page", wait)
	app.WaitFor("id:limit", wait)
}

// edit opens the form of the configuration that shows.
func edit(t *testing.T, app *nsgotest.App) {
	t.Helper()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:edit") })
	app.Press("id:edit")
	app.WaitFor("id:form-name", wait)
}

func retype(app *nsgotest.App, field, text string) {
	app.Clear(field)
	app.Type(field, text)
}

// watch has answer answer pattern, and returns what waits for the body of the next request to it.
func watch(s *cftest.Server, pattern string, answer func(r *cftest.Request) cftest.Response) func() string {
	bodies := make(chan string, 8)
	s.Handle(pattern, func(r *cftest.Request) cftest.Response {
		bodies <- string(r.Body)
		return answer(r)
	})
	return func() string {
		select {
		case b := <-bodies:
			return b
		case <-time.After(wait):
			return "nothing was sent"
		}
	}
}

func TestListAndFilter(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:orders.db.example.com:5432", wait)
	app.WaitFor("text:MySQL", wait)
	app.Type("id:search", "mysql")
	app.WaitForGone("text:acme-orders", wait)
	app.WaitFor("text:warehouse-tunnel.example.com", wait)
	app.Type("id:search", "zzz")
	app.WaitFor("id:no-match", wait)
}

// TestCreate fills the form from a connection string, hides it, and shows the new configuration with its binding.
func TestCreate(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:acme-orders", wait)
	app.Press("id:add")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", "acme-new")
	if app.Enabled("id:form-save") {
		t.Fatal("a configuration without a database can be created")
	}
	app.Type("id:form-url", "postgres://worker")
	app.WaitFor("id:form-url-problem", wait)
	retype(app, "id:form-url", "mysql://worker:p%40ss@new.db.example.com:3307/app")
	app.WaitForGone("id:form-url-problem", wait)
	for field, want := range map[string]string{"host": "new.db.example.com", "port": "3307", "database": "app", "user": "worker"} {
		if got := app.Find("id:form-" + field).Text; got != want {
			t.Errorf("the %s is %q", field, got)
		}
	}
	for _, field := range []string{"id:form-url", "id:form-password"} {
		if !app.Find(field).Input.Masked {
			t.Errorf("%s shows what it holds", field)
		}
	}
	app.Press("id:form-save")
	app.WaitFor("id:config-page", wait)
	app.WaitFor("text:new.db.example.com:3307", wait)
	c := find(t, hyperdrive.NewClient(s.Session()), "acme-new")
	if c.Kind != hyperdrive.MySQL || c.User != "worker" || c.Database != "app" {
		t.Fatalf("the configuration is %+v", c)
	}
	app.Press("id:binding >> label:Copy Wrangler binding")
	app.WaitUntil(wait, func() bool { return app.Clipboard == c.WranglerJSON() })
	app.Press("text:TOML")
	app.Press("id:binding >> label:Copy Wrangler binding")
	app.WaitUntil(wait, func() bool { return app.Clipboard == c.WranglerTOML() })
	app.Press("label:Back")
	app.WaitFor("text:acme-orders", wait)
	app.WaitFor("text:acme-new", wait)
}

// TestCreateBehindAccess asks for the tunnel and its token in place of a port, and sends what the rest of the form says.
func TestCreateBehindAccess(t *testing.T) {
	s := cftest.Demo()
	made := func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "c0ffee", "name": "tunnelled", "origin": map[string]any{"scheme": "mysql", "host": "t.example.com", "access_client_id": "id.access"}, "caching": map[string]any{"disabled": true}})
	}
	s.Handle("GET "+one, made)
	body := watch(s, "POST "+configs, made)
	app := start(t, s, 900)
	app.WaitFor("text:acme-orders", wait)
	app.Press("id:add")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", "tunnelled")
	app.Press("text:MySQL")
	app.WaitUntil(wait, func() bool { return app.Find("id:form-port").Text == "3306" })
	app.Press("id:reach-access")
	app.WaitForGone("id:form-port", wait)
	app.Type("id:form-host", "t.example.com")
	app.Type("id:form-access-id", "id.access")
	app.Type("id:form-database", "app")
	app.Type("id:form-user", "worker")
	app.Type("id:form-password", "s3cret")
	if app.Enabled("id:form-save") {
		t.Fatal("an origin behind Access can be created without its secret")
	}
	app.Type("id:form-access-secret", "s4cret")
	app.Press("id:form-cached")
	app.Type("id:form-limit", "4")
	app.WaitFor("id:form-limit-problem", wait)
	if app.Enabled("id:form-save") {
		t.Fatal("4 connections can be asked for")
	}
	app.Type("id:form-limit", "0")
	app.Press("id:form-mode")
	app.WaitFor("id:mode-verify-full", wait)
	app.Press("id:mode-verify-full")
	if app.Enabled("id:form-save") {
		t.Fatal("a certificate can be verified without an authority")
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-ca") })
	app.Press("id:form-ca")
	app.WaitFor("text:acme-database-ca", wait)
	app.Press("text:acme-database-ca")
	app.Press("id:form-save")
	same(t, body(), `{"name":"tunnelled","caching":{"disabled":true},"origin_connection_limit":40,"mtls":{"ca_certificate_id":"`+caID+`","sslmode":"VERIFY_IDENTITY"},
		"origin":{"scheme":"mysql","host":"t.example.com","access_client_id":"id.access","access_client_secret":"s4cret","database":"app","user":"worker","password":"s3cret"}}`)
	app.WaitFor("text:Tunnel with Access", wait)
}

// TestCreateBehindService chooses a Workers VPC service that takes TCP, which has its own TLS.
func TestCreateBehindService(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:acme-orders", wait)
	app.Press("id:add")
	app.WaitFor("id:form-mode", wait)
	app.Type("id:form-name", "private")
	app.Press("id:reach-vpc")
	app.WaitForGone("id:form-mode", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:form-service") })
	app.Press("id:form-service")
	app.WaitFor("id:service-"+cftest.VPCServiceID, wait)
	if app.Exists("text:wiki") {
		t.Error("an HTTP service is offered to a database")
	}
	app.Press("id:service-" + cftest.VPCServiceID)
	app.Type("id:form-database", "app")
	app.Type("id:form-user", "worker")
	app.Type("id:form-password", "s3cret")
	app.Press("id:form-save")
	app.WaitFor("id:config-page", wait)
	app.WaitFor("text:"+cftest.VPCServiceID, wait)
	if app.Exists("id:tls-mode") {
		t.Fatal("a service's TLS shows as the configuration's")
	}
}

// TestServiceTyped takes a service's ID where the token may not list the services.
func TestServiceTyped(t *testing.T) {
	s := faulty.New(cftest.Demo())
	s.Fail(faulty.At(http.MethodGet, "/directory/services"), faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	app := show(t, s.Session(), 360)
	app.WaitFor("text:acme-orders", wait)
	app.Press("id:add")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", "private")
	app.Press("id:reach-vpc")
	app.WaitFor("id:form-service-id", wait)
	app.Type("id:form-service-id", "0198-vpc")
	app.Type("id:form-database", "app")
	app.Type("id:form-user", "worker")
	app.Type("id:form-password", "s3cret")
	app.Press("id:form-save")
	app.WaitFor("id:config-page", wait)
	app.WaitFor("text:0198-vpc", wait)
}

// TestUnreachable keeps the form with Cloudflare's reason while the database cannot be reached, and creates it once it can.
func TestUnreachable(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	app.WaitFor("text:acme-orders", wait)
	app.Press("id:add")
	app.WaitFor("id:form-name", wait)
	app.Type("id:form-name", "acme-new")
	app.Type("id:form-url", "postgres://worker:s3cret@down.example.net/app")
	app.Press("id:form-save")
	app.WaitFor("id:form-error", wait)
	if got := app.Find("id:form-error-text").Text; !strings.Contains(got, "Connection refused.") || strings.Contains(got, "s3cret") {
		t.Fatalf("the form says %q", got)
	}
	retype(app, "id:form-host", "up.example.net")
	app.WaitForGone("id:form-error", wait)
	retype(app, "id:form-password", "wrong")
	app.Press("id:form-save")
	app.WaitFor("text:/Invalid database credentials/", wait)
	retype(app, "id:form-password", "s3cret")
	app.Press("id:form-save")
	app.WaitFor("id:config-page", wait)
	app.WaitFor("text:up.example.net:5432", wait)
}

// TestEditKeepsPassword changes the caching, and sends neither a password nor anything else.
func TestEditKeepsPassword(t *testing.T) {
	s := cftest.Demo()
	id := find(t, hyperdrive.NewClient(s.Session()), "acme-orders").ID
	now := map[string]any{"id": id, "name": "acme-orders", "origin": map[string]any{"scheme": "postgres", "host": "orders.db.example.com", "port": 5432, "database": "orders", "user": "hyperdrive"}, "caching": map[string]any{"disabled": false}}
	body := watch(s, "PATCH "+one, func(*cftest.Request) cftest.Response {
		now["caching"] = map[string]any{"disabled": false, "max_age": 300}
		return cftest.Result(now)
	})
	s.Handle("GET "+one, func(*cftest.Request) cftest.Response { return cftest.Result(now) })
	app := start(t, s, 900)
	open(t, app, "acme-orders")
	edit(t, app)
	if app.Find("id:form-password").Input.Placeholder != "Unchanged" {
		t.Fatal("the form does not say that the password stays")
	}
	if app.Enabled("id:form-save") {
		t.Fatal("an untouched form can be saved")
	}
	retype(app, "id:form-max-age", "3601")
	app.WaitFor("id:form-max-age-problem", wait)
	retype(app, "id:form-max-age", "300")
	app.Press("id:form-save")
	same(t, body(), `{"caching":{"disabled":false,"max_age":300,"stale_while_revalidate":15}}`)
	app.WaitForGone("id:form", wait)
	app.WaitFor("id:max-age >> text:5 minutes", wait)
}

// TestLongStale refuses a time too long to be sent as it was typed.
func TestLongStale(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "acme-orders")
	edit(t, app)
	retype(app, "id:form-stale", "10000000000")
	app.WaitFor("id:form-stale-problem", wait)
	if app.Enabled("id:form-save") {
		t.Fatal("a time that overflows can be saved")
	}
}

func TestEditPassword(t *testing.T) {
	s := cftest.Demo()
	body := watch(s, "PATCH "+one, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 2013, "Invalid database credentials.")
	})
	app := start(t, s, 900)
	open(t, app, "acme-orders")
	edit(t, app)
	app.Type("id:form-password", "n3w")
	app.Press("id:form-save")
	same(t, body(), `{"origin":{"password":"n3w"}}`)
	app.WaitFor("text:/Invalid database credentials/", wait)
}

// TestEditTunnel asks for the Access secret again once the hostname changes, since Cloudflare takes them together.
func TestEditTunnel(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-warehouse")
	edit(t, app)
	if app.Find("id:form-access-secret").Input.Placeholder != "Unchanged" {
		t.Fatal("the form does not say that the secret stays")
	}
	retype(app, "id:form-host", "other-tunnel.example.com")
	app.WaitUntil(wait, func() bool {
		return strings.HasPrefix(app.Find("id:form-access-secret").Input.Placeholder, "Needed again")
	})
	if app.Enabled("id:form-save") {
		t.Fatal("another tunnel can be saved without the secret")
	}
	app.Type("id:form-access-secret", "s4cret")
	app.Press("id:form-save")
	app.WaitForGone("id:form", wait)
	app.WaitFor("text:other-tunnel.example.com", wait)
	if c := find(t, hyperdrive.NewClient(s.Session()), "acme-warehouse"); c.Origin.Host != "other-tunnel.example.com" || c.Caching.MaxAge != 10*time.Minute || c.User != "reports" {
		t.Fatalf("the configuration is now %+v", c)
	}
}

// TestEditStale keeps what was changed elsewhere while the form was open, and does not overwrite what both changed.
func TestEditStale(t *testing.T) {
	s := cftest.Demo()
	c := hyperdrive.NewClient(s.Session())
	app := start(t, s, 900)
	open(t, app, "acme-orders")
	edit(t, app)
	id := find(t, c, "acme-orders").ID
	elsewhere := func(change func(*hyperdrive.Config)) {
		t.Helper()
		if _, err := c.Update(t.Context(), cftest.AccountID, id, hyperdrive.Secrets{}, func(c *hyperdrive.Config) error { change(c); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	elsewhere(func(c *hyperdrive.Config) { c.Origin.Port = 6543 })
	retype(app, "id:form-name", "acme-sales")
	app.Press("id:form-save")
	app.WaitForGone("id:form", wait)
	app.WaitFor("text:orders.db.example.com:6543", wait)
	edit(t, app)
	elsewhere(func(c *hyperdrive.Config) { c.Origin.Port = 7654 })
	retype(app, "id:form-host", "mine.example.com")
	app.Press("id:form-save")
	app.WaitFor("text:/changed elsewhere/", wait)
	if now := find(t, c, "acme-sales"); now.Origin != (hyperdrive.Origin{Host: "orders.db.example.com", Port: 7654}) {
		t.Fatalf("the newer origin was overwritten: %+v", now)
	}
}

// TestDiscard asks before what was typed is lost.
func TestDiscard(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "acme-orders")
	edit(t, app)
	app.Type("id:form-password", "n3w")
	app.Press("label:Back")
	app.WaitFor("id:confirm", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)
	app.Press("label:Back")
	app.WaitFor("id:confirm", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:form", wait)
	edit(t, app)
	if app.Find("id:form-password").Input.Placeholder != "Unchanged" {
		t.Fatal("the password discarded is still in the form")
	}
}

// TestManaged leaves the credentials of a PlanetScale database to Cloudflare.
func TestManaged(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-catalog")
	app.WaitFor("text:acme / catalog / main", wait)
	edit(t, app)
	if app.Exists("id:form-host") || app.Exists("id:form-password") {
		t.Fatal("the form has the credentials Cloudflare keeps")
	}
	retype(app, "id:form-limit", "30")
	app.Press("id:form-save")
	app.WaitForGone("id:form", wait)
	app.WaitFor("id:limit >> text:30", wait)
}

// TestCertificateByID takes a certificate's ID where the token may not list certificates.
func TestCertificateByID(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/mtls_certificates", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	open(t, app, "acme-orders")
	edit(t, app)
	app.Press("id:form-mode")
	app.WaitFor("id:mode-verify-ca", wait)
	app.Press("id:mode-verify-ca")
	app.WaitFor("id:form-ca-id", wait)
	app.Type("id:form-ca-id", caID)
	app.Press("id:form-save")
	app.WaitForGone("id:form", wait)
	app.WaitFor("text:"+caID, wait)
}

func TestRestart(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-billing")
	if app.Exists("id:restarted") {
		t.Fatal("a pool nobody restarted says when")
	}
	app.Press("id:more")
	app.WaitFor("id:restart", wait)
	app.Press("id:restart")
	app.WaitFor("id:confirm", wait)
	for _, r := range s.Requests() {
		if strings.HasSuffix(r, "/restart") {
			t.Fatal("the pool restarts before the user agreed")
		}
	}
	app.Press("id:confirm-action")
	app.WaitFor("id:restarted", wait)
}

func TestDelete(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "acme-orders")
	app.Press("id:more")
	app.WaitFor("id:delete", wait)
	app.Press("id:delete")
	app.WaitFor("id:confirm-name", wait)
	if app.Enabled("id:confirm-action") {
		t.Fatal("a configuration is deleted without its name")
	}
	app.Type("id:confirm-name", "acme-orders")
	app.Press("id:confirm-action")
	app.WaitForGone("id:config-page", wait)
	app.WaitForGone("text:acme-orders", wait)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+configs, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle("GET "+configs, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

// TestPhone stacks the list's columns, and keeps every field inside a narrow window.
func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	app.WaitFor("text:acme-orders", wait)
	if app.Exists("text:Database") {
		t.Fatal("the columns' titles show on a phone")
	}
	open(t, app, "acme-warehouse")
	edit(t, app)
	for _, field := range []string{"id:form-host", "id:form-password", "id:form-max-age", "id:form-stale", "id:form-limit", "id:form-client"} {
		if b := app.FindMounted(field).Bounds(); b.Origin.X < 12 || b.Origin.X+b.Size.Width > 348 {
			t.Errorf("%s stands at %+v", field, b)
		}
	}
}

func TestChinese(t *testing.T) {
	app := start(t, cftest.Demo(), 390, func(e *core.Environment) { e.Locale = "zh-Hans" })
	open(t, app, "acme-billing")
	app.WaitFor("text:完整验证", wait)
	edit(t, app)
	app.WaitUntil(wait, func() bool { return app.Find("id:form-password").Input.Placeholder == "保持不变" })
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		change func(*core.Environment)
	}{
		"desktop": {900, func(*core.Environment) {}}, "phone": {390, func(*core.Environment) {}}, "dark": {900, func(e *core.Environment) { e.Dark = true }}, "chinese": {390, func(e *core.Environment) { e.Locale = "zh-Hans" }},
	} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo(), look.width, look.change)
			back := "label:Back"
			if name == "chinese" {
				back = "label:返回"
			}
			shot := func(what string) {
				app.Advance(time.Second)
				app.Screenshot(name + "-" + what)
			}
			app.WaitFor("text:acme-orders", wait)
			shot("list")
			app.Press("id:add")
			app.WaitFor("id:form-name", wait)
			shot("create")
			app.Type("id:form-name", "acme-new")
			app.Type("id:form-url", "postgres://worker:s3cret@down.example.net/app")
			app.Press("id:form-save")
			app.WaitFor("id:form-error", wait)
			shot("refused")
			app.Press("id:reach-vpc")
			app.WaitUntil(wait, func() bool { return app.Enabled("id:form-service") })
			app.Press("id:form-service")
			app.WaitFor("id:service-"+cftest.VPCServiceID, wait)
			shot("service")
			app.Press("id:service-" + cftest.VPCServiceID)
			app.Press("id:reach-access")
			app.Press("id:form-mode")
			app.WaitFor("id:mode-verify-full", wait)
			app.Press("id:mode-verify-full")
			app.WaitUntil(wait, func() bool { return app.Enabled("id:form-ca") })
			app.Press("id:form-ca")
			app.WaitFor("text:acme-database-ca", wait)
			app.Press("text:acme-database-ca")
			app.Hover("id:form-save")
			shot("tls")
			app.Press(back)
			app.WaitFor("id:confirm", wait)
			app.Press("id:confirm-action")
			app.WaitForGone("id:form", wait)
			open(t, app, "acme-warehouse")
			shot("detail")
			app.Press("text:TOML")
			shot("binding")
			app.Press("id:more")
			app.WaitFor("id:restart", wait)
			app.Press("id:restart")
			app.WaitFor("id:confirm", wait)
			shot("restart")
			app.Press("id:confirm-cancel")
			app.WaitForGone("id:confirm", wait)
			edit(t, app)
			shot("edit")
		})
	}
}
