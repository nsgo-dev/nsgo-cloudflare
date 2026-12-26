package secretsstore_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait   = 5 * time.Second
	stripe = "id:secret >> text:STRIPE_API_KEY"
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return secretsstore.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

// open starts the view in English with a secret's page.
func open(t *testing.T, s *session.Session, width core.Points) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, "en-US", false)
	app.WaitFor(stripe, wait)
	app.Press(stripe)
	app.WaitFor("id:secret-page", wait)
	return app
}

func choose(app *nsgotest.App, item string) {
	app.Press("id:secret-page >> id:more")
	app.WaitFor("id:"+item, wait)
	app.Press("id:" + item)
}

// TestCreate makes a secret for two services and shows its page, on which its value is nowhere.
func TestCreate(t *testing.T) {
	const value = "re_do_not_show"
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:5 of 100 secrets used", wait)
	app.Press("id:add")
	app.Type("id:secret-name", "MAIL KEY")
	app.Type("id:secret-value", value)
	if app.Enabled("id:secret-form-submit") {
		t.Fatal("a name with a space can be created")
	}
	app.Clear("id:secret-name")
	app.Type("id:secret-name", "STRIPE_API_KEY")
	app.Press("id:scope-ai_gateway")
	app.Type("id:secret-comment", "Receipts ")
	app.Press("id:secret-form-submit")
	app.WaitFor("text:This account already has a secret named STRIPE_API_KEY.", wait)
	app.Clear("id:secret-name")
	app.Type("id:secret-name", "MAIL_KEY")
	app.Press("id:secret-form-submit")
	app.WaitFor("id:secret-page", wait)
	app.WaitForGone("id:secret-form", wait)
	app.WaitFor("text:Workers, AI Gateway", wait)
	app.WaitFor("text:Pending", wait)
	if strings.Contains(strings.Join(app.Texts(), "\n"), value) {
		t.Fatal("the value shows")
	}
	app.Press("label:Back")
	app.WaitFor("id:secret >> text:MAIL_KEY", wait)
	app.WaitFor("text:6 of 100 secrets used", wait)
	app.Press("id:add")
	app.WaitFor("id:secret-form", wait)
	if app.Find("id:secret-value").Text != "" || app.Find("id:secret-name").Text != "" {
		t.Fatal("the next secret starts with what the last one had")
	}
}

// TestNoService holds a secret no service could use, and lets the store decide instead.
func TestNoService(t *testing.T) {
	s := cftest.Demo()
	var body string
	app := open(t, s.Session(), 900)
	s.Handle("PATCH "+secretPath, func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Result(map[string]any{"id": r.PathValue("id"), "name": "STRIPE_API_KEY", "comment": "Payments, live mode", "scopes": nil, "status": "active"})
	})
	choose(app, "edit")
	if app.Enabled("id:secret-form-submit") {
		t.Fatal("an edit that changes nothing can be saved")
	}
	app.Press("id:scope-workers")
	if app.Enabled("id:secret-form-submit") {
		t.Fatal("a secret for no service can be saved")
	}
	app.Press("id:scope-inherit")
	app.WaitForGone("id:scope-workers", wait)
	app.Press("id:secret-form-submit")
	app.WaitFor("id:secret-page >> text:What the store allows", wait)
	if body != `{"scopes":null}` {
		t.Fatalf("the request was %s", body)
	}
}

// TestForNoService edits the comment of a secret that is for no service, which stays so.
func TestForNoService(t *testing.T) {
	s := cftest.Demo()
	var body string
	answer := map[string]any{"id": "x", "name": "STRIPE_API_KEY", "comment": "Old", "scopes": []string{}, "status": "active"}
	s.Handle("GET "+secretPath, func(*cftest.Request) cftest.Response { return cftest.Result(answer) })
	s.Handle("PATCH "+secretPath, func(r *cftest.Request) cftest.Response { body = string(r.Body); return cftest.Result(answer) })
	app := open(t, s.Session(), 900)
	app.WaitFor("id:secret-page >> text:No service", wait)
	choose(app, "edit")
	if app.Enabled("id:secret-form-submit") {
		t.Fatal("an edit that changes nothing can be saved")
	}
	app.Type("id:secret-comment", " key")
	app.Press("id:secret-form-submit")
	app.WaitForGone("id:secret-form", wait)
	if body != `{"comment":"Old key"}` {
		t.Fatalf("the request was %s", body)
	}
}

