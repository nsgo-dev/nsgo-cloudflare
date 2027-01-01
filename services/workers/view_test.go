package workers_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// An app's catalog decides which languages show; this one has both.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

var desktop = core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}

func show(t *testing.T, s *session.Session, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return workers.View{Session: s, AccountID: account} }, nsgotest.Size(width, 760), nsgotest.Environment(env))
}

func start(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	return show(t, s.Session(), width, desktop)
}

// open opens the script name at a tab.
func open(t *testing.T, app *nsgotest.App, name, tab string) {
	t.Helper()
	app.WaitFor("id:script-"+name, wait)
	app.Press("id:script-" + name)
	app.WaitFor("id:tabs", wait)
	if tab != "overview" {
		app.Press("id:tab-" + tab)
	}
}

func TestList(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("id:script-acme-api", wait)
	app.Type("id:search", "queue")
	app.WaitForGone("id:script-acme-api", wait)
	if !app.Exists("id:script-order-queue") {
		t.Fatal("the search hides its match")
	}
	app.Type("id:search", "nothing like it")
	app.WaitFor("id:no-match", wait)
}

func TestListFailure(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/workers/scripts", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle("GET /accounts/{account}/workers/scripts", func(*cftest.Request) cftest.Response { return cftest.Result([]any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

// TestDelete asks for the name, then again where another Worker depends on it.
func TestDelete(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "auth", "overview")
	app.Press("id:more")
	app.Press("id:delete")
	app.WaitFor("id:confirm-name", wait)
	if app.Enabled("id:confirm-action") {
		t.Fatal("a Worker can be deleted without its name")
	}
	app.Type("id:confirm-name", "auth")
	app.Press("id:confirm-action")
	app.WaitFor("text:/acme-api is bound to it/", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:script-auth", wait)
	app.WaitFor("id:script-acme-api", wait)
	if got := sent(s, "DELETE "); len(got) != 2 || !strings.HasSuffix(got[1], "force=true") {
		t.Fatalf("sent %v", got)
	}
}

func TestOverview(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "acme-api", "overview")
	for _, want := range []string{"id:metric-requests", "text:v30", "text:v31", "text:90%", "text:10%", "text:ada@example.com", "text:2026-11-02", "text:nodejs_compat", "text:KV namespace", "text:Workers AI", "text:customer-uploads"} {
		app.WaitFor(want, wait)
	}
	app.WaitFor("id:chart", wait)
	app.Hover("id:chart")
	app.WaitFor("id:reading", wait)
	app.Press("id:binding-DB")
	app.WaitFor("id:binding", wait)
	if !app.Exists("id:binding >> text:7f3c1a52-0f0b-4a8e-9c57-2c5b7a9d1e42") {
		t.Fatal("the dialog lacks the database's ID")
	}
}

// TestPreviewsOnly does not show a domain that serves previews alone as one that leads to the Worker.
func TestPreviewsOnly(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/workers/domains", func(*cftest.Request) cftest.Response {
		return cftest.Result([]map[string]any{{"id": "d1", "hostname": "app.example.com", "service": "acme-api", "zone_id": cftest.ZoneID, "zone_name": "example.com", "environment": "production", "enabled": false, "previews_enabled": true}})
	})
	app := start(t, s, 900)
	open(t, app, "acme-api", "triggers")
	app.WaitFor("id:domain >> text:Previews only", wait)
	if app.Exists("id:domain >> id:visit") {
		t.Fatal("a link leads to a domain that does not serve the Worker")
	}
}

