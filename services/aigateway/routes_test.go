package aigateway_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// dynamic returns the dynamic route of the gateway production with that name.
func dynamic(t *testing.T, c *aigateway.Client, name string) aigateway.DynamicRoute {
	t.Helper()
	list, err := c.Routes(t.Context(), "production")
	i := slices.IndexFunc(list, func(r aigateway.DynamicRoute) bool { return r.Name == name })
	if err != nil || i < 0 {
		t.Fatalf("no route %s in %+v, %v", name, list, err)
	}
	return list[i]
}

func TestRoutes(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	ctx := t.Context()
	chain := []aigateway.ChainModel{{Provider: "openai", Model: "gpt-5-mini", Timeout: 1500 * time.Millisecond, Retries: 2}, {Provider: "groq", Model: "llama", Timeout: time.Minute}}
	made, err := c.CreateRoute(ctx, "production", "night", aigateway.Chain(chain))
	if err != nil || made.Name != "night" || made.Live == "" || made.Created.IsZero() {
		t.Fatalf("CreateRoute = %+v, %v", made, err)
	}
	if got, ok := aigateway.ChainOf(made.Flow); !ok || !slices.Equal(got, chain) {
		t.Errorf("the chain came back as %+v, %v", got, ok)
	}
	next, err := c.AddRouteVersion(ctx, "production", made.ID, aigateway.Chain(chain[:1]))
	if err != nil || next.ID == "" || next.ID == made.Live {
		t.Fatalf("AddRouteVersion = %+v, %v", next, err)
	}
	if now, err := c.Route(ctx, "production", made.ID); err != nil || now.Live != made.Live || !aigateway.SameFlow(now.Flow, made.Flow) {
		t.Errorf("a version went live by itself: %+v, %v", now, err)
	}
	if err := c.Deploy(ctx, "production", made.ID, next.ID); err != nil {
		t.Fatal(err)
	}
	if now, err := c.Route(ctx, "production", made.ID); err != nil || now.Live != next.ID || !aigateway.SameFlow(now.Flow, next.Flow) {
		t.Errorf("Deploy left %+v, %v", now, err)
	}
	if err := c.RenameRoute(ctx, "production", made.ID, "late"); err != nil {
		t.Fatal(err)
	}
	dynamic(t, c, "late")
	versions, err := c.RouteVersions(ctx, "production", made.ID)
	if err != nil || len(versions) != 2 || versions[0].ID != next.ID || versions[0].Invalid {
		t.Errorf("RouteVersions = %+v, %v", versions, err)
	}
	if _, err := c.CreateRoute(ctx, "production", "odd", json.RawMessage(`[{"id":"start","type":"start","outputs":{"next":{"elementId":"nowhere"}}}]`)); err == nil {
		t.Error("a route that leads nowhere is taken")
	}
	for range 2 {
		if err := c.DeleteRoute(ctx, "production", made.ID); err != nil {
			t.Errorf("DeleteRoute = %v", err)
		}
	}
}

// TestManyRoutes reads every page of a list, and ends where one repeats.
func TestManyRoutes(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	id := dynamic(t, c, "support").ID
	for range 104 {
		if err := s.Session().JSON(t.Context(), http.MethodPost, "accounts/"+cftest.AccountID+"/ai-gateway/gateways/production/routes/"+id+"/versions", nil, map[string]any{"elements": aigateway.Chain([]aigateway.ChainModel{{Provider: "openai", Model: "m"}})}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if list, err := c.RouteVersions(t.Context(), "production", id); err != nil || len(list) != 107 {
		t.Errorf("%d versions, %v", len(list), err)
	}
	f := faulty.New(cftest.Demo())
	f.Fail(faulty.At(http.MethodGet, "/routes"), faulty.NoResult)
	if list, err := aigateway.NewClient(f.Session(), cftest.AccountID).Routes(t.Context(), "production"); err != nil || len(list) != 0 {
		t.Errorf("an answer without data gives %v, %v", list, err)
	}
}

// TestNewVersionUnknown says so when two versions cannot be told apart, rather than naming the wrong one.
func TestNewVersionUnknown(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	r := dynamic(t, c, "support")
	s.Handle("POST /accounts/{account}/ai-gateway/gateways/{id}/routes/{route}/versions", func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{}) })
	if v, err := c.AddRouteVersion(t.Context(), "production", r.ID, r.Flow); !errors.Is(err, aigateway.ErrVersionUnknown) {
		t.Errorf("AddRouteVersion = %+v, %v", v, err)
	}
}

