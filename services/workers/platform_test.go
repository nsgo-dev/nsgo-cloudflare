package workers_test

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

func TestForwarding(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	was, err := c.Forwarding(ctx, account, "docs-search")
	if err != nil || was.Logpush || !slices.Equal(was.Tails, []workers.TailWorker{{Name: "order-queue"}}) {
		t.Fatalf("Forwarding = %+v, %v", was, err)
	}
	before, err := c.Observability(ctx, account, "docs-search")
	if err != nil {
		t.Fatal(err)
	}
	next := []workers.TailWorker{{Name: "watcher", Namespace: "customers"}, {Name: "order-queue"}}
	if err := errors.Join(c.SetLogpush(ctx, account, "docs-search", true), c.SetTails(ctx, account, "docs-search", was.Tails, next)); err != nil {
		t.Fatal(err)
	}
	if now, err := c.Forwarding(ctx, account, "docs-search"); err != nil || !now.Logpush || !slices.Equal(now.Tails, next) {
		t.Errorf("Forwarding = %+v, %v", now, err)
	}
	if err := c.SetTails(ctx, account, "docs-search", was.Tails, nil); !errors.Is(err, workers.ErrTailsChanged) {
		t.Errorf("SetTails over another change = %v", err)
	}
	// Their order means nothing.
	slices.Reverse(next)
	if err := c.SetTails(ctx, account, "docs-search", next, nil); err != nil {
		t.Error(err)
	}
	if after, err := c.Observability(ctx, account, "docs-search"); err != nil || after.Logs.Rate != before.Logs.Rate || !slices.Equal(after.Logs.Destinations, before.Logs.Destinations) {
		t.Errorf("Observability = %+v, %v", after, err)
	}
}

func TestDestinations(t *testing.T) {
	s := cftest.Demo()
	c, ctx := workers.NewClient(s.Session()), t.Context()
	list, err := c.Destinations(ctx, account)
	if err != nil || len(list) != 2 || list[0].Name != "grafana-logs" || list[0].Failing() || !list[1].Failing() || !slices.Equal(list[0].Headers, []string{"Authorization"}) || !slices.Equal(list[0].Scripts, []string{"docs-search"}) {
		t.Fatalf("Destinations = %+v, %v", list, err)
	}
	// Turning it off sends nothing else.
	var sent []map[string]any
	s.Handle("PATCH /accounts/{account}/workers/observability/destinations/{slug}", func(r *cftest.Request) cftest.Response {
		var in map[string]any
		r.Decode(&in)
		sent = append(sent, in)
		return cftest.Result(map[string]any{"slug": "grafana-logs", "configuration": map[string]any{"headers": map[string]any{}}})
	})
	if err := c.ChangeDestination(ctx, account, list[0], "https://new.example.com/v1/logs", true, nil); !errors.Is(err, workers.ErrHeadersLost) {
		t.Errorf("a change that lost the headers = %v", err)
	}
	if err := c.ChangeDestination(ctx, account, list[1], list[1].URL, false, map[string]string{}); err != nil {
		t.Error(err)
	}
	if err := c.ChangeDestination(ctx, account, list[1], list[1].URL, false, nil); err != nil {
		t.Error(err)
	}
	if len(sent) != 3 || len(sent[2]) != 1 || sent[2]["enabled"] != false || fmt.Sprint(sent[1]["configuration"].(map[string]any)["replaceHeaders"]) != "true" {
		t.Errorf("sent %+v", sent)
	}

	c = workers.NewClient(cftest.Demo().Session())
	if err := c.AddDestination(ctx, account, "axiom", workers.TelemetryLogs, "https://otel.example.com/v1/logs", nil); err != nil {
		t.Fatal(err)
	}
	stale := list[0]
	stale.URL = "https://was.example.com"
	if err := c.ChangeDestination(ctx, account, stale, "https://next.example.com", true, nil); !errors.Is(err, workers.ErrDestinationChanged) {
		t.Errorf("a change over another = %v", err)
	}
	if err := c.ChangeDestination(ctx, account, list[0], "https://next.example.com/v1/logs", false, map[string]string{"X-Key": "k"}); err != nil {
		t.Fatal(err)
	}
	if list, err = c.Destinations(ctx, account); err != nil || len(list) != 3 || list[1].Enabled || list[1].URL != "https://next.example.com/v1/logs" || !slices.Equal(list[1].Headers, []string{"X-Key"}) {
		t.Errorf("Destinations = %+v, %v", list, err)
	}
	for range 2 {
		if err := c.DeleteDestination(ctx, account, "axiom"); err != nil {
			t.Error(err)
		}
	}
}