// TestBindingNames shows no binding by the API's own word for its type.
func TestBindingNames(t *testing.T) {
	// The types of Cloudflare's API description that a script's settings can have.
	types := []string{"ai", "ai_search", "ai_search_namespace", "analytics_engine", "artifacts", "assets", "browser", "d1", "data_blob", "dispatch_namespace", "durable_object_namespace", "federated_credential", "flagship", "hyperdrive", "images", "json", "k2", "kv_namespace", "media",
		"messaging", "mtls_certificate", "oidc_token", "pipelines", "plain_text", "queue", "r2_bucket", "ratelimit", "secret_key", "secret_text", "secrets_store_secret", "send_email", "service", "text_blob", "vectorize", "version_metadata", "vpc_network", "vpc_service", "wasm_module", "worker_loader", "workflow"}
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		var list []map[string]any
		for i, typ := range types {
			list = append(list, map[string]any{"name": fmt.Sprintf("B%02d", i), "type": typ})
		}
		return cftest.Result(map[string]any{"bindings": list, "compatibility_date": "2026-11-02"})
	})
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	for i, typ := range types {
		app.WaitFor(fmt.Sprintf("id:binding-B%02d", i), wait)
		if app.Exists(fmt.Sprintf("id:binding-B%02d >> text:%q", i, typ)) {
			t.Errorf("%s shows as it is", typ)
		}
	}
}

// TestPartialFailure keeps what loaded beside what did not.
func TestPartialFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /graphql", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "not entitled to analytics")
	})
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	app.WaitFor("text:/not entitled/", wait)
	app.WaitFor("text:/^v30$/", wait)
}

func TestRollBack(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "deployments")
	app.WaitFor("text:Active", wait)
	app.Press("id:show-versions")
	app.WaitFor("text:v29", wait)
	app.Press("text:v29")
	app.WaitFor("id:deploy", wait)
	app.Press("id:deploy")
	app.WaitFor("text:Roll back to v29?", wait)
	app.Type("id:roll-back-message", "Orders were wrong")
	app.Press("id:roll-back-submit")
	app.WaitForGone("id:roll-back", wait)
	app.Press("id:show-deployments")
	app.WaitFor("text:Orders were wrong", wait)
	// It takes all traffic now, so there is nothing left to do to it.
	app.Press("text:Orders were wrong")
	app.WaitFor("id:deployed-version", wait)
	app.Press("id:deployed-version")
	app.WaitFor("id:version-info", wait)
	app.WaitFor("text:Compatibility date", wait)
	if app.Exists("id:deploy") {
		t.Fatal("the active version can be deployed")
	}
}

// TestRollBackPastSecret asks once more for a version from before a secret changed.
func TestRollBackPastSecret(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "deployments")
	app.Press("id:show-versions")
	app.WaitFor("text:v18", wait)
	app.Press("text:v18")
	app.WaitFor("id:deploy", wait)
	app.Press("id:deploy")
	app.WaitFor("id:roll-back-submit", wait)
	app.Press("id:roll-back-submit")
	app.WaitFor("text:Deploy v18 with today’s secrets?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", wait)
	if got := sent(s, "POST /accounts/"+account+"/workers/scripts/acme-api/deployments"); len(got) != 2 || !strings.HasSuffix(got[1], "force=true") {
		t.Fatalf("sent %v", got)
	}
}

func TestSecretFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "secrets")
	app.WaitFor("text:STRIPE_SECRET", wait)
	app.Press("id:add-secret")
	app.Type("id:secret-name", "STRIPE_SECRET")
	app.Type("id:secret-value", "hush-hush")
	app.Press("id:secret-form-submit")
	app.WaitFor("text:STRIPE_SECRET exists already.", wait)
	app.Clear("id:secret-value")
	app.Clear("id:secret-name")
	app.Type("id:secret-name", "API_TOKEN")
	if app.Enabled("id:secret-form-submit") {
		t.Fatal("a secret without a value can be saved")
	}
	app.Type("id:secret-value", "hush-hush")
	app.Press("id:secret-form-submit")
	app.WaitFor("text:API_TOKEN", wait)
	app.WaitForGone("id:secret-form", wait)
	app.Press("id:secret-SESSION_KEY >> id:replace-secret")
	app.WaitFor("text:Replace SESSION_KEY", wait)
	if app.Exists("id:secret-name") {
		t.Fatal("replacing a value offers another name")
	}
	app.Type("id:secret-value", "other")
	app.Press("id:secret-form-submit")
	app.WaitForGone("id:secret-form", wait)
	app.Press("id:secret-SESSION_KEY >> id:delete-secret")
	app.Press("id:confirm-action")
	app.WaitForGone("id:secret-SESSION_KEY", wait)
}

func TestTriggerFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "triggers")
	app.WaitFor("text:acme-api.acme-labs.workers.dev", wait)
	app.WaitFor("text:0 6 * * MON", wait)
	app.WaitFor("text:example.com/api/*", wait)
	// The previews were turned on elsewhere since the page loaded, and stay so.
	c, on := workers.NewClient(s.Session()), true
	if _, err := c.SetWorkersDev(t.Context(), account, "acme-api", nil, &on); err != nil {
		t.Fatal(err)
	}
	app.Press("id:dev-enabled")
	app.WaitUntil(wait, func() bool { return len(sent(s, "POST /accounts/"+account+"/workers/scripts/acme-api/subdomain")) == 2 })
	if dev, err := c.WorkersDev(t.Context(), account, "acme-api"); err != nil || dev.Enabled || !dev.Previews {
		t.Fatalf("WorkersDev after a switch = %+v, %v", dev, err)
	}

	app.WaitFor("id:domain >> id:remove", wait)
	app.Press("id:domain >> id:remove")
	app.WaitFor("text:/Its certificate stays/", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)

	app.WaitFor("id:add-domain", wait)
	app.Press("id:add-domain")
	app.Type("id:domain-form-field", "app.example.org")
	app.Press("id:domain-form-submit")
	app.WaitFor("text:No zone of this account holds this hostname.", wait)
	app.Clear("id:domain-form-field")
	app.Type("id:domain-form-field", "app.example.com")
	app.Press("id:domain-form-submit")
	app.WaitFor("text:app.example.com", wait)
	app.WaitForGone("id:domain-form", wait)

	app.Press("id:add-cron")
	app.Type("id:cron-form-field", "every day")
	app.Press("id:cron-form-submit")
	app.WaitFor("text:/invalid cron string/", wait)
	app.Clear("id:cron-form-field")
	app.Type("id:cron-form-field", "0 3 * * *")
	app.Press("id:cron-form-submit")
	app.WaitForGone("id:cron-form", wait)
	app.WaitFor("text:0 3 * * *", wait)
	app.Press("text:0 6 * * MON")
	app.Press("id:cron-delete")
	app.Press("id:confirm-action")
	app.WaitForGone("text:0 6 * * MON", wait)

	app.Press("id:route >> id:remove")
	app.Press("id:confirm-action")
	app.WaitForGone("text:example.com/api/*", wait)
}

// detour is the demo's server with some requests answered by the test, which may pass them on.
type detour struct {
	*cftest.Server
	answer func(r *http.Request) (*http.Response, error)
}

func (d detour) RoundTrip(r *http.Request) (*http.Response, error) { return d.answer(r) }

func (d detour) session() *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: d}})
}

// TestNextVersion does not show the version opened before under the next one's title.
func TestNextVersion(t *testing.T) {
	s, late, release := cftest.Demo(), atomic.Bool{}, make(chan struct{})
	app := show(t, detour{s, func(r *http.Request) (*http.Response, error) {
		if late.Load() && strings.Contains(r.URL.Path, "/versions/") {
			<-release
		}
		return s.RoundTrip(r)
	}}.session(), 900, desktop)
	open(t, app, "acme-api", "deployments")
	app.Press("id:show-versions")
	app.WaitFor("text:/^v30$/", wait)
	app.Press("text:v30")
	app.WaitFor("id:version-info >> text:Return 404 as JSON", wait)
	app.Press("id:version-info-close")
	app.WaitForGone("id:version-info", wait)
	late.Store(true)
	app.Press("text:v28")
	app.WaitFor("id:version-info >> text:v28", wait)
	stale := app.Exists("id:version-info >> text:Return 404 as JSON")
	close(release)
	if stale {
		t.Fatal("v30 shows as v28")
	}
	app.WaitFor("id:version-info >> text:Upgrade the runtime", wait)
}