// TestNewVersionRewritten knows the version it made though Cloudflare writes its flow in another way.
func TestNewVersionRewritten(t *testing.T) {
	s := faulty.New(cftest.Demo())
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	r := dynamic(t, c, "support")
	s.Fail(func(r *http.Request) bool {
		return r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/versions/")
	}, faulty.Rewritten(func(a map[string]any) {
		for _, e := range a["result"].(map[string]any)["elements"].([]any) {
			e.(map[string]any)["position"] = 1
		}
	}))
	flow := aigateway.Chain([]aigateway.ChainModel{{Provider: "openai", Model: "gpt-5"}})
	v, err := c.AddRouteVersion(t.Context(), "production", r.ID, flow)
	if err != nil || !aigateway.SameFlow(v.Flow, flow) {
		t.Fatalf("AddRouteVersion = %+v, %v", v, err)
	}
	if versions, err := c.RouteVersions(t.Context(), "production", r.ID); err != nil || versions[0].ID != v.ID {
		t.Errorf("it named %s, the newest is %+v, %v", v.ID, versions, err)
	}
}

// TestExitsOrder has the ways out of a step in the same order each time, shares of nearly one size too.
func TestExitsOrder(t *testing.T) {
	flow := json.RawMessage(`[{"id":"start","type":"start","outputs":{"next":{"elementId":"a"}}},{"id":"a","type":"percentage","outputs":{"33.4%":{"elementId":"end"},"33.3%":{"elementId":"end"},"33.2%":{"elementId":"end"},"33.1%":{"elementId":"end"}}},{"id":"end","type":"end","outputs":{}}]`)
	for range 50 {
		if next := aigateway.Steps(flow)[0].Next; next[0].Name != "33.1%" || next[1].Name != "33.2%" || next[2].Name != "33.3%" || next[3].Name != "33.4%" {
			t.Fatalf("the exits are %+v", next)
		}
	}
}

func TestChainOf(t *testing.T) {
	model := func(id, more, fallback string) string {
		return `{"id":"` + id + `","type":"model","properties":{"provider":"p","model":"` + id + `","timeout":1000,"retries":0` + more + `},"outputs":{"success":{"elementId":"end"},"fallback":{"elementId":"` + fallback + `"}}}`
	}
	start, end := `{"id":"start","type":"start","outputs":{"next":{"elementId":"a"}}}`, `{"id":"end","type":"end","outputs":{}}`
	flow := func(elements ...string) json.RawMessage {
		return json.RawMessage("[" + strings.Join(elements, ",") + "]")
	}
	for name, c := range map[string]struct {
		flow json.RawMessage
		want int
	}{
		"a chain":             {flow(end, model("b", "", "end"), start, model("a", "", "b")), 2},
		"a loop":              {flow(start, model("a", "", "b"), model("b", "", "a"), end), 0},
		"a field unknown":     {flow(start, model("a", `,"temperature":1`, "end"), end), 0},
		"one left over":       {flow(start, model("a", "", "end"), model("b", "", "end"), end), 0},
		"nothing":             {nil, 0},
		"null":                {json.RawMessage("null"), 0},
		"no list":             {json.RawMessage(`{"id":1}`), 0},
		"leading nowhere":     {flow(start, model("a", "", "x"), end), 0},
		"a start with no end": {flow(start), 0},
	} {
		if got, ok := aigateway.ChainOf(c.flow); len(got) != c.want && ok || ok != (c.want > 0) {
			t.Errorf("%s gives %+v, %v", name, got, ok)
		}
	}
	for _, odd := range []string{"null", "{}", `[{"id":"start","type":"start"},{}]`, `[null]`} {
		if steps := aigateway.Steps(json.RawMessage(odd)); len(steps) != 0 {
			t.Errorf("%s has the steps %+v", odd, steps)
		}
	}
	// A loop is a step once.
	if steps := aigateway.Steps(flow(start, model("a", "", "b"), model("b", "", "a"), end)); len(steps) != 2 || steps[1].Next[1] != (aigateway.Exit{Name: "fallback", To: 0}) {
		t.Errorf("a loop has the steps %+v", steps)
	}
}