func TestDispatch(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	if made, err := c.CreateDispatchNamespace(ctx, account, "shops", true); err != nil || made.Name != "shops" || !made.Trusted {
		t.Fatalf("CreateDispatchNamespace = %+v, %v", made, err)
	}
	list, err := c.DispatchNamespaces(ctx, account)
	if err != nil || len(list) != 3 || list[0].Name != "customers" || list[0].Scripts != 3 {
		t.Fatalf("DispatchNamespaces = %+v, %v", list, err)
	}
	if err := c.DeleteDispatchNamespace(ctx, account, "customers"); err == nil {
		t.Error("a namespace with Workers is deleted")
	}
	scripts, err := c.DispatchScripts(ctx, account, "customers")
	if err != nil || len(scripts) != 3 || scripts[0].Name != "harbor-cycles" || scripts[0].Modified.IsZero() {
		t.Fatalf("DispatchScripts = %+v, %v", scripts, err)
	}
	for range 2 {
		for _, one := range scripts {
			if err := c.DeleteDispatchScript(ctx, account, "customers", one.Name); err != nil {
				t.Error(err)
			}
		}
		if err := c.DeleteDispatchNamespace(ctx, account, "customers"); err != nil {
			t.Error(err)
		}
	}
}

func TestTailWorkersFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:tail-workers", wait)
	app.ScrollIntoView("id:tail-workers")
	app.Press("id:tail-workers")
	app.WaitFor("id:tail-order-queue", wait)
	if app.Exists("id:tail-auth") {
		t.Error("a Worker without a tail handler is offered")
	}
	if app.Enabled("id:tails-submit") {
		t.Error("nothing changed, and it can be saved")
	}
	app.Press("id:tail-order-queue")
	app.Press("id:tails-submit")
	app.WaitForGone("id:tails", wait)
	app.WaitFor("id:tail-workers >> text:order-queue", wait)
	app.ScrollIntoView("id:logpush")
	app.Press("id:logpush")
	app.WaitUntil(wait, func() bool { return app.Find("id:logpush").Props.Checked })
	got, err := workers.NewClient(s.Session()).Forwarding(t.Context(), account, "acme-api")
	if err != nil || !got.Logpush || len(got.Tails) != 1 {
		t.Errorf("Forwarding = %+v, %v", got, err)
	}
}

// TestTailsLost loads the Tail Workers again once a change whose answer was lost is given up.
func TestTailsLost(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := show(t, s.Session(), 900, desktop)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:tail-workers", wait)
	app.ScrollIntoView("id:tail-workers")
	app.Press("id:tail-workers")
	app.WaitFor("id:tail-order-queue", wait)
	app.Press("id:tail-order-queue")
	s.FailNext(faulty.At(http.MethodPatch, "/script-settings"), faulty.Lost)
	app.Press("id:tails-submit")
	app.WaitUntil(wait, func() bool {
		got, err := workers.NewClient(s.Session()).Forwarding(t.Context(), account, "acme-api")
		return err == nil && len(got.Tails) == 1 && app.Enabled("id:tails-submit")
	})
	app.Press("id:tails-cancel")
	app.WaitForGone("id:tails", wait)
	app.WaitFor("id:tail-workers >> text:order-queue", wait)
}

