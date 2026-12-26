package workers_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

// has reports whether acme-api has b, and all of its secrets.
func has(t *testing.T, s *cftest.Server, b workers.Binding) bool {
	t.Helper()
	now, err := workers.NewClient(s.Session()).Settings(t.Context(), account, "acme-api")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SESSION_KEY", "STRIPE_SECRET"} {
		if !slices.Contains(now.Bindings, workers.Binding{Name: name, Type: "secret_text"}) {
			t.Errorf("%s is gone", name)
		}
	}
	return slices.Contains(now.Bindings, b)
}

// says waits for the text id to hold want.
func says(app *nsgotest.App, id, want string) {
	app.WaitUntil(wait, func() bool { return app.Exists(id) && strings.Contains(app.Find(id).Text, want) })
}

// addBinding opens the form for a new binding of a type.
func addBinding(app *nsgotest.App, typ, name string) {
	app.WaitFor("id:add-binding", wait)
	app.Press("id:add-binding")
	app.WaitFor("id:binding-type", wait)
	app.Press("id:binding-type")
	app.Press("id:type-" + typ)
	app.WaitForGone("id:type-"+typ, wait)
	app.Type("id:binding-name", name)
}

func TestBindingFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	save := func() {
		t.Helper()
		app.Press("id:binding-form-submit")
		app.WaitForGone("id:binding-form", wait)
	}

	// The newest version has a tenth of the traffic, which the change ends.
	app.WaitFor("id:add-binding", wait)
	app.Press("id:add-binding")
	says(app, "id:newest-note", "v31")
	app.WaitFor("id:wrangler-note", wait)
	if app.Enabled("id:binding-form-submit") {
		t.Fatal("a binding without a name can be saved")
	}
	app.Type("id:binding-name", "STRIPE_SECRET")
	app.Type("id:binding-text", "not a secret")
	app.Press("id:binding-form-submit")
	app.WaitFor("text:STRIPE_SECRET exists already.", wait)
	app.Clear("id:binding-name")
	app.Type("id:binding-name", "HOST")
	save()
	app.WaitFor("id:binding-HOST", wait)
	if !has(t, s, workers.Binding{Name: "HOST", Type: "plain_text", Target: "not a secret"}) {
		t.Error("no variable HOST")
	}

	addBinding(app, "json", "FLAGS")
	app.Type("id:binding-text", `{"a":`)
	app.WaitFor("text:This is not valid JSON.", wait)
	if app.Enabled("id:binding-form-submit") {
		t.Fatal("broken JSON can be saved")
	}
	app.Type("id:binding-text", `1}`)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:binding-form-submit") })
	save()
	app.WaitFor("id:binding-FLAGS", wait)

	addBinding(app, "service", "SEARCH")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:binding-target") })
	if app.Enabled("id:binding-form-submit") {
		t.Fatal("a service binding to nothing can be saved")
	}
	app.Press("id:binding-target")
	app.Press("text:docs-search")
	app.Type("id:binding-entrypoint", "Admin")
	save()
	app.WaitFor("id:binding-SEARCH", wait)
	if !has(t, s, workers.Binding{Name: "SEARCH", Type: "service", Target: "docs-search", Entrypoint: "Admin", Environment: "production"}) {
		t.Error("no service SEARCH")
	}

	addBinding(app, "durable_object_namespace", "LOCKS")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:binding-target") })
	app.Press("id:binding-target")
	app.Press("text:IndexLock · docs-search")
	save()
	app.WaitFor("id:binding-LOCKS", wait)

	// A secret is one by its own request, and its value shows nowhere.
	addBinding(app, "secret_text", "API_TOKEN")
	if app.Exists("id:wrangler-note") {
		t.Error("the form says that Wrangler overwrites a secret")
	}
	app.Type("id:secret-value", "hush-hush")
	save()
	app.WaitFor("id:binding-API_TOKEN", wait)

	app.Press("id:binding-REGION")
	app.WaitFor("id:binding-edit", wait)
	app.Press("id:binding-edit")
	app.WaitFor("text:Edit REGION", wait)
	if app.Exists("id:binding-name") || app.Enabled("id:binding-form-submit") {
		t.Fatal("an edit takes another name, or saves nothing new")
	}
	app.Clear("id:binding-text")
	app.Type("id:binding-text", "us")
	save()
	app.WaitUntil(wait, func() bool { return has(t, s, workers.Binding{Name: "REGION", Type: "plain_text", Target: "us"}) })

	app.Press("id:binding-DB")
	app.Press("id:binding-delete")
	app.WaitFor("text:Delete DB?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:binding-DB", wait)
	app.Press("id:binding-API_TOKEN")
	app.Press("id:binding-delete")
	app.Press("id:confirm-action")
	app.WaitForGone("id:binding-API_TOKEN", wait)
	if len(sent(s, "DELETE /accounts/"+account+"/workers/scripts/acme-api/secrets/API_TOKEN")) != 1 {
		t.Error("the secret was not deleted as one")
	}
	has(t, s, workers.Binding{})
}