// openRoutes starts the view on the dynamic routes of the gateway production.
func openRoutes(t *testing.T, s *session.Session, width core.Points) *nsgotest.App {
	t.Helper()
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return aigateway.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:gateway-production", wait)
	app.Press("id:gateway-production")
	app.WaitFor("id:tab-routes", wait)
	app.Press("id:tab-routes")
	app.WaitFor("id:route-support", wait)
	return app
}

// openRoute opens the dynamic route called name.
func openRoute(app *nsgotest.App, name string) {
	app.Press("id:route-" + name)
	app.WaitFor("id:versions", wait)
}

func TestAddRoute(t *testing.T) {
	s := cftest.Demo()
	app := openRoutes(t, s.Session(), 900)
	app.WaitFor("text:gpt-5-mini → claude-sonnet-4-5 → @cf/meta/llama-3.3-70b-instruct-fp8-fast", wait)
	app.Press("id:add-route")
	app.WaitFor("id:route-form", wait)
	if app.Enabled("id:route-save") {
		t.Fatal("an empty form can be saved")
	}
	app.Type("id:route-name", " night ")
	choose(app, "provider-1", "/^OpenAI$/")
	app.Type("id:name-1", "gpt-5-mini")
	app.Press("id:add-model")
	app.WaitFor("id:model-2", wait)
	if app.Enabled("id:route-save") {
		t.Fatal("a model without a name can be saved")
	}
	choose(app, "provider-2", "Acme Models")
	app.Type("id:name-2", "acme-small")
	app.Clear("id:timeout-2")
	app.Type("id:timeout-2", "0")
	app.WaitFor("role:alert Enter a number above 0.", wait)
	app.Clear("id:timeout-2")
	app.Type("id:timeout-2", "2.5")
	app.Press("id:up-2")
	app.WaitUntil(wait, func() bool { return !app.Enabled("id:up-2") })
	app.Press("id:route-save")
	app.WaitForGone("id:route-form", wait)
	app.WaitFor("id:route-page", wait)
	app.WaitFor("id:versions", wait)
	app.WaitFor("text:dynamic/night", wait)
	got, _ := aigateway.ChainOf(dynamic(t, aigateway.NewClient(s.Session(), cftest.AccountID), "night").Flow)
	if want := []aigateway.ChainModel{{Provider: "custom-acme-models", Model: "acme-small", Timeout: 2500 * time.Millisecond, Retries: 1}, {Provider: "openai", Model: "gpt-5-mini", Timeout: time.Minute, Retries: 1}}; !slices.Equal(got, want) {
		t.Errorf("the chain is %+v", got)
	}
	app.Press("label:Back")
	app.WaitFor("id:route-night", wait)
}

// TestGoBack makes a version from before live again.
func TestGoBack(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	before := dynamic(t, c, "support")
	versions, err := c.RouteVersions(t.Context(), "production", before.ID)
	if err != nil {
		t.Fatal(err)
	}
	app := openRoutes(t, s.Session(), 900)
	openRoute(app, "support")
	app.WaitFor("id:step-3", wait)
	app.Press("id:version-" + versions[2].ID)
	app.WaitFor("id:flow-json", wait)
	if app.Exists("id:version-page >> id:step-2") {
		t.Error("the first version has more than its model")
	}
	app.Press("id:make-live")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:version-page", wait)
	app.WaitForGone("id:step-3", wait)
	if now := dynamic(t, c, "support"); now.Live != versions[2].ID {
		t.Errorf("%s is live, not %s", now.Live, versions[2].ID)
	}
}