// toOldest scrolls the deployments to their end once more of them are there than the 25 of a page, in rows 40 points high. The first page's end is so near that the next comes by itself.
func toOldest(app *nsgotest.App) {
	app.WaitUntil(wait, func() bool { return app.Find("id:deployment").Children[0].Content.Height > 25*40 })
	app.Scroll("id:deployment", 5000)
}

// TestVersionsLate loads the versions that name the older deployments when the list's end was reached before the first of them came.
func TestVersionsLate(t *testing.T) {
	s := cftest.Demo()
	first := make(chan struct{})
	app := show(t, detour{s, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/versions") && r.URL.Query().Get("page") != "2" {
			<-first
		}
		return s.RoundTrip(r)
	}}.session(), 900, desktop)
	open(t, app, "acme-api", "deployments")
	app.WaitFor("text:Active", wait)
	toOldest(app)
	close(first)
	app.WaitFor("text:/^v3$/", wait)
}

// TestVersionsFailure says that the versions, which the deployments are named by, did not load, and loads them on Retry.
func TestVersionsFailure(t *testing.T) {
	s, fail := cftest.Demo(), atomic.Bool{}
	fail.Store(true)
	app := show(t, detour{s, func(r *http.Request) (*http.Response, error) {
		if fail.Load() && strings.HasSuffix(r.URL.Path, "/versions") && r.URL.Query().Get("page") == "2" {
			return nil, errors.New("no route to host")
		}
		return s.RoundTrip(r)
	}}.session(), 900, desktop)
	open(t, app, "acme-api", "deployments")
	app.WaitFor("text:Active", wait)
	app.WaitFor("id:trouble >> text:/no route to host/", wait)
	fail.Store(false)
	app.Press("id:try-again")
	app.WaitForGone("id:trouble", wait)
	toOldest(app)
	app.WaitFor("text:/^v3$/", wait)
}

// TestHistoryUnreachable keeps the deployments and the versions seen before while Cloudflare cannot be reached, and says so once.
func TestHistoryUnreachable(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := show(t, s.Session(option.WithMaxRetries(0)), 900, desktop)
	open(t, app, "acme-api", "deployments")
	app.WaitFor("text:Active", wait)
	app.WaitFor("text:/^v30$/", wait)
	down := s.Fail(faulty.Every, faulty.Unreachable)
	app.Press("id:show-versions")
	app.WaitFor("text:/^v30$/", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:worker >> id:refresh") })
	app.Press("id:worker >> id:refresh")
	app.WaitFor("id:outdated", wait)
	app.Settle()
	if app.Exists("id:trouble") || !app.Exists("text:/^v30$/") {
		t.Error("the versions are gone, or a second line says what the first does")
	}
	down.Stop()
	app.Press("id:outdated >> role:button")
	app.WaitForGone("id:outdated", wait)
}

// TestVersionsFailureRefresh leaves the failure of a further page behind when a refresh loads the list again, and asks for that page again.
func TestVersionsFailureRefresh(t *testing.T) {
	s, fail, answer := cftest.Demo(), atomic.Bool{}, make(chan struct{})
	fail.Store(true)
	app := show(t, detour{s, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/versions") && r.URL.Query().Get("page") == "2" {
			if fail.Load() {
				return nil, errors.New("no route to host")
			}
			<-answer
		}
		return s.RoundTrip(r)
	}}.session(), 900, desktop)
	open(t, app, "acme-api", "deployments")
	app.WaitFor("text:Active", wait)
	app.ScrollTo("id:deployment", core.Point{Y: 5000})
	app.WaitFor("id:trouble >> text:/no route to host/", wait)
	fail.Store(false)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:worker >> id:refresh") })
	app.Press("id:worker >> id:refresh")
	app.WaitForGone("id:trouble", wait)
	close(answer)
	app.ScrollTo("id:deployment", core.Point{Y: 5000})
	app.WaitFor("text:/^v3$/", wait)
}