// TestBindingKept offers what a binding leads to though the account's list lacks it, and picks another.
func TestBindingKept(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:binding-UPLOADS", wait)
	app.Press("id:binding-UPLOADS")
	app.Press("id:binding-edit")
	app.WaitFor("id:binding-form >> text:customer-uploads", wait)
	app.WaitUntil(wait, func() bool { return len(sent(s, "GET /accounts/"+account+"/r2/buckets")) > 0 })
	app.Press("id:binding-target")
	app.WaitFor("text:acme-customer-records (eu)", wait)
	app.Press("text:acme-customer-records (eu)")
	app.Press("id:binding-form-submit")
	app.WaitForGone("id:binding-form", wait)
	if !has(t, s, workers.Binding{Name: "UPLOADS", Type: "r2_bucket", Target: "acme-customer-records", Jurisdiction: "eu"}) {
		t.Error("the bucket did not change")
	}
}

// TestBindingTyped takes an ID by hand where the token may not list the resources.
func TestBindingTyped(t *testing.T) {
	s := cftest.Demo()
	refuse := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	}
	s.Handle("GET /accounts/{account}/storage/kv/namespaces", refuse)
	s.Handle("GET /accounts/{account}/workers/durable_objects/namespaces", refuse)
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	addBinding(app, "kv_namespace", "CACHE")
	says(app, "id:no-list", "lacks the permission")
	app.Type("id:binding-target", "0f2ac74b498b48028cb68387c421e279")
	app.Press("id:binding-form-submit")
	app.WaitForGone("id:binding-form", wait)
	addBinding(app, "durable_object_namespace", "LOCKS")
	app.WaitFor("id:binding-class", wait)
	app.Type("id:binding-class", "IndexLock")
	app.Type("id:binding-script", "docs-search")
	app.Press("id:binding-form-submit")
	app.WaitForGone("id:binding-form", wait)
	if !has(t, s, workers.Binding{Name: "CACHE", Type: "kv_namespace", Target: "0f2ac74b498b48028cb68387c421e279"}) {
		t.Error("no namespace CACHE")
	}
}

// TestBindingRefused says that the newest version has to be deployed first, in the form and when a binding is deleted, and names what Cloudflare dropped.
func TestBindingRefused(t *testing.T) {
	s := cftest.Demo()
	c := workers.NewClient(s.Session())
	list, _, err := c.Versions(t.Context(), account, "acme-api", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Deploy(t.Context(), account, "acme-api", []workers.Share{{VersionID: list[1].ID, Percentage: 100}}, "", false); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	addBinding(app, "ai", "AI2")
	says(app, "id:newest-note", "not deployed")
	app.Press("id:binding-form-submit")
	says(app, "id:binding-form-error", "Deploy it first")
	app.Press("id:binding-form-cancel")
	app.WaitForGone("id:binding-form", wait)
	app.Press("id:binding-DB")
	app.Press("id:binding-delete")
	app.Press("id:confirm-action")
	says(app, "id:confirm-error", "Deploy it first")
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)

	s.Handle("PATCH /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"bindings": []any{}})
	})
	app.Press("id:binding-DB")
	app.Press("id:binding-delete")
	loads := func() int { return len(sent(s, "GET "+settingsPath)) }
	before := loads()
	app.Press("id:confirm-action")
	says(app, "id:confirm-error", "did not keep these bindings: ")
	says(app, "id:confirm-error", "STRIPE_SECRET")
	// The Worker did change, so the page behind the question does too.
	app.WaitUntil(wait, func() bool { return loads() > before })
}