func TestEditRoute(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	before := dynamic(t, c, "support")
	app := openRoutes(t, s.Session(), 900)
	openRoute(app, "support")
	app.Press("id:edit-route")
	app.WaitFor("id:route-form >> id:model-3", wait)
	app.Press("id:remove-2")
	app.WaitForGone("id:model-2", wait)
	app.Press("id:deploy")
	app.Press("id:route-save")
	app.WaitForGone("id:route-form", wait)
	if now := dynamic(t, c, "support"); now.Live != before.Live {
		t.Error("the version is live though that was turned off")
	}
	versions, err := c.RouteVersions(t.Context(), "production", before.ID)
	if err != nil || len(versions) != 4 {
		t.Fatalf("%d versions, %v", len(versions), err)
	}
	app.WaitFor("id:version-"+versions[0].ID, wait)

	// A flow that is no chain is there as JSON only.
	app.Press("label:Back")
	app.WaitForGone("id:route-page", wait)
	openRoute(app, "by-plan")
	app.Press("id:edit-route")
	app.WaitFor("id:route-json", wait)
	if app.Enabled("id:as-chain") {
		t.Error("a flow with a condition is offered as a chain")
	}
	// Clear empties a field, which an editor only has for what is being typed.
	write := func(flow string) {
		app.Focus("id:route-json")
		app.Key("mod+a")
		app.Clipboard = flow
		app.Key("mod+v")
	}
	write("[\n{]")
	app.WaitFor("text:/^Line 2: /", wait)
	write(`[{"id":"start","type":"start","outputs":{"next":{"elementId":"nowhere"}}}]`)
	app.WaitForGone("id:flow-error", wait)
	app.Press("id:route-save")
	app.WaitFor("text:/Input validation error/", wait)
	app.Press("label:Back")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:route-form", wait)
}

// TestEditOddChain opens a chain that the fields would refuse as JSON, unchanged, so that leaving it asks nothing.
func TestEditOddChain(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	r := dynamic(t, c, "support")
	v, err := c.AddRouteVersion(t.Context(), "production", r.ID, aigateway.Chain([]aigateway.ChainModel{{Provider: "openai", Model: "gpt-5"}}))
	if err == nil {
		err = c.Deploy(t.Context(), "production", r.ID, v.ID)
	}
	if err != nil {
		t.Fatal(err)
	}
	app := openRoutes(t, s.Session(), 900)
	openRoute(app, "support")
	app.Press("id:edit-route")
	app.WaitFor("id:route-json", wait)
	app.Press("label:Back")
	app.WaitForGone("id:route-form", wait)
}