// TestVersionsDuringRefresh asks again for a further page that was asked for while a refresh was on its way, which brought another list of the same length.
func TestVersionsDuringRefresh(t *testing.T) {
	s, holds := cftest.Demo(), atomic.Bool{}
	first, second, asked := make(chan struct{}), make(chan struct{}), make(chan struct{}, 9)
	ses := detour{s, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/versions") {
			switch {
			case r.URL.Query().Get("page") == "2":
				asked <- struct{}{}
				<-second
			case holds.Load():
				<-first
			}
		}
		return s.RoundTrip(r)
	}}.session()
	// Low enough that the list's end is far away until it is scrolled to.
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return workers.View{Session: ses, AccountID: account} }, nsgotest.Size(900, 360), nsgotest.Environment(desktop))
	open(t, app, "acme-api", "deployments")
	app.WaitFor("text:Active", wait)
	app.Press("id:show-versions")
	app.WaitFor("text:/^v30$/", wait)
	if len(asked) > 0 {
		t.Fatal("the second page was asked for before the list's end")
	}
	if err := workers.NewClient(s.Session()).PutSecret(t.Context(), account, "acme-api", "NEW", "x"); err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:worker >> id:refresh") })
	holds.Store(true)
	app.Press("id:worker >> id:refresh")
	app.Scroll("id:version", 5000)
	app.WaitUntil(wait, func() bool { return len(asked) > 0 })
	close(first)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:worker >> id:refresh") })
	app.Scroll("id:version", -5000)
	app.WaitFor("text:/^v32$/", wait)
	app.Scroll("id:version", 5000)
	close(second)
	app.WaitFor("text:/^v7$/", wait)
}

// TestRegister offers a subdomain to an account that has none.
func TestRegister(t *testing.T) {
	s := cftest.Demo()
	if err := s.Session().JSON(t.Context(), http.MethodDelete, "accounts/"+account+"/workers/subdomain", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	open(t, app, "acme-api", "triggers")
	app.WaitFor("id:register", wait)
	app.Press("id:register")
	app.Type("id:register-form-field", "acme")
	app.Press("id:register-form-submit")
	app.WaitForGone("id:register-form", wait)
	if len(sent(s, "PUT /accounts/"+account+"/workers/subdomain")) != 1 {
		t.Fatal("no subdomain was registered")
	}
}

func TestCode(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "acme-api", "code")
	app.WaitFor("id:source", wait)
	app.Press("id:module")
	app.Press("text:resize.wasm")
	app.WaitFor("id:binary", wait)
}

// wire is the demo's server with sockets of the test's own.
type wire struct {
	*cftest.Server
	dial workers.Dialer
}

func (w wire) DialSocket(ctx context.Context, url, protocol string) (workers.Socket, error) {
	return w.dial(ctx, url, protocol)
}

func (w wire) session() *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: w}})
}

func TestLiveLog(t *testing.T) {
	s := cftest.Demo()
	first := &link{messages: make(chan string, 8)}
	second := &link{messages: make(chan string, 8)}
	app := show(t, wire{s, links(first, second)}.session(), 900, desktop)
	open(t, app, "acme-api", "logs")
	app.WaitFor("id:waiting", wait)
	first.messages <- request("one")
	first.messages <- `{"outcome":"exception","event":{"request":{"url":"https://a.example.com/two","method":"POST"},"response":{"status":500}},"logs":[{"level":"log","message":["before it",7]}],"exceptions":[{"name":"TypeError","message":"no such thing","stack":"at two (index.js:1:2)"}]}`
	app.WaitFor("text:TypeError: no such thing", wait)
	app.WaitFor("text:before it 7", wait)

	app.Press("id:status-filter")
	app.Press("text:Failed")
	app.WaitForGone("text:GET a.example.com/one", wait)
	app.Press("text:POST a.example.com/two")
	app.WaitFor("text:/at two/", wait)
	app.Press("id:event-close")
	app.WaitForGone("id:event", wait)
	app.Press("id:status-filter")
	app.Press("text:All")
	app.Type("id:search", "/one")
	app.WaitForGone("text:POST a.example.com/two", wait)
	app.Clear("id:search")

	app.Press("id:pause")
	first.messages <- request("three")
	app.WaitFor("text:Paused, 1 new", wait)
	if app.Exists("text:GET a.example.com/three") {
		t.Fatal("a paused log goes on")
	}
	app.Press("id:pause")
	app.WaitFor("text:GET a.example.com/three", wait)

	// The link drops and comes back by itself.
	close(first.messages)
	app.WaitFor("text:Reconnecting", wait)
	second.messages <- request("four")
	app.WaitFor("text:GET a.example.com/four", 5*time.Second)
	app.WaitFor("text:Live", wait)
	app.Press("id:clear")
	app.WaitFor("id:waiting", wait)

	// Leaving the tab lets go of the tail.
	app.Press("id:tab-overview")
	app.WaitUntil(wait, func() bool { return second.closed.Load() && len(sent(s, "DELETE "+tails)) == 2 })
}