// TestBindingDeleteNote says before a binding is deleted that the version being tried may take all traffic.
func TestBindingDeleteNote(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:active >> text:v31", wait)
	app.WaitFor("id:binding-DB", wait)
	app.Press("id:binding-DB")
	app.Press("id:binding-delete")
	app.WaitFor("text:/This changes v31, the newest version/", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:binding-DB", wait)
	app.WaitFor("id:active >> text:v32", wait)
	app.Press("id:binding-REGION")
	app.Press("id:binding-delete")
	app.WaitFor("text:Delete REGION?", wait)
	if app.Exists("text:/the newest version/") {
		t.Error("the only version that serves is said to take more")
	}
}

// TestBindingPhone keeps every control of the form within a phone's width, and says what each is.
func TestBindingPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(t, app, "acme-api", "overview")
	addBinding(app, "service", "SEARCH")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:binding-target") })
	app.Advance(time.Second)
	for id, label := range map[string]string{"id:binding-type": "Type", "id:binding-name": "Name", "id:binding-target": "Service", "id:binding-entrypoint": "Entrypoint", "id:binding-form-submit": "Save and deploy", "id:binding-form-cancel": "Cancel"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %s", label)
		}
		if at := app.Find(id).WindowFrame(); at.Origin.X < 0 || at.Origin.X+at.Size.Width > 360 || at.Size.Width < 40 {
			t.Errorf("%s is at %+v", id, at)
		}
	}
	app.Press("id:binding-form-cancel")
	app.WaitForGone("id:binding-form", wait)
	app.Press("id:binding-REGION")
	app.WaitFor("id:binding-edit", wait)
	app.Advance(time.Second)
	for _, id := range []string{"id:binding-delete", "id:binding-edit", "id:binding-close"} {
		if at := app.Find(id).WindowFrame(); at.Origin.X < 0 || at.Origin.X+at.Size.Width > 360 {
			t.Errorf("%s is at %+v", id, at)
		}
	}
}

func TestBindingChinese(t *testing.T) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	defer i18n.SetApp(nil)
	env := desktop
	env.Locale = "zh-Hans"
	app := show(t, cftest.Demo().Session(), 900, env)
	open(t, app, "acme-api", "overview")
	app.WaitFor("text:添加绑定", wait)
	app.Press("id:add-binding")
	app.WaitFor("text:/最新版本 v31/", wait)
	app.WaitFor("text:/用 Wrangler 部署/", wait)
}

// TestLookBindings saves how the bindings' dialogs look.
func TestLookBindings(t *testing.T) {
	look := func(prefix string, width core.Points, env core.Environment) {
		app := show(t, cftest.Demo().Session(), width, env)
		open(t, app, "acme-api", "overview")
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(prefix + name)
		}
		app.WaitFor("id:binding-REGION", wait)
		app.WaitFor("id:chart", wait)
		app.ScrollIntoView("id:add-binding")
		shot("bindings")
		app.Press("id:binding-REGION")
		app.WaitFor("id:binding-edit", wait)
		shot("binding")
		app.Press("id:binding-close")
		app.WaitForGone("id:binding", wait)
		addBinding(app, "durable_object_namespace", "LIMITER")
		app.WaitUntil(wait, func() bool { return app.Enabled("id:binding-target") })
		app.Press("id:binding-target")
		app.WaitFor("text:/RateLimiter/", wait)
		shot("binding-choices")
		app.Press("text:/RateLimiter/")
		shot("binding-form")
		app.Press("id:binding-form-cancel")
		app.WaitForGone("id:binding-form", wait)
		addBinding(app, "json", "FLAGS")
		app.Type("id:binding-text", `{"beta": true,`)
		shot("binding-json")
	}
	look("", 960, desktop)
	look("phone-", 360, desktop)
	dark := desktop
	dark.Dark = true
	look("dark-", 960, dark)
}