// TestEditRouteClash keeps a version someone else made live meanwhile, and does not make the same version twice once deploying it fails.
func TestEditRouteClash(t *testing.T) {
	s := faulty.New(cftest.Demo())
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	before := dynamic(t, c, "support")
	versions, err := c.RouteVersions(t.Context(), "production", before.ID)
	if err != nil {
		t.Fatal(err)
	}
	app := openRoutes(t, s.Session(), 900)
	openRoute(app, "support")
	app.Press("id:edit-route")
	app.WaitFor("id:route-form >> id:model-3", wait)
	app.Press("id:remove-3")
	if err := c.Deploy(t.Context(), "production", before.ID, versions[2].ID); err != nil {
		t.Fatal(err)
	}
	app.Press("id:route-save")
	app.WaitFor("text:/Someone else made another version live/", wait)
	if err := c.Deploy(t.Context(), "production", before.ID, before.Live); err != nil {
		t.Fatal(err)
	}
	s.FailNext(faulty.At(http.MethodPost, "/deployments"), faulty.Refused(http.StatusInternalServerError, 0, "Internal error"))
	app.Press("id:route-save")
	app.WaitFor("text:/Internal error/", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:route-save") })
	app.Press("id:route-save")
	app.WaitForGone("id:route-form", wait)
	after, err := c.RouteVersions(t.Context(), "production", before.ID)
	if err != nil || len(after) != 4 || dynamic(t, c, "support").Live != after[0].ID {
		t.Errorf("%d versions, %v", len(after), err)
	}
}

func TestRenameAndDeleteRoute(t *testing.T) {
	s := cftest.Demo()
	app := openRoutes(t, s.Session(), 900)
	openRoute(app, "support")
	app.Press("id:route-page >> id:more")
	app.WaitFor("id:rename", wait)
	app.Press("id:rename")
	app.WaitFor("id:rename-form", wait)
	if app.Enabled("id:rename-form-submit") {
		t.Error("the same name can be saved")
	}
	app.Type("id:rename-name", "-desk")
	app.Press("id:rename-form-submit")
	app.WaitForGone("id:rename-form", wait)
	app.WaitFor("text:dynamic/support-desk", wait)
	app.Press("id:route-page >> id:more")
	app.WaitFor("id:delete-route", wait)
	app.Press("id:delete-route")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "support-desk")
	app.Press("id:confirm-action")
	app.WaitForGone("id:route-page", wait)
	app.WaitForGone("id:route-support", wait)
	app.WaitFor("id:route-by-plan", wait)
	app.WaitForGone("id:route-support-desk", wait)
}

func TestRoutesRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/ai-gateway/gateways/{id}/routes", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := open(t, s, 900, "production")
	app.Press("id:tab-routes")
	app.WaitFor("id:failure", wait)

	none := open(t, cftest.Demo(), 900, "support-bot")
	none.Press("id:tab-routes")
	none.WaitFor("id:no-routes", wait)
}

func TestRoutesPhone(t *testing.T) {
	app := openRoutes(t, cftest.Demo().Session(), 360)
	within(t, app, 360, "route-support", "add-route")
	openRoute(app, "by-plan")
	within(t, app, 360, "edit-route")
	app.Press("label:Back")
	app.WaitForGone("id:route-page", wait)
	openRoute(app, "support")
	app.ScrollIntoView("id:versions")
	app.Press("id:versions >> role:button >> nth=2")
	app.WaitFor("id:version-time", wait)
	within(t, app, 360, "edit-version", "make-live")
	app.Press("id:version-page >> label:Back")
	app.WaitForGone("id:version-page", wait)
	app.Press("id:edit-route")
	app.WaitFor("id:route-form >> id:model-1", wait)
	within(t, app, 360, "model-1", "up-1", "down-1", "remove-1", "provider-1", "name-1", "timeout-1", "retries-1", "deploy", "written-as")
}

func TestCustomProviders(t *testing.T) {
	s := cftest.Demo()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	made, err := c.AddCustomProvider(t.Context(), "Office", "office_1", "https://ai.example.net/v1")
	if err != nil || !made.Enabled || made.Provider() != (aigateway.Provider{Slug: "custom-office_1", Name: "Office"}) {
		t.Fatalf("AddCustomProvider = %+v, %v", made, err)
	}
	if list, err := c.CustomProviders(t.Context()); err != nil || len(list) != 2 || list[0].Name != "Acme Models" || list[1] != made {
		t.Errorf("CustomProviders = %+v, %v", list, err)
	}
	for range 2 {
		if err := c.DeleteCustomProvider(t.Context(), made.ID); err != nil {
			t.Errorf("DeleteCustomProvider = %v", err)
		}
	}
	for address, want := range map[string]bool{"https://a.example.com/v1": true, "http://a.example.com": false, "https://": false, "a.example.com": false} {
		if aigateway.ValidBaseURL(address) != want {
			t.Errorf("ValidBaseURL(%s) is not %v", address, want)
		}
	}
}

// openCustoms starts the view on the account's own providers.
func openCustoms(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, false)
	app.WaitFor("id:gateway-production", wait)
	app.Press("id:more")
	app.WaitFor("id:custom-providers", wait)
	app.Press("id:custom-providers")
	app.WaitFor("id:customs", wait)
	return app
}