// TestLogpushLate keeps the Tail Workers chosen while Logpush was being turned on.
func TestLogpushLate(t *testing.T) {
	s := late.New(cftest.Demo())
	app := show(t, s.Session(), 900, desktop)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:logpush", wait)
	app.ScrollIntoView("id:logpush")
	old := s.Hold(http.MethodPatch, "/script-settings")
	app.Press("id:logpush")
	old.Given()
	app.Press("id:tail-workers")
	app.WaitFor("id:tail-order-queue", wait)
	app.Press("id:tail-order-queue")
	app.Press("id:tails-submit")
	app.WaitForGone("id:tails", wait)
	app.WaitFor("id:tail-workers >> text:order-queue", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	old.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:logpush") })
	if !app.Find("id:logpush").Props.Checked || !app.Exists("id:tail-workers >> text:order-queue") {
		t.Error("the Tail Workers are those of before")
	}
}

// openMenu opens the page that item of the first page's menu leads to.
func openMenu(t *testing.T, app *nsgotest.App, item string) {
	t.Helper()
	app.WaitFor("id:script-acme-api", wait)
	app.Press("id:more")
	app.WaitFor("id:"+item, wait)
	app.Press("id:" + item)
}

func TestDestinationsFlow(t *testing.T) {
	const secret = "Bearer very-secret"
	s := cftest.Demo()
	app := start(t, s, 900)
	openMenu(t, app, "destinations")
	app.WaitFor("id:destination-honeycomb-traces >> text:Failed", wait)
	app.WaitFor("id:destination-grafana-logs >> text:/^Sent /", wait)
	app.Press("id:add-destination")
	app.WaitFor("id:destination-form", wait)
	app.Type("id:destination-name", "Axiom")
	app.WaitFor("role:alert Use two or more lowercase letters and digits, with hyphens between them.", wait)
	app.Clear("id:destination-name")
	app.Type("id:destination-name", "axiom-logs")
	app.Press("id:kind-logs")
	app.Type("id:destination-url", "otel.example.com")
	if app.Enabled("id:destination-form-submit") {
		t.Error("an address without a scheme can be sent")
	}
	app.Clear("id:destination-url")
	app.Type("id:destination-url", "https://otel.example.com/v1/logs")
	app.Type("id:header-value-1", secret)
	app.Press("id:add-header")
	app.WaitFor("id:header-name-2", wait)
	if app.Enabled("id:destination-form-submit") {
		t.Error("an empty header can be sent")
	}
	app.Press("id:remove-header-2")
	app.WaitForGone("id:header-name-2", wait)
	app.Press("id:destination-form-submit")
	app.WaitForGone("id:destination-form", wait)
	app.WaitFor("id:destination-axiom-logs", wait)
	app.WaitFor("id:destination-axiom-logs >> text:Logs", wait)

	// It turns off without a word of the headers.
	app.Press("id:destination-axiom-logs")
	app.WaitFor("id:destination-on", wait)
	if app.Exists("id:header-value-1") || app.Exists("id:header-value-3") {
		t.Error("the headers are asked for again")
	}
	app.Press("id:destination-on")
	app.Press("id:destination-form-submit")
	app.WaitForGone("id:destination-form", wait)
	app.WaitFor("id:destination-axiom-logs >> text:Off", wait)
	app.Press("id:destination-axiom-logs >> id:delete-destination")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:destination-axiom-logs", wait)
	for _, r := range s.Requests() {
		if strings.Contains(r, "secret") {
			t.Errorf("the header is in the address %s", r)
		}
	}
}

// TestDestinationHeadersLost lets the headers be sent again after a change that lost them, and says why deliveries fail.
func TestDestinationHeadersLost(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := show(t, s.Session(), 900, desktop)
	openMenu(t, app, "destinations")
	app.WaitFor("id:destination-honeycomb-traces", wait)
	app.Press("id:destination-honeycomb-traces")
	app.WaitFor("id:destination-problem >> text:/401 Unauthorized/", wait)
	app.Type("id:destination-url", "/new")
	// What the server keeps has lost them too.
	lost := func(d map[string]any) { d["configuration"].(map[string]any)["headers"] = map[string]any{} }
	drop := s.Fail(func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/destinations/honeycomb-traces") }, faulty.Rewritten(func(a map[string]any) {
		if d := a["result"].(map[string]any); strings.HasSuffix(d["configuration"].(map[string]any)["url"].(string), "/new") {
			lost(d)
		}
	}))
	app.Press("id:destination-form-submit")
	app.WaitFor("text:/did not keep the headers/", wait)
	app.Press("id:replace-headers")
	app.WaitFor("id:header-value-1", wait)
	app.Type("id:header-value-1", "Bearer demo")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:destination-form-submit") })
	app.Press("id:destination-form-submit")
	app.WaitForGone("id:destination-form", wait)
	drop.Stop()
	list, err := workers.NewClient(s.Session()).Destinations(t.Context(), account)
	if err != nil || list[1].URL != "https://honeycomb.example.net/v1/traces/new" || !slices.Equal(list[1].Headers, []string{"Authorization"}) {
		t.Errorf("Destinations = %+v, %v", list, err)
	}
}