func TestLogBound(t *testing.T) {
	l := &link{messages: make(chan string, 700)}
	for range 650 {
		l.messages <- request("x")
	}
	l.messages <- request("last")
	app := show(t, wire{cftest.Demo(), links(l)}.session(), 900, desktop)
	open(t, app, "acme-api", "logs")
	app.WaitFor("text:GET a.example.com/last", wait)
}

func TestLogFailure(t *testing.T) {
	fail := true
	l := opened(request("one"))
	dial := func(context.Context, string, string) (workers.Socket, error) {
		if fail {
			return nil, errors.New("no route to host")
		}
		return l, nil
	}
	app := show(t, wire{cftest.Demo(), dial}.session(), 900, desktop)
	open(t, app, "acme-api", "logs")
	app.WaitFor("text:/no route to host/", wait)
	fail = false
	app.Press("id:retry")
	app.WaitFor("text:GET a.example.com/one", wait)
}

// TestPhone walks through the tabs in a phone's width.
func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	open(t, app, "acme-api", "overview")
	app.WaitFor("text:/^v30$/", wait)
	for _, tab := range []string{"deployments", "triggers", "secrets", "code", "logs"} {
		app.Press("id:tab-" + tab)
	}
	app.WaitFor("id:log-row >> nth=0", wait)
}

// TestLongMessage shows a version's whole share of the traffic beside a message that fills the row.
func TestLongMessage(t *testing.T) {
	s := cftest.Demo()
	notes := regexp.MustCompile(`"workers/message":\s*"[^"]*"`)
	app := show(t, detour{s, func(r *http.Request) (*http.Response, error) {
		res, err := s.RoundTrip(r)
		if err != nil || !strings.HasSuffix(r.URL.Path, "/versions") {
			return res, err
		}
		body, err := io.ReadAll(res.Body)
		if err != nil {
			return nil, err
		}
		body = notes.ReplaceAll(body, []byte(`"workers/message": "Answer 404 as JSON when an order, a customer or a shipment is not there"`))
		res.Body, res.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		res.Header.Del("Content-Length")
		return res, nil
	}}.session(), 900, desktop)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:active >> text:/^Answer 404/ >> nth=0", wait)
	share := func(at string) core.Points { return app.Find(at + " >> text:/%$/ >> nth=0").WindowFrame().Size.Width }
	whole := share("id:active")
	app.Resize(390, 760)
	app.Advance(time.Second)
	if got := share("id:active"); got < whole {
		t.Errorf("the share has %v of %v points", got, whole)
	}
	app.Press("id:tab-deployments")
	app.WaitFor("text:Active", wait)
	app.Press("text:Active")
	app.WaitFor("id:deployed-version >> text:/^Answer 404/ >> nth=0", wait)
	app.Advance(time.Second)
	if got := share("id:deployed-version"); got < whole {
		t.Errorf("the dialog's share has %v of %v points", got, whole)
	}
}