// TestEditLost shows what a save did whose answer never came, once the form is closed.
func TestEditLost(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := open(t, s.Session(option.WithMaxRetries(0)), 900)
	s.FailNext(faulty.Writes, faulty.Lost)
	choose(app, "edit")
	app.Press("id:scope-containers")
	app.Press("id:secret-form-submit")
	app.WaitFor("id:secret-form-error", wait)
	app.Press("id:secret-form-cancel")
	app.WaitForGone("id:secret-form", wait)
	app.WaitFor("id:secret-page >> text:Workers, Containers", wait)
}

// TestEditStale keeps the comment changed elsewhere while the page was open, and does not overwrite the services both changed.
func TestEditStale(t *testing.T) {
	s := cftest.Demo()
	c, store := demo(t, s)
	id := find(t, c, store, "STRIPE_API_KEY").ID
	change := func(f func(*secretsstore.Secret)) {
		t.Helper()
		if _, err := c.Update(t.Context(), cftest.AccountID, store, id, func(s *secretsstore.Secret) error { f(s); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	app := open(t, s.Session(), 900)
	change(func(s *secretsstore.Secret) { s.Comment = "Rotated in May" })
	choose(app, "edit")
	app.Press("id:scope-containers")
	app.Press("id:secret-form-submit")
	app.WaitFor("id:secret-page >> text:Workers, Containers", wait)
	app.WaitFor("id:secret-page >> text:Rotated in May", wait)
	change(func(s *secretsstore.Secret) { s.Scopes = []string{secretsstore.Workers} })
	choose(app, "edit")
	app.Press("id:scope-agents")
	app.Press("id:secret-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	if now := find(t, c, store, "STRIPE_API_KEY"); len(now.Scopes) != 1 {
		t.Fatalf("the services are now %q", now.Scopes)
	}
}

// TestRotate sends a value of several lines as typed, and forgets one that was given up.
func TestRotate(t *testing.T) {
	s := cftest.Demo()
	var got struct{ Value string }
	app := open(t, s.Session(), 900)
	s.Handle("PATCH "+secretPath, func(r *cftest.Request) cftest.Response {
		r.Decode(&got)
		return cftest.Result(map[string]any{"id": r.PathValue("id"), "name": "STRIPE_API_KEY", "comment": "", "scopes": []string{"workers"}, "status": "pending"})
	})
	app.Press("id:rotate")
	app.WaitFor("text:Everything that uses this secret gets the new value.", wait)
	if app.Enabled("id:secret-form-submit") {
		t.Fatal("an empty value can be saved")
	}
	if app.Find("id:secret-value").Input.AutoComplete != core.AutoCompleteOff {
		t.Fatal("the system may offer to keep the value")
	}
	app.Type("id:secret-value", "given up")
	app.Press("id:secret-form-cancel")
	app.WaitForGone("id:secret-form", wait)
	app.Press("id:rotate")
	app.WaitFor("id:secret-form", wait)
	if app.Find("id:secret-value").Text != "" {
		t.Fatal("the value given up is still there")
	}
	app.Press("id:secret-lines")
	const key = "-----BEGIN KEY-----\nabc\n-----END KEY-----\n"
	app.Type("id:secret-value", key)
	app.Press("id:secret-form-submit")
	app.WaitForGone("id:secret-form", wait)
	app.WaitFor("id:secret-page >> text:Pending", wait)
	if got.Value != key {
		t.Fatalf("the value sent is %q", got.Value)
	}
}

// TestLanguageWhileTyping keeps the value that was typed when the system's language changes, and speaks the new one once the dialog is closed.
func TestLanguageWhileTyping(t *testing.T) {
	app := open(t, cftest.Demo().Session(), 900)
	choose(app, "rotate")
	app.Type("id:secret-value", "hush-hush")
	app.SetEnvironment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"})
	if app.Find("id:secret-value").Text != "hush-hush" {
		t.Fatal("the value went with the language")
	}
	app.Press("id:secret-form-submit")
	app.WaitForGone("id:secret-form", wait)
	app.WaitFor("id:secret-page >> text:更换值", wait)
}

// TestDuplicate offers the secret's own services and comment for the copy, under a name of its own.
func TestDuplicate(t *testing.T) {
	s := cftest.Demo()
	c, store := demo(t, s)
	app := open(t, s.Session(), 900)
	choose(app, "duplicate")
	app.WaitFor("text:Duplicate STRIPE_API_KEY", wait)
	if app.Exists("id:secret-value") || app.Find("id:secret-name").Text != "STRIPE_API_KEY_COPY" || !app.Enabled("id:secret-form-submit") {
		t.Fatal("a copy asks for a value, or for a name of its own")
	}
	app.Clear("id:secret-name")
	app.Type("id:secret-name", "STRIPE_API_KEY")
	if app.Enabled("id:secret-form-submit") {
		t.Fatal("a copy can have the same name")
	}
	app.Type("id:secret-name", "_NEXT")
	app.Press("id:secret-form-submit")
	app.WaitForGone("id:secret-form", wait)
	app.WaitUntil(wait, func() bool { return app.Exists("id:secret-page >> text:STRIPE_API_KEY_NEXT") })
	if made := find(t, c, store, "STRIPE_API_KEY_NEXT"); made.Comment != "Payments, live mode" || len(made.Scopes) != 1 {
		t.Fatalf("the copy is %+v", made)
	}
}

func TestDelete(t *testing.T) {
	app := open(t, cftest.Demo().Session(), 900)
	choose(app, "delete")
	if app.Enabled("id:confirm-action") {
		t.Fatal("a secret is deleted without its name")
	}
	app.Type("id:confirm-name", "STRIPE_API_KEY")
	app.Press("id:confirm-action")
	app.WaitForGone("id:secret-page", wait)
	app.WaitFor("id:secrets-store", wait)
	app.WaitForGone(stripe, wait)
	app.WaitFor("text:4 of 100 secrets used", wait)
}

// TestEditDuringRefresh saves an edit while an answer from before it is on its way.
func TestEditDuringRefresh(t *testing.T) {
	s := late.New(cftest.Demo())
	c, store := demo(t, s.Server)
	id := find(t, c, store, "STRIPE_API_KEY").ID
	app := open(t, s.Session(), 900)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:secret-page >> id:refresh") })
	old := s.Hold(http.MethodGet, "/"+id)
	app.Press("id:secret-page >> id:refresh")
	old.Given()
	choose(app, "edit")
	app.Press("id:scope-containers")
	app.Press("id:secret-form-submit")
	app.WaitFor("id:secret-page >> text:Workers, Containers", wait)
	old.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:secret-page >> id:refresh") })
	if !app.Exists("id:secret-page >> text:Workers, Containers") {
		t.Fatal("the older answer brought the old services back")
	}
}

// TestStore deletes the store with its name and makes another.
func TestStore(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(stripe, wait)
	app.Press("id:more")
	app.Press("id:delete-store")
	app.WaitFor("text:Delete default_secrets_store?", wait)
	app.Type("id:confirm-name", "default_secrets_store")
	app.Press("id:confirm-action")
	app.WaitFor("id:no-store", wait)
	app.Press("id:more")
	app.WaitFor("id:dashboard", wait)
	if app.Exists("id:add") || app.Exists("id:delete-store") {
		t.Fatal("a secret can be made, or a store deleted, without a store")
	}
	app.Key("Escape")
	app.WaitForGone("id:dashboard", wait)
	app.Press("id:create-store")
	app.WaitUntil(wait, func() bool {
		return app.Exists("id:store-name") && app.Find("id:store-name").Text == "default_secrets_store"
	})
	app.Press("id:store-form-submit")
	app.WaitFor("id:empty", wait)
	app.WaitFor("id:add", wait)
}

// TestSearch finds a secret by its comment and by its services.
func TestSearch(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(stripe, wait)
	app.Type("id:search", "warehouse")
	app.WaitForGone(stripe, wait)
	app.WaitFor("id:secret >> text:ORDERS_WEBHOOK_SECRET", wait)
	app.Clear("id:search")
	app.Type("id:search", "gateway")
	app.WaitFor("id:secret >> text:ANTHROPIC_API_KEY", wait)
	app.Type("id:search", "zzz")
	app.WaitFor("id:no-match", wait)
}

func TestFailure(t *testing.T) {
	s := faulty.New(cftest.Demo())
	refused := s.Fail(faulty.At(http.MethodGet, "/stores"), faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	quota := s.Fail(faulty.At(http.MethodGet, "/quota"), faulty.Refused(http.StatusInternalServerError, 1, "The quota is away"))
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:/lacks the permission/", wait)
	refused.Stop()
	app.Press("id:retry")
	app.WaitFor(stripe, wait)
	app.WaitFor("text:/The quota is away/", wait)
	quota.Stop()
	app.Press("id:try-again")
	app.WaitFor("text:5 of 100 secrets used", wait)
}

// TestUnknown shows what a newer API may answer as it is.
func TestUnknown(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+listPath, func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []any{map[string]any{"id": "1", "name": "A", "scopes": []string{"pipelines"}, "status": "paused", "comment": nil}, map[string]any{"id": "2", "name": "B", "scopes": []string{}, "status": "active"}})
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:pipelines", wait)
	app.WaitFor("text:paused", wait)
	app.WaitFor("text:No service", wait)
}

// TestPhone keeps every control of the pages and dialogs within 360 points, each with a name.
func TestPhone(t *testing.T) {
	const width = 360
	app := start(t, cftest.Demo().Session(), width, "zh-Hans", false)
	within := func(where string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			app.WaitFor(id, wait)
			if f := app.Find(id).Frame; f.Origin.X < 0 || f.Origin.X+f.Size.Width > width {
				t.Errorf("%s: %s reaches from %v to %v", where, id, f.Origin.X, f.Origin.X+f.Size.Width)
			}
		}
	}
	app.WaitFor(stripe, wait)
	within("list", "id:search", "id:add", "id:more", "id:quota")
	app.Press(stripe)
	within("detail", "label:更换值", "label:复制 密钥 ID", "text:用于配置文件")
	choose(app, "edit")
	within("edit", "id:secret-comment", "id:scope-inherit", "id:scope-websearch", "id:secret-form-submit")
	for id, name := range map[string]string{"id:scope-dex": "Digital Experience", "id:secret-comment": "备注"} {
		if got := app.Find(id).Props.Label + app.Find(id).Text; !strings.Contains(got, name) {
			t.Errorf("%s is called %q", id, got)
		}
	}
	app.Press("id:secret-form-cancel")
	app.WaitForGone("id:secret-form", wait)
	app.Press("id:rotate")
	within("rotate", "id:secret-value", "id:secret-lines", "id:secret-form-submit")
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
			dialog := func(picture, close string) {
				shoot(picture)
				app.Press("id:" + close)
				app.WaitForGone("id:"+close, wait)
			}
			app.WaitFor(stripe, wait)
			shoot("secrets")
			app.Press("id:add")
			app.Type("id:secret-name", "MAIL_API_KEY")
			app.Type("id:secret-value", "re_123456")
			dialog("create", "secret-form-cancel")
			app.Press(stripe)
			app.WaitFor("id:secret-page", wait)
			shoot("secret")
			choose(app, "edit")
			dialog("edit", "secret-form-cancel")
			choose(app, "duplicate")
			dialog("duplicate", "secret-form-cancel")
			app.Press("id:rotate")
			dialog("rotate", "secret-form-cancel")
			choose(app, "delete")
			dialog("delete", "confirm-cancel")
			if name == "" || name == "phone-" {
				app.Press("label:Back")
				app.WaitForGone("id:secret-page", wait)
				app.Press("id:more")
				app.Press("id:delete-store")
				app.Type("id:confirm-name", "default_secrets_store")
				app.Press("id:confirm-action")
				app.WaitFor("id:no-store", wait)
				shoot("no-store")
				app.Press("id:create-store")
				shoot("create-store")
			}
		})
	}
}
