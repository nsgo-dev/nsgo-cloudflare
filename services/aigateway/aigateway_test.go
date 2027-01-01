package aigateway_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait     = 5 * time.Second
	gateways = "/accounts/{account}/ai-gateway/gateways"
)

// server is what a view's session comes from: a cftest.Server, or one that is late.
type server interface{ Session() *session.Session }

func start(t *testing.T, s server, width core.Points, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return aigateway.View{Session: s.Session(), AccountID: cftest.AccountID} },
		nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Dark: dark}))
}

// open starts the view on the gateway called id.
func open(t *testing.T, s server, width core.Points, id string) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, false)
	app.WaitFor("id:gateway-"+id, wait)
	app.Press("id:gateway-" + id)
	app.WaitFor("id:gateway-page", wait)
	app.WaitForGone("id:loading", wait)
	return app
}

func TestClient(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	ctx := t.Context()
	made, err := c.Create(ctx, "new", aigateway.Settings{CacheTTL: 60, CollectLogs: true})
	if err != nil || made.ID != "new" || made.CacheTTL != 60 || !made.Authentication || made.RateLimit != 0 {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if _, err := c.Create(ctx, "new", aigateway.Settings{}); err == nil {
		t.Fatal("two gateways can have one name")
	}
	list, err := c.Gateways(ctx)
	if err != nil || len(list) != 5 || !slices.IsSortedFunc(list, func(a, b aigateway.Gateway) int { return strings.Compare(a.ID, b.ID) }) {
		t.Fatalf("Gateways = %+v, %v", list, err)
	}
	if err := c.Delete(ctx, "new"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Gateway(ctx, "new"); err == nil {
		t.Fatal("a deleted gateway is still there")
	}
	if err := c.Delete(ctx, "new"); err != nil {
		t.Fatalf("Delete of a gateway that is gone = %v", err)
	}
}

// TestUpdateKeeps sends back the settings Settings does not have, which the API would put back to their defaults.
// TestTimes reads both forms of a gateway's times, and shows a gateway whose time has neither.
func TestTimes(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/ai-gateway/gateways", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{
			{"id": "a", "created_at": "2026-12-25 01:38:33", "modified_at": "2026-12-25T01:38:33Z"},
			{"id": "b", "created_at": "yesterday", "modified_at": nil},
		})
	})
	list, err := aigateway.NewClient(s.Session(), cftest.AccountID).Gateways(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatalf("Gateways = %+v, %v", list, err)
	}
	at := time.Date(2026, 12, 25, 1, 38, 33, 0, time.UTC)
	if !list[0].Created.Equal(at) || !list[0].Modified.Equal(at) || !list[1].Created.IsZero() || !list[1].Modified.IsZero() {
		t.Fatalf("the times are %+v", list)
	}
}

func TestUpdateKeeps(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	var raw map[string]any
	get := func() {
		if err := s.Session().JSON(t.Context(), http.MethodGet, "accounts/"+cftest.AccountID+"/ai-gateway/gateways/production", nil, nil, &raw); err != nil {
			t.Fatal(err)
		}
	}
	changed, err := c.Update(t.Context(), "production", aigateway.Settings{RateLimit: 5, RateInterval: 3600})
	if err != nil || changed.CacheTTL != 0 || changed.RateLimit != 5 || changed.RateSliding || changed.CollectLogs || !changed.Authentication {
		t.Fatalf("Update = %+v, %v", changed, err)
	}
	if get(); fmt.Sprint(raw["retry_max_attempts"]) != "3" {
		t.Fatalf("Update lost the retries: %v", raw)
	}
	if changed, err := c.Update(t.Context(), "support-bot", aigateway.Settings{Authentication: true}); err != nil || !changed.Authentication {
		t.Fatalf("Update = %+v, %v", changed, err)
	}
}