// TestDestinationHeadersKept does not take the credentials of a destination away for a value that was not typed yet, and does when the header's name is cleared.
func TestDestinationHeadersKept(t *testing.T) {
	s := cftest.Demo()
	app := show(t, s.Session(), 900, desktop)
	openMenu(t, app, "destinations")
	app.WaitFor("id:destination-grafana-logs", wait)
	app.Press("id:destination-grafana-logs")
	app.WaitFor("id:replace-headers", wait)
	app.Press("id:replace-headers")
	app.WaitFor("id:header-name-1", wait)
	if app.Enabled("id:destination-form-submit") {
		t.Fatal("a header without its value can be sent")
	}
	app.Clear("id:header-name-1")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:destination-form-submit") })
	app.Press("id:destination-form-submit")
	app.WaitForGone("id:destination-form", wait)
	list, err := workers.NewClient(s.Session()).Destinations(t.Context(), account)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(list, func(d workers.Destination) bool { return d.Slug == "grafana-logs" }); i < 0 || len(list[i].Headers) != 0 {
		t.Errorf("Destinations = %+v", list)
	}
}

func TestDestinationsRefused(t *testing.T) {
	s := faulty.New(cftest.Demo())
	stop := s.Fail(faulty.At(http.MethodGet, "/destinations"), faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	app := show(t, s.Session(), 900, desktop)
	openMenu(t, app, "destinations")
	app.WaitFor("text:/Workers Observability: Edit/", wait)
	stop.Stop()
	app.Press("id:retry")
	app.WaitFor("id:destination-grafana-logs", wait)
}

func TestDispatchFlow(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	openMenu(t, app, "dispatch-namespaces")
	app.WaitFor("id:namespace-staging >> text:Trusted", wait)
	app.Press("id:add-namespace")
	app.WaitFor("id:namespace-form", wait)
	app.Type("id:namespace-name", "shops")
	app.Press("id:namespace-form-submit")
	app.WaitForGone("id:namespace-form", wait)
	app.WaitFor("id:namespace-shops", wait)
	app.Press("id:namespace-customers")
	app.WaitFor("id:dispatched-lee-bakery", wait)
	app.Press("id:dispatched-lee-bakery >> id:delete-dispatched")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "lee-bakery")
	app.Press("id:confirm-action")
	app.WaitForGone("id:dispatched-lee-bakery", wait)
	app.Press("id:namespace-page >> id:more")
	app.WaitFor("id:delete-namespace-full", wait)
	app.Press("label:Back")
	app.WaitForGone("id:namespace-page", wait)
	app.WaitFor("id:namespace-shops", wait)
	app.Press("id:namespace-shops")
	app.WaitFor("id:no-dispatched", wait)
	app.Press("id:namespace-page >> id:more")
	app.WaitFor("id:delete-namespace", wait)
	app.Press("id:delete-namespace")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "shops")
	app.Press("id:confirm-action")
	app.WaitForGone("id:namespace-page", wait)
	app.WaitForGone("id:namespace-shops", wait)
}