// TestNarrowLog leaves room to read what is searched for beside the badge's longest text.
func TestNarrowLog(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(t, app, "acme-api", "logs")
	app.WaitFor("id:log-row >> nth=0", wait)
	app.Press("id:pause")
	app.WaitFor("text:/Paused, .* new/", 3*wait)
	app.Advance(time.Second)
	if w := app.Find("id:search").Frame.Size.Width; w < 160 {
		t.Fatalf("the search field is %v wide", w)
	}
}

func TestChinese(t *testing.T) {
	env := desktop
	env.Locale = "zh-Hans"
	app := show(t, cftest.Demo().Session(), 900, env)
	open(t, app, "acme-api", "overview")
	app.WaitFor("text:当前部署", wait)
}

// TestLanguageWhileTyping keeps the secret that was typed when the system's language changes, and speaks the new one once the dialog is closed.
func TestLanguageWhileTyping(t *testing.T) {
	for form, add := range map[string]func(app *nsgotest.App){
		"secret": func(app *nsgotest.App) {
			open(t, app, "acme-api", "secrets")
			app.WaitFor("id:add-secret", wait)
			app.Press("id:add-secret")
			app.Type("id:secret-name", "API_TOKEN")
		},
		"binding": func(app *nsgotest.App) {
			open(t, app, "acme-api", "overview")
			addBinding(app, "secret_text", "API_TOKEN")
		},
	} {
		app := start(t, cftest.Demo(), 900)
		add(app)
		app.Type("id:secret-value", "hush-hush")
		env := desktop
		env.Locale = "zh-CN"
		app.SetEnvironment(env)
		if app.Find("id:secret-value").Text != "hush-hush" || app.Find("id:"+form+"-name").Text != "API_TOKEN" {
			t.Fatalf("the %s went with the language", form)
		}
		app.Press("id:" + form + "-form-submit")
		app.WaitForGone("id:"+form+"-form", wait)
		app.WaitFor("id:tab-overview >> text:概览", wait)
	}
}

// pick has the user pick a small module of that name when the app asks for a file.
func pick(t *testing.T, app *nsgotest.App, name string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(file, []byte("export default { fetch: () => new Response('hi') }"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Name: name, Path: file}} }
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	look := func(name string, width core.Points, env core.Environment, tabs ...string) {
		app := show(t, cftest.Demo().Session(), width, env)
		app.WaitFor("id:script-acme-api", wait)
		shot := func(what string) {
			app.Advance(time.Second)
			app.Screenshot(name + what)
		}
		shot("list")
		app.Press("id:script-acme-api")
		app.WaitFor("text:/^v30$/", wait)
		app.WaitFor("id:chart", wait)
		shot("overview")
		for _, tab := range tabs {
			app.Press("id:tab-" + tab)
			app.WaitFor(map[string]string{"logs": "text:Error: D1_ERROR: database is locked >> nth=0", "deployments": "text:Active", "triggers": "text:0 6 * * MON", "secrets": "text:STRIPE_SECRET", "code": "id:source"}[tab], wait)
			shot(tab)
		}
	}
	all := []string{"deployments", "triggers", "secrets", "code", "logs"}
	look("", 960, desktop, all...)
	look("phone-", 390, desktop, all...)
	dark := desktop
	dark.Dark = true
	look("dark-", 960, dark, "logs", "code")

	app := start(t, cftest.Demo(), 960)
	dialog := func(name string) {
		app.Advance(time.Second)
		app.Screenshot(name)
	}
	pick(t, app, "Hello World.js")
	app.WaitFor("id:add", wait)
	app.Press("id:add")
	app.WaitFor("text:Hello World.js", wait)
	dialog("dialog-create")
	app.Press("id:create-cancel")
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:binding-DB", wait)
	app.WaitFor("id:chart", wait)
	app.Hover("id:chart")
	dialog("overview-hover")
	app.Press("id:binding-DB")
	dialog("dialog-binding")
	app.Press("id:binding-close")
	app.Press("id:tab-deployments")
	app.WaitFor("text:Active", wait)
	app.Press("text:Active")
	dialog("dialog-deployment")
	app.Press("id:deployment-info-close")
	app.Press("id:show-versions")
	app.WaitFor("text:v29", wait)
	dialog("versions")
	app.Press("text:v29")
	app.WaitFor("id:deploy", wait)
	dialog("dialog-version")
	app.Press("id:deploy")
	dialog("dialog-roll-back")
	app.Press("id:roll-back-cancel")
	app.Press("id:tab-secrets")
	app.WaitFor("id:add-secret", wait)
	app.Press("id:add-secret")
	app.Type("id:secret-name", "API_TOKEN")
	app.Type("id:secret-value", "hush-hush")
	dialog("dialog-secret")
	app.Press("id:secret-form-cancel")
	app.Press("id:tab-triggers")
	app.WaitFor("text:0 6 * * MON", wait)
	app.Press("text:0 6 * * MON")
	dialog("dialog-cron")
	app.Press("id:cron-form-cancel")
	app.Press("id:tab-logs")
	app.WaitFor("text:Error: D1_ERROR: database is locked >> nth=0", wait)
	app.Press("text:POST api.example.com/v1/orders")
	dialog("dialog-event")
	app.Press("id:event-close")
	app.Press("id:more")
	app.Press("id:delete")
	dialog("dialog-delete")
}