// TestBusyGateway reads on from the logs that show, however many came since: by page alone the next one would bring newer logs under the older, and the one after it nothing new.
func TestBusyGateway(t *testing.T) {
	s := cftest.Demo()
	began := time.Now().UTC().Truncate(time.Second)
	entry := func(id string, at time.Time) map[string]any {
		return map[string]any{"id": id, "created_at": at, "provider": "openai", "model": "gpt-5", "success": true, "status_code": 200}
	}
	var logs []map[string]any
	for i := range 120 {
		logs = append(logs, entry(fmt.Sprintf("old-%03d", i), began.Add(-time.Duration(i)*time.Second)))
	}
	var now atomic.Value
	now.Store(logs)
	s.Handle("GET "+gateways+"/{id}/logs", func(r *cftest.Request) cftest.Response {
		until, err := time.Parse(time.RFC3339, r.URL.Query().Get("end_date"))
		return cftest.Page(r, slices.DeleteFunc(slices.Clone(now.Load().([]map[string]any)), func(l map[string]any) bool { return err == nil && l["created_at"].(time.Time).After(until) }))
	})
	app := open(t, s, 900, "production")
	app.WaitFor("id:log-old-000", wait)
	var newer []map[string]any
	for i := range 100 {
		newer = append(newer, entry(fmt.Sprintf("new-%03d", i), began.Add(time.Duration(200-i)*time.Second)))
	}
	now.Store(append(newer, logs...))
	for i := 0; i < 5 && !app.Exists("id:log-old-119"); i++ {
		app.Scroll("id:log", 5000)
		app.Advance(time.Second)
	}
	if !app.Exists("id:log-old-119") {
		t.Fatal("the oldest log is out of reach")
	}
}

func TestLogs(t *testing.T) {
	c := aigateway.NewClient(cftest.Demo().Session(), cftest.AccountID)
	ctx := t.Context()
	seen := map[string]bool{}
	pages := 0
	for page := 1; page != 0; pages++ {
		got, err := c.Logs(ctx, "production", aigateway.LogQuery{Page: page})
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range got.Logs {
			seen[l.ID] = true
		}
		page = got.Next
	}
	if len(seen) != 130 || pages != 3 {
		t.Fatalf("%d logs on %d pages", len(seen), pages)
	}
	no, yes := false, true
	failed, err := c.Logs(ctx, "production", aigateway.LogQuery{Provider: "openai", Success: &no})
	if err != nil || len(failed.Logs) == 0 {
		t.Fatalf("Logs = %+v, %v", failed, err)
	}
	for _, l := range failed.Logs {
		if l.Success || l.Provider != "openai" || l.Status != 429 || l.TokensIn != 0 {
			t.Fatalf("a failed log is %+v", l)
		}
	}
	body, err := c.ResponseBody(ctx, "production", failed.Logs[0].ID)
	if err != nil || !json.Valid(body.Data) || body.ContentType != "application/json" {
		t.Fatalf("ResponseBody = %+v, %v", body, err)
	}
	cached, err := c.Logs(ctx, "production", aigateway.LogQuery{Cached: &yes})
	if err != nil || len(cached.Logs) == 0 || !cached.Logs[0].Cached || cached.Logs[0].Duration != 14*time.Millisecond {
		t.Fatalf("Logs = %+v, %v", cached, err)
	}
	if body, err := c.RequestBody(ctx, "production", "no such log"); err != nil || len(body.Data) != 0 {
		t.Fatalf("RequestBody = %+v, %v", body, err)
	}
}

