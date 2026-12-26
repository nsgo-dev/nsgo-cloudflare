package workflows_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// outline is nodes in a line: types and names, with what each holds in brackets.
func outline(nodes []workflows.Node) string {
	var parts []string
	for _, n := range nodes {
		part := strings.TrimSpace(string(n.Type) + " " + n.Name + n.Condition)
		if len(n.Nodes) > 0 {
			part += "(" + outline(n.Nodes) + ")"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

func TestGraph(t *testing.T) {
	c, _ := client()
	ctx := t.Context()
	versions, err := c.Versions(ctx, account, "order-fulfilment")
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := c.Graph(ctx, account, "order-fulfilment", versions[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	const want = "step_do reserve stock; try(step_do charge card; catch(function_call notifyCustomer(step_do send confirmation); break)); parallel(step_do plan picking; step_do print label); step_wait_for_event wait for packing; " +
		"if(branch order.total > 100(loop(step_do ask for a signature; step_sleep wait a day)); branch(step_sleep let the courier collect)); function_call notifyCustomer"
	if got := outline(nodes); got != want {
		t.Fatalf("the graph is\n%s\nwant\n%s", got, want)
	}
	if r := nodes[0].Retry; r == nil || r.Limit != 5 || r.Delay != "10 seconds" || r.Timeout != "10 minutes" || r.Backoff != "exponential" {
		t.Fatalf("a step is tried again %+v", r)
	}
	if n := nodes[3]; n.Event != "order-packed" || n.Duration != "24 hours" {
		t.Fatalf("a wait is %+v", n)
	}
	if n := nodes[4].Nodes[1].Nodes[0]; n.Duration != "600000" {
		t.Fatalf("a sleep is %+v", n)
	}
	if versions, err = c.Versions(ctx, account, "onboarding"); err != nil {
		t.Fatal(err)
	}
	if nodes, err = c.Graph(ctx, account, "onboarding", versions[0].ID); err != nil || nodes != nil {
		t.Fatalf("a version without a graph has %+v, %v", nodes, err)
	}
	if _, err = c.Graph(ctx, account, "onboarding", "nothing"); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("no version: %v", err)
	}
}

// graph has a version of every workflow answered with what nodes and functions say.
func graph(s *cftest.Server, nodes, functions string) {
	s.Handle("GET /accounts/{account}/workflows/{workflow}/versions/{version}/graph", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":{"graph":{"version":1,"workflow":{"nodes":`+nodes+`,"functions":`+functions+`}}}}`))
	})
}

// TestGraphOdd reads functions that call each other and themselves, parts without anything in them, and what is new.
func TestGraphOdd(t *testing.T) {
	s := cftest.New()
	c := workflows.NewClient(s.Session())
	for nodes, want := range map[string]string{
		`null`: "",
		`[{"type":"function_call","name":"a"},{"type":"function_call","name":"a"},{"type":"function_call","name":"gone"}]`:              "function_call a(function_call b(function_call a)); function_call a; function_call gone",
		`[{"type":"start","nodes":[{"type":"step_do","name":"x","config":null}]},{"type":"block","nodes":null},{}]`:                     "step_do x",
		`[{"type":"try","try_block":null,"catch_block":null,"finally_block":{"type":"block","nodes":[{"type":"step_do","name":"y"}]}}]`: "try(finally(step_do y))",
		`[{"type":"switch","discriminant":"kind","branches":[{"condition":"\"a\"","nodes":[]},{"condition":null}]},{"type":"if"}]`:      `switch kind(branch "a"; branch); if`,
		`[{"type":"step_teleport","name":"z","nodes":[{"type":"step_sleep_until","name":"w","timestamp":"2026-12-01T09:30:00Z"}]}]`:     "step_teleport z(step_sleep_until w)",
	} {
		graph(s, nodes, `{"a":{"name":"a","nodes":[{"type":"function_call","name":"b"}]},"b":{"name":"b","nodes":[{"type":"function_call","name":"a"}]}}`)
		if got, err := c.Graph(t.Context(), account, "w", "v"); err != nil || outline(got) != want {
			t.Errorf("%s is %q, %v; want %q", nodes, outline(got), err, want)
		}
	}
}

// plan opens the steps of a workflow's current version.
func plan(app *nsgotest.App, workflow string) {
	open(app, workflow)
	press(app, "id:tab-versions")
	press(app, "id:workflow-page >> text:Current")
	press(app, "id:open-plan")
	app.WaitFor("id:plan-page", wait)
}

func TestPlan(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	plan(app, "order-fulfilment")
	app.WaitFor("id:plan", wait)
	for _, label := range []string{"reserve stock, Step · up to 5 retries", "If that fails", "In parallel", "wait for packing, Event wait · order-packed · at most 24 hours", "If order.total > 100"} {
		at := "id:plan >> label:" + label
		app.WaitFor(at, wait)
		if b := app.Find(at).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360.5 {
			t.Errorf("%s is at %+v", label, b)
		}
	}
	app.Press("id:plan >> label:In parallel >> label:Expand")
	app.WaitForGone("id:plan >> text:plan picking", wait)
	see(app, "id:plan >> text:wait for packing")
	app.Press("id:plan >> label:In parallel >> label:Expand")
	app.WaitFor("id:plan >> text:plan picking", wait)
	press(app, "id:plan-page >> label:Back")
	app.WaitFor("id:workflow-page >> text:Current", wait)
}

func TestPlanNone(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	plan(app, "onboarding")
	app.WaitFor("id:no-graph", wait)
	s.Handle("GET /accounts/{account}/workflows/{workflow}/versions/{version}/graph", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusNotFound, 10300, "workflows.api.error.version.not_found")
	})
	press(app, "id:plan-page >> id:refresh")
	see(app, "text:/version.not_found/")
}

// TestPlanWords has words for every kind of node, and shows one that is new as it is.
func TestPlanWords(t *testing.T) {
	s := cftest.Demo()
	graph(s, `[{"type":"parallel","kind":"race","nodes":[{"type":"step_sleep_until","name":"","timestamp":"soon"},{"type":"step_teleport"}]},{"type":"parallel","kind":"any"},{"type":"parallel","kind":"all_settled"},
		{"type":"switch","discriminant":"order.kind","branches":[{"condition":null,"nodes":[{"type":"break","kind":"break"}]}]},{"type":"try","finally_block":{"type":"block"}},{"type":"step_runner","name":"build","options":{"command":"make"}}]`, `null`)
	app := start(t, s, 900)
	plan(app, "order-fulfilment")
	app.WaitFor("id:plan", wait)
	texts := app.Texts()
	for _, want := range []string{"Until one ends", "Sleep · until soon", "step_teleport", "Until one succeeds", "Even if some fail", "Depending on order.kind", "Otherwise", "Leaves the loop", "Try", "In any case", "Step · make"} {
		if !slices.ContainsFunc(texts, func(s string) bool { return strings.EqualFold(s, want) }) {
			t.Errorf("no %q in %q", want, texts)
		}
	}
}

func TestLookPlan(t *testing.T) {
	for name, width := range map[string]core.Points{"plan": 900, "phone-plan": 360} {
		app := start(t, cftest.Demo(), width)
		plan(app, "order-fulfilment")
		app.WaitFor("id:plan", wait)
		app.Advance(time.Second)
		app.Screenshot(name)
	}
	app := start(t, cftest.Demo(), 360, func(e *core.Environment) { e.Locale = "zh-Hans" })
	press(app, "id:workflow-order-fulfilment")
	press(app, "id:tab-versions")
	press(app, "id:workflow-page >> text:当前")
	press(app, "id:open-plan")
	app.WaitFor("id:plan", wait)
	app.Advance(time.Second)
	app.Screenshot("chinese-plan")
}