func TestPlatformPhone(t *testing.T) {
	within := func(app *nsgotest.App, ids ...string) {
		t.Helper()
		for _, id := range ids {
			v := app.Find("id:" + id)
			if f := v.WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360.5 || v.Props.Label == "" {
				t.Errorf("%s spans %v and is called %q", id, f, v.Props.Label)
			}
		}
	}
	app := start(t, cftest.Demo(), 360)
	openMenu(t, app, "destinations")
	app.WaitFor("id:destination-grafana-logs", wait)
	within(app, "add-destination", "destination-grafana-logs", "destination-grafana-logs >> id:delete-destination")
	app.Press("id:destination-grafana-logs")
	app.WaitFor("id:replace-headers", wait)
	app.Press("id:replace-headers")
	app.WaitFor("id:header-name-1", wait)
	within(app, "destination-url", "header-name-1", "header-value-1", "remove-header-1")

	app = start(t, cftest.Demo(), 360)
	openMenu(t, app, "dispatch-namespaces")
	app.WaitFor("id:namespace-customers", wait)
	within(app, "add-namespace", "namespace-customers")
	app.Press("id:namespace-customers")
	app.WaitFor("id:dispatched-lee-bakery", wait)
	within(app, "dispatched-lee-bakery >> id:delete-dispatched")
}

// TestLookPlatform saves how forwarding, destinations and dispatch namespaces look; only a run on a platform draws.
func TestLookPlatform(t *testing.T) {
	for name, width := range map[string]core.Points{"": 960, "-phone": 390} {
		look := func(app *nsgotest.App, picture string) {
			app.Advance(time.Second)
			app.Screenshot(picture + name)
		}
		app := start(t, cftest.Demo(), width)
		open(t, app, "docs-search", "overview")
		app.WaitFor("id:logpush", wait)
		app.ScrollIntoView("id:logpush")
		look(app, "forwarding")
		app.Press("id:tail-workers")
		app.WaitFor("id:tail-order-queue", wait)
		look(app, "tail-workers")

		app = start(t, cftest.Demo(), width)
		openMenu(t, app, "destinations")
		app.WaitFor("id:destination-grafana-logs", wait)
		look(app, "destinations")
		app.Press("id:add-destination")
		app.WaitFor("id:destination-form", wait)
		app.Type("id:destination-name", "axiom-traces")
		app.Type("id:destination-url", "https://otel.example.com/v1/traces")
		app.Type("id:header-value-1", "Bearer demo")
		look(app, "destination-add")
		app.Press("id:destination-form-cancel")
		app.WaitForGone("id:destination-form", wait)
		app.Press("id:destination-grafana-logs")
		app.WaitFor("id:destination-form", wait)
		look(app, "destination-edit")

		app = start(t, cftest.Demo(), width)
		openMenu(t, app, "dispatch-namespaces")
		app.WaitFor("id:namespace-customers", wait)
		look(app, "dispatch")
		app.Press("id:add-namespace")
		app.WaitFor("id:namespace-form", wait)
		app.Type("id:namespace-name", "shops")
		look(app, "dispatch-add")
		app.Press("id:namespace-form-cancel")
		app.WaitForGone("id:namespace-form", wait)
		app.Press("id:namespace-customers")
		app.WaitFor("id:dispatched-lee-bakery", wait)
		look(app, "dispatched")
	}
}