func TestURLs(t *testing.T) {
	c := aigateway.NewClient(cftest.Demo().Session(), "abc")
	for got, want := range map[string]string{
		c.ProviderURL("my gateway", "openai"): "https://gateway.ai.cloudflare.com/v1/abc/my%20gateway/openai",
		c.CompatURL("main"):                   "https://gateway.ai.cloudflare.com/v1/abc/main/compat",
		c.RESTURL():                           "https://api.cloudflare.com/client/v4/accounts/abc/ai/v1",
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	for name, want := range map[string]bool{"": false, "main": true, "a/b": false, "a b": false, "Prod": false, "my.gateway": false, "网关": false, "-a": false, "a--b": false, "my_app-2": true, strings.Repeat("a", 64): true, strings.Repeat("a", 65): false} {
		if aigateway.ValidName(name) != want {
			t.Errorf("ValidName(%q) = %v", name, !want)
		}
	}
}

func TestAddGateway(t *testing.T) {
	app := start(t, cftest.Demo(), 900, false)
	app.WaitFor("id:gateway-production", wait)
	app.Press("id:add")
	if app.Enabled("id:gateway-form-submit") {
		t.Fatal("a gateway without a name can be saved")
	}
	if app.Exists("id:gateway-auth") {
		t.Fatal("a new gateway offers to go without authentication")
	}
	app.Type("id:gateway-name", "Prod")
	app.WaitFor("id:gateway-name-rule", wait)
	if app.Enabled("id:gateway-form-submit") {
		t.Fatal("a name Cloudflare refuses can be saved")
	}
	app.Clear("id:gateway-name")
	app.Type("id:gateway-name", "production")
	app.Press("id:gateway-form-submit")
	app.WaitFor("text:/already exists/", wait)
	app.Clear("id:gateway-name")
	app.Type("id:gateway-name", "checkout")
	app.Type("id:gateway-limit", "ten")
	app.WaitFor("role:alert Enter a whole number, or nothing for no limit.", wait)
	if app.Enabled("id:gateway-form-submit") {
		t.Fatal("a limit of \"ten\" can be saved")
	}
	app.Clear("id:gateway-limit")
	app.Type("id:gateway-limit", "10")
	app.Press("id:gateway-form-submit")
	app.WaitFor("id:gateway-page", wait)
	app.WaitFor("id:no-logs", wait)
}

func TestEditGateway(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 900, "support-bot")
	app.Press("id:settings")
	app.WaitFor("id:settings-page", wait)
	if app.Enabled("id:settings-save") {
		t.Fatal("settings nobody changed can be saved")
	}
	app.Press("id:gateway-logs")
	app.Press("id:gateway-auth")
	app.Press("id:settings-save")
	app.WaitForGone("id:settings-page", wait)
	g, err := aigateway.NewClient(s.Session(), cftest.AccountID).Gateway(t.Context(), "support-bot")
	if err != nil || g.CollectLogs || !g.Authentication || g.CacheTTL != 300 {
		t.Fatalf("saved %+v, %v", g, err)
	}
	app.Press("id:settings")
	app.WaitFor("id:settings-page", wait)
	if app.Exists("id:gateway-auth") {
		t.Fatal("authentication can be turned off")
	}
}

func TestDeleteGateway(t *testing.T) {
	app := open(t, cftest.Demo(), 900, "support-bot")
	app.Press("id:more")
	app.Press("id:delete")
	if app.Enabled("id:confirm-action") {
		t.Fatal("a gateway goes without its name typed")
	}
	app.Type("id:confirm-name", "support-bot")
	app.Press("id:confirm-action")
	app.WaitForGone("id:gateway-page", wait)
	app.WaitForGone("id:gateway-support-bot", wait)
	app.WaitFor("id:gateway-production", wait)
}

func TestFilters(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 900, "production")
	app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	app.Press("id:provider-filter")
	app.Press("role:option >> text:Anthropic")
	app.WaitForGone("id:log >> text:gpt-5-mini", wait)
	app.Press("id:status-filter")
	app.Press("role:option >> text:Failed")
	app.WaitFor("id:log >> text:429 >> nth=0", wait)
	app.WaitForGone("id:log >> text:Success", wait)
	// The models are those of the logs seen, found by a part of their names.
	app.Press("id:model-filter")
	app.Type("role:textbox", "GPT")
	if app.Exists("role:option >> text:GPT") || app.Exists("role:option >> text:claude-sonnet-4-5") {
		t.Fatal("the filter offers what is no model with the text in its name")
	}
	app.Press("role:option >> text:gpt-5-mini")
	app.WaitFor("id:no-match", wait)
	requests := s.Requests()
	last := requests[len(requests)-1]
	for _, want := range []string{"provider=anthropic", "success=false", "model=gpt-5-mini", "page=1"} {
		if !strings.Contains(last, want) {
			t.Errorf("asked %s without %s", last, want)
		}
	}
	app.Press("id:model-filter")
	app.Press("role:option >> text:All models")
	app.WaitFor("id:log >> text:429 >> nth=0", wait)
	// One of an older log is asked for by its whole name.
	app.Press("id:model-filter")
	app.Type("role:textbox", "gpt-3.5-turbo")
	app.Press("role:option >> text:gpt-3.5-turbo")
	app.WaitFor("id:no-match", wait)
	if last := s.Requests(); !strings.Contains(last[len(last)-1], "model=gpt-3.5-turbo") {
		t.Errorf("asked %s", last[len(last)-1])
	}
}