// TestCreateFlow uploads the file the user picks under the name they give, and refuses a name that is taken.
func TestCreateFlow(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	pick(t, app, "Hello World.mjs")
	app.WaitFor("id:add", wait)
	app.Press("id:add")
	app.WaitFor("text:Hello World.mjs", wait)
	app.Clear("id:create-name")
	app.Type("id:create-name", "auth")
	app.Press("id:create-submit")
	app.WaitFor("text:A Worker with this name already exists.", wait)
	app.Clear("id:create-name")
	app.Type("id:create-name", "hello")
	app.Press("id:create-submit")
	// Nothing leads to it yet, so it opens at its triggers.
	app.WaitFor("text:hello.acme-labs.workers.dev", wait)
	app.Press("id:tab-code")
	app.WaitFor("id:source", wait)
}

func TestScriptName(t *testing.T) {
	for file, want := range map[string]string{"Hello World.mjs": "hello-world", "index.js": "", "my_api.js": "my_api", "-x-.js": "x", ".js": ""} {
		if got := workers.ScriptName(file); got != want {
			t.Errorf("ScriptName(%q) = %q, want %q", file, got, want)
		}
	}
}

// TestPickedCopy takes away the copy of the module that a phone hands over.
func TestPickedCopy(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	pick(t, app, "copy.js")
	files, path := app.PickFiles, ""
	app.PickFiles = func(r nsgotest.FilePick) []core.File {
		picked := files(r)
		picked[0].Temporary, path = true, picked[0].Path
		return picked
	}
	app.WaitFor("id:add", wait)
	app.Press("id:add")
	app.WaitFor("text:/copy.js/", wait)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the copy stays: %v", err)
	}
}

// TestFilterFullLog filters a full log of a talkative Worker, 5 MB of lines: every event that comes and every letter typed filters it again, once and not once for each row.
func TestFilterFullLog(t *testing.T) {
	line := strings.Repeat("payload ", 125)
	event := func(path string) string {
		return `{"outcome":"ok","event":{"request":{"url":"https://a.example.com/` + path + `","method":"GET"},"response":{"status":200}},"logs":[{"level":"log","message":["` + strings.Repeat(line+`","`, 9) + line + `the end"]}],"exceptions":[]}`
	}
	l := &link{messages: make(chan string, 500)}
	for i := range 499 {
		l.messages <- event(strconv.Itoa(i))
	}
	app := show(t, wire{cftest.Demo(), links(l)}.session(), 900, desktop)
	open(t, app, "acme-api", "logs")
	app.WaitFor("text:GET a.example.com/498", 20*time.Second)
	began := time.Now()
	app.Type("id:search", "the end")
	l.messages <- event("last")
	app.WaitFor("text:GET a.example.com/last", 20*time.Second)
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("filtering took %v", took)
	}
}