func TestCustomProvidersView(t *testing.T) {
	app := openCustoms(t, cftest.Demo(), 900)
	app.Press("id:add-provider")
	app.WaitFor("id:provider-form", wait)
	app.Type("id:provider-name", "Acme again")
	app.Type("id:provider-slug", "acme models")
	app.WaitFor("role:alert Use letters, digits, _ and hyphens.", wait)
	app.Clear("id:provider-slug")
	app.Type("id:provider-slug", "acme-models")
	app.WaitFor("text:/name it custom-acme-models/", wait)
	app.Type("id:provider-address", "http://ai.example.net")
	app.WaitFor("role:alert Enter an address that starts with https://.", wait)
	if app.Enabled("id:provider-form-submit") {
		t.Error("an address without TLS can be sent")
	}
	app.Clear("id:provider-address")
	app.Type("id:provider-address", "https://ai.example.net")
	app.Press("id:provider-form-submit")
	app.WaitFor("text:/already exists/", wait)
	app.Clear("id:provider-slug")
	app.Type("id:provider-slug", "acme-2")
	app.Press("id:provider-form-submit")
	app.WaitForGone("id:provider-form", wait)
	app.WaitFor("id:custom-acme-2", wait)

	app.Press("id:custom-menu-acme-models")
	app.WaitFor("id:delete-provider", wait)
	app.Press("id:delete-provider")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "Acme Models")
	app.Press("id:confirm-action")
	app.WaitForGone("id:custom-acme-models", wait)

	// Filters name it as the account does.
	app.Press("label:Back")
	app.WaitForGone("id:customs-page", wait)
	app.Press("id:gateway-production")
	app.WaitFor("id:provider-filter", wait)
	app.Press("id:provider-filter")
	app.WaitFor("role:option >> text:Acme again", wait)
}

func TestCustomProvidersPhone(t *testing.T) {
	app := openCustoms(t, cftest.Demo(), 360)
	within(t, app, 360, "add-provider", "custom-menu-acme-models")
	if label := app.Find("id:add-provider").Props.Label; label != "Add provider" {
		t.Errorf("the short button is called %q", label)
	}
	app.Press("id:add-provider")
	app.WaitFor("id:provider-form", wait)
	within(t, app, 360, "provider-name", "provider-slug", "provider-address")
}

// TestLookRoutes saves how dynamic routes and custom providers look; only a run on a platform draws.
func TestLookRoutes(t *testing.T) {
	for name, width := range map[string]core.Points{"": 1000, "-phone": 390} {
		look := func(app *nsgotest.App, picture string) {
			app.Advance(time.Second)
			app.Screenshot(picture + name)
		}
		app := openRoutes(t, cftest.Demo().Session(), width)
		look(app, "routes")
		openRoute(app, "by-plan")
		look(app, "route-steps")
		app.Press("id:edit-route")
		app.WaitFor("id:route-json", wait)
		look(app, "route-json")
		app.Press("label:Back")
		app.WaitForGone("id:route-form", wait)
		app.Press("label:Back")
		app.WaitForGone("id:route-page", wait)
		openRoute(app, "support")
		look(app, "route")
		app.Press("id:edit-route")
		app.WaitFor("id:route-form >> id:model-1", wait)
		look(app, "route-chain")
		app.Press("label:Back")
		app.WaitForGone("id:route-form", wait)
		app.ScrollIntoView("id:versions")
		app.Press("id:versions >> role:button >> nth=2")
		app.WaitFor("id:flow-json", wait)
		look(app, "route-version")

		customs := openCustoms(t, cftest.Demo(), width)
		look(customs, "providers")
		customs.Press("id:add-provider")
		customs.WaitFor("id:provider-form", wait)
		customs.Type("id:provider-name", "Office")
		customs.Type("id:provider-slug", "office")
		customs.Type("id:provider-address", "https://ai.example.net/v1")
		look(customs, "provider-add")
	}
}