// TestMoreLogs loads later pages as the list scrolls, and keeps the logs it has when a page fails.
func TestMoreLogs(t *testing.T) {
	s := cftest.Demo()
	list := gateways + "/{id}/logs"
	var failing bool
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	page := func(n int) []map[string]any {
		var logs []map[string]any
		for i := range 50 {
			logs = append(logs, map[string]any{"id": fmt.Sprintf("log%d", (n-1)*49+i), "model": fmt.Sprintf("model-%d", (n-1)*49+i), "provider": "openai", "success": true, "created_at": time.Now()})
		}
		return logs
	}
	s.Handle("GET "+list, func(r *cftest.Request) cftest.Response {
		switch r.URL.Query().Get("page") {
		case "1":
			return cftest.Result(page(1))
		case "2":
			if failing {
				return cftest.Refuse(http.StatusInternalServerError, 1, "Try later")
			}
			return cftest.Result(page(2))
		}
		return cftest.Result([]any{})
	})
	if got, err := c.Logs(t.Context(), "production", aigateway.LogQuery{}); err != nil || got.Next != 2 {
		t.Fatalf("Logs = %+v, %v", got, err)
	}
	failing = true
	app := open(t, s, 900, "production")
	app.WaitFor("text:model-0", wait)
	app.Scroll("id:log", 5000)
	app.WaitFor("id:trouble", 30*time.Second)
	failing = false
	app.Press("id:try-again")
	app.WaitForGone("id:trouble", wait)
	// The list has nowhere to scroll until the next page is in it.
	app.WaitFor("text:model-50", wait)
	app.Scroll("id:log", 5000)
	app.WaitFor("text:model-98", wait)
}

func TestLogDetail(t *testing.T) {
	app := open(t, cftest.Demo(), 1000, "production")
	app.Press("id:log >> text:gpt-5-mini >> nth=0")
	app.WaitFor("text:/Where is order 1042/", wait)
	app.WaitFor("text:/out for delivery today/", wait)
	app.WaitFor(`text:/"team":"checkout"/`, wait)
	app.Press("id:save-response")
	if len(app.Saves) != 1 || !strings.HasSuffix(app.Saves[0].Name, ".json") || !json.Valid(app.Saves[0].Data) {
		t.Fatalf("saved %+v", app.Saves)
	}
}

// TestLongBody shows the start of a body too long to lay out, and says so.
func TestLongBody(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+gateways+"/{id}/logs/{log}/response", func(*cftest.Request) cftest.Response {
		return cftest.Raw("text/event-stream", []byte(strings.Repeat("data: 流\n", 10_000)))
	})
	s.Handle("GET "+gateways+"/{id}/logs/{log}/request", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusNotFound, 7002, "Not Found")
	})
	app := open(t, s, 390, "production")
	app.Press("id:log >> text:gpt-5-mini >> nth=0")
	app.WaitFor("id:response-cut", wait)
	app.WaitFor("id:request >> id:not-stored", wait)
}

func TestEndpoints(t *testing.T) {
	app := open(t, cftest.Demo(), 900, "production")
	app.Press("text:Endpoints")
	app.WaitFor("id:url-token-header", wait)
	app.Press("id:url-openai >> role:button")
	if want := "https://gateway.ai.cloudflare.com/v1/" + cftest.AccountID + "/production/openai"; app.Clipboard != want {
		t.Fatalf("copied %q, want %q", app.Clipboard, want)
	}
}

func TestEmpty(t *testing.T) {
	t.Run("logs off", func(t *testing.T) {
		app := open(t, cftest.Demo(), 900, "experiments")
		app.WaitFor("id:logs-off", wait)
		if app.Exists("id:model-filter") {
			t.Fatal("no logs can be filtered")
		}
	})
	t.Run("no gateways", func(t *testing.T) {
		s := cftest.New()
		s.Handle("GET "+gateways, func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		})
		app := start(t, s, 900, false)
		app.WaitFor("text:/lacks the permission/", wait)
		s.Handle("GET "+gateways, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
		app.Press("id:retry")
		app.WaitFor("id:empty", wait)
	})
}

func TestPhone(t *testing.T) {
	app := open(t, cftest.Demo(), 390, "production")
	app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	app.Press("id:log >> text:gpt-5-mini >> nth=0")
	app.WaitFor("id:facts", wait)
	app.WaitFor("text:/out for delivery today/", wait)
}

// TestEditKeepsNewer saves what the user changed, not the older settings the page shows beside it.
func TestEditKeepsNewer(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	app := open(t, s, 900, "support-bot")
	meanwhile := aigateway.Settings{CacheTTL: 3600, RateLimit: 20, RateInterval: 60, RateSliding: true, CollectLogs: true}
	if _, err := c.Update(t.Context(), "support-bot", meanwhile); err != nil {
		t.Fatal(err)
	}
	app.Press("id:settings")
	app.WaitFor("id:settings-page", wait)
	app.Press("id:gateway-logs")
	app.Press("id:settings-save")
	app.WaitForGone("id:settings-page", wait)
	want := meanwhile
	want.CollectLogs = false
	if g, err := c.Gateway(t.Context(), "support-bot"); err != nil || g.Settings != want {
		t.Fatalf("saved %+v, %v; want %+v", g.Settings, err, want)
	}

	if _, err := c.Update(t.Context(), "support-bot", aigateway.Settings{RateLimit: 7, RateInterval: 60}); err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:settings")
	app.WaitFor("id:settings-page", wait)
	if got := app.Find("id:gateway-limit").Text; got != "7" {
		t.Fatalf("after Refresh the limit is %q", got)
	}
}

// TestOldName edits a gateway whose name is from before Cloudflare's rule.
func TestOldName(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+gateways, func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": "My.Gateway", "collect_logs": true, "authentication": true}})
	})
	app := open(t, s, 900, "My.Gateway")
	app.Press("id:settings")
	app.WaitFor("id:settings-page", wait)
	app.Press("id:gateway-logs")
	if !app.Enabled("id:settings-save") {
		t.Fatal("it cannot be saved")
	}
}

// TestRefreshEmpty keeps saying why there are no logs while it asks again.
func TestRefreshEmpty(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 900, "experiments")
	app.WaitFor("id:logs-off", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	release := make(chan struct{})
	s.Handle("GET "+gateways+"/{id}/logs", func(r *cftest.Request) cftest.Response { <-release; return cftest.Page(r, []any{}) })
	app.Press("id:refresh")
	app.Advance(time.Second)
	off := app.Exists("id:logs-off")
	close(release)
	if !off {
		t.Fatal("a refresh without filters says that no logs match")
	}
}

func TestDeleteDefault(t *testing.T) {
	app := open(t, cftest.Demo(), 900, "default")
	app.Press("id:more")
	app.Press("id:delete")
	app.WaitFor("text:/makes it again/", wait)
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	app := start(t, cftest.Demo(), 1000, false)
	app.WaitFor("id:gateway-production", wait)
	app.Screenshot("gateways")
	app.Press("id:add")
	app.Type("id:gateway-name", "checkout")
	app.Type("id:gateway-limit", "100")
	app.Advance(time.Second)
	app.Screenshot("add")
	app.Clear("id:gateway-name")
	app.Type("id:gateway-name", "Prod")
	app.Advance(time.Second)
	app.Screenshot("add-refused")

	logs := open(t, cftest.Demo(), 1000, "production")
	logs.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	logs.Screenshot("logs")
	logs.Press("id:model-filter")
	logs.Advance(time.Second)
	logs.Screenshot("models")
	logs.Press("role:option >> text:All models")
	logs.Press("id:log >> text:gpt-5-mini >> nth=0")
	logs.WaitFor("text:/out for delivery today/", wait)
	logs.Advance(time.Second)
	logs.Screenshot("log")

	urls := open(t, cftest.Demo(), 1000, "production")
	urls.Press("text:Endpoints")
	urls.WaitFor("id:url-openai", wait)
	urls.Advance(time.Second)
	urls.Screenshot("endpoints")

	off := open(t, cftest.Demo(), 1000, "experiments")
	off.WaitFor("id:logs-off", wait)
	off.Screenshot("logs-off")

	phone := start(t, cftest.Demo(), 390, false)
	phone.WaitFor("id:gateway-production", wait)
	phone.Screenshot("gateways-phone")
	phone.Press("id:gateway-production")
	phone.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	phone.Advance(time.Second)
	phone.Screenshot("logs-phone")
	phone.Press("id:log >> text:gpt-5-mini >> nth=0")
	phone.WaitFor("text:/out for delivery today/", wait)
	phone.Advance(time.Second)
	phone.Screenshot("log-phone")

	remove := open(t, cftest.Demo(), 1000, "support-bot")
	remove.Press("id:more")
	remove.Press("id:delete")
	remove.Advance(time.Second)
	remove.Screenshot("delete")

	narrow := open(t, cftest.Demo(), 390, "production")
	narrow.Press("text:Endpoints")
	narrow.WaitFor("id:url-openai", wait)
	narrow.Advance(time.Second)
	narrow.Screenshot("endpoints-phone")

	dark := start(t, cftest.Demo(), 1000, true)
	dark.WaitFor("id:gateway-production", wait)
	dark.Press("id:gateway-production")
	dark.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	dark.Advance(time.Second)
	dark.Screenshot("logs-dark")
}

// TestMoreLogsAfterRefresh asks for the next page again when the list was refreshed after that page failed, or while it was on its way: the same logs are no new end for the list to reach.
func TestMoreLogsAfterRefresh(t *testing.T) {
	for _, state := range []string{"failed", "on its way"} {
		t.Run(state, func(t *testing.T) {
			s := late.New(cftest.Demo())
			now := time.Now()
			page := func(from int) []map[string]any {
				var logs []map[string]any
				for i := from; i < from+50; i++ {
					logs = append(logs, map[string]any{"id": fmt.Sprintf("log%d", i), "model": fmt.Sprintf("model-%d", i), "provider": "openai", "success": true, "created_at": now})
				}
				return logs
			}
			var failing atomic.Bool
			failing.Store(state == "failed")
			var second *late.Answer
			s.Handle("GET "+gateways+"/{id}/logs", func(r *cftest.Request) cftest.Response {
				switch r.URL.Query().Get("page") {
				case "1":
					return cftest.Result(page(0))
				case "2":
					if failing.Load() {
						return cftest.Refuse(http.StatusInternalServerError, 1, "Try later")
					}
					return cftest.Result(page(50))
				}
				return cftest.Result([]any{})
			})
			app := nsgotest.Start(t, func(*core.Scope) core.Node { return aigateway.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 700),
				nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
			app.WaitFor("text:production", wait)
			app.Press("text:production")
			app.WaitFor("text:model-0", wait)
			if state != "failed" {
				second = s.Hold(http.MethodGet, "/logs")
			}
			app.Scroll("id:log", 5000)
			if state == "failed" {
				app.WaitFor("id:trouble", 30*time.Second)
				failing.Store(false)
			} else {
				second.Given()
			}
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			app.Press("id:refresh")
			app.WaitFor("text:model-50", 30*time.Second)
		})
	}
}

// TestUpdateUnread changes nothing when the gateway could not be read: the update replaces it whole.
func TestUpdateUnread(t *testing.T) {
	s := faulty.New(cftest.Demo())
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	s.FailNext(faulty.At(http.MethodGet, "/gateways/production"), faulty.NullResult)
	if _, err := c.Update(t.Context(), "production", aigateway.Settings{CacheTTL: 60}); err == nil {
		t.Fatal("Update replaced a gateway it had not read")
	}
}
