package pages_test

import (
	"errors"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
)

type object = map[string]any

// everyBinding is a project with something of every kind in both environments, a secret, and fields and settings this package does not know.
func everyBinding() object {
	config := func() object {
		return object{
			"env_vars":      object{"MODE": object{"type": "plain_text", "value": "x"}, "KEY": object{"type": "secret_text", "value": ""}},
			"kv_namespaces": object{"KV": object{"namespace_id": "kv1"}, "KV2": object{"namespace_id": "kv2"}}, "d1_databases": object{"DB": object{"id": "db1"}},
			"r2_buckets": object{"FILES": object{"name": "files", "jurisdiction": "eu"}}, "queue_producers": object{"JOBS": object{"name": "jobs"}},
			"services":                  object{"AUTH": object{"service": "auth", "environment": "staging", "entrypoint": "Admin", "props": object{"a": 1.0}}},
			"durable_object_namespaces": object{"ROOMS": object{"namespace_id": "do1"}}, "vectorize_bindings": object{"INDEX": object{"index_name": "docs"}},
			"hyperdrive_bindings": object{"PG": object{"id": "hd1"}}, "analytics_engine_datasets": object{"EVENTS": object{"dataset": "events"}}, "ai_bindings": object{"AI": object{}},
			"browsers": object{"BROWSER": object{}}, "mtls_certificates": object{"CERT": object{"certificate_id": "c1"}}, "pipelines": object{"LATER": object{"id": "p1"}},
			"compatibility_date": "2026-01-31T00:00:00Z", "compatibility_flags": []any{"nodejs_compat"}, "always_use_latest_compatibility_date": false, "fail_open": true,
			"placement": object{"mode": ""}, "limits": object{"cpu_ms": 50.0, "later": 7.0}, "wrangler_config_hash": nil,
		}
	}
	return object{"name": "a", "deployment_configs": object{"production": config(), "preview": config()}}
}

// TestClientFunctionsSend sends exactly what changes: nothing else of the environment, whose secrets would be blanked by it, and nothing of the other environment.
func TestClientFunctionsSend(t *testing.T) {
	s := cftest.New()
	body := patched(t, s, everyBinding())
	c, ctx := pages.NewClient(s.Session()), t.Context()
	add := func(b pages.Binding) func() error {
		return func() error { return c.AddBinding(ctx, cftest.AccountID, "a", pages.Preview, b) }
	}
	set := func(b pages.Binding) func() error {
		return func() error { return c.SetBinding(ctx, cftest.AccountID, "a", pages.Preview, b) }
	}
	remove := func(name string) func() error {
		return func() error { return c.DeleteBinding(ctx, cftest.AccountID, "a", pages.Preview, name) }
	}
	run := func(to pages.RuntimeChange) func() error {
		return func() error { return c.SetRuntime(ctx, cftest.AccountID, "a", pages.Preview, to) }
	}
	variable := func(v pages.Variable) func() error {
		return func() error { return c.AddVariable(ctx, cftest.AccountID, "a", pages.Preview, v) }
	}
	for _, test := range []struct {
		name string
		do   func() error
		want object
		err  error
	}{
		{"KV", add(pages.Binding{Name: "NEW", Kind: pages.KVNamespace, Target: "n"}), object{"kv_namespaces": object{"NEW": object{"namespace_id": "n"}}}, nil},
		{"D1", add(pages.Binding{Name: "NEW", Kind: pages.D1Database, Target: "n"}), object{"d1_databases": object{"NEW": object{"id": "n"}}}, nil},
		{"R2", add(pages.Binding{Name: "NEW", Kind: pages.R2Bucket, Target: "n"}), object{"r2_buckets": object{"NEW": object{"name": "n"}}}, nil},
		{"R2 in a jurisdiction", add(pages.Binding{Name: "NEW", Kind: pages.R2Bucket, Target: "n", Jurisdiction: "eu"}), object{"r2_buckets": object{"NEW": object{"name": "n", "jurisdiction": "eu"}}}, nil},
		{"queue", add(pages.Binding{Name: "NEW", Kind: pages.Queue, Target: "n"}), object{"queue_producers": object{"NEW": object{"name": "n"}}}, nil},
		{"service", add(pages.Binding{Name: "NEW", Kind: pages.Service, Target: "n"}), object{"services": object{"NEW": object{"service": "n", "environment": "production"}}}, nil},
		{"Durable Object", add(pages.Binding{Name: "NEW", Kind: pages.DurableObject, Target: "n"}), object{"durable_object_namespaces": object{"NEW": object{"namespace_id": "n"}}}, nil},
		{"Vectorize", add(pages.Binding{Name: "NEW", Kind: pages.VectorizeIndex, Target: "n"}), object{"vectorize_bindings": object{"NEW": object{"index_name": "n"}}}, nil},
		{"Hyperdrive", add(pages.Binding{Name: "NEW", Kind: pages.Hyperdrive, Target: "n"}), object{"hyperdrive_bindings": object{"NEW": object{"id": "n"}}}, nil},
		{"Analytics Engine", add(pages.Binding{Name: "NEW", Kind: pages.AnalyticsEngine, Target: "n"}), object{"analytics_engine_datasets": object{"NEW": object{"dataset": "n"}}}, nil},
		{"AI", add(pages.Binding{Name: "NEW", Kind: pages.AI}), object{"ai_bindings": object{"NEW": object{}}}, nil},
		{"browser", add(pages.Binding{Name: "NEW", Kind: pages.Browser}), object{"browsers": object{"NEW": object{}}}, nil},
		{"certificate", add(pages.Binding{Name: "NEW", Kind: pages.Certificate, Target: "n"}), object{"mtls_certificates": object{"NEW": object{"certificate_id": "n"}}}, nil},

		{"a name of its kind", add(pages.Binding{Name: "KV", Kind: pages.KVNamespace, Target: "n"}), nil, pages.ErrBindingExists},
		{"a name of another kind", add(pages.Binding{Name: "CERT", Kind: pages.KVNamespace, Target: "n"}), nil, pages.ErrBindingExists},
		{"a secret's name", add(pages.Binding{Name: "KEY", Kind: pages.KVNamespace, Target: "n"}), nil, pages.ErrBindingExists},
		{"a variable with a binding's name", variable(pages.Variable{Name: "DB", Value: "v"}), nil, pages.ErrVariableExists},

		// A name is stored as it is sent, so a change sends the fields the package does not know too.
		{"another Worker", set(pages.Binding{Name: "AUTH", Kind: pages.Service, Target: "auth2", Entrypoint: "", Environment: "staging"}), object{"services": object{"AUTH": object{"service": "auth2", "environment": "staging", "props": object{"a": 1.0}}}}, nil},
		{"out of the jurisdiction", set(pages.Binding{Name: "FILES", Kind: pages.R2Bucket, Target: "files2"}), object{"r2_buckets": object{"FILES": object{"name": "files2"}}}, nil},
		{"a new one", set(pages.Binding{Name: "NEW", Kind: pages.Queue, Target: "n"}), object{"queue_producers": object{"NEW": object{"name": "n"}}}, nil},
		{"over another kind", set(pages.Binding{Name: "DB", Kind: pages.KVNamespace, Target: "n"}), nil, pages.ErrBindingExists},
		{"over a secret", set(pages.Binding{Name: "KEY", Kind: pages.KVNamespace, Target: "n"}), nil, pages.ErrBindingExists},

		{"delete", remove("KV"), object{"kv_namespaces": object{"KV": nil}}, nil},
		{"delete what the form does not make", remove("CERT"), object{"mtls_certificates": object{"CERT": nil}}, nil},
		{"delete a secret as a binding", remove("KEY"), nil, nil},
		{"delete what is not there", remove("NEW"), nil, nil},

		{"date", run(pages.RuntimeChange{CompatibilityDate: new("2026-02-01")}), object{"compatibility_date": "2026-02-01"}, nil},
		{"latest date", run(pages.RuntimeChange{LatestDate: new(true)}), object{"always_use_latest_compatibility_date": true}, nil},
		{"no flags", run(pages.RuntimeChange{CompatibilityFlags: new([]string(nil))}), object{"compatibility_flags": []any{}}, nil},
		{"smart", run(pages.RuntimeChange{SmartPlacement: new(true)}), object{"placement": object{"mode": "smart"}}, nil},
		{"not smart", run(pages.RuntimeChange{SmartPlacement: new(false)}), object{"placement": object{"mode": ""}}, nil},
		{"fail", run(pages.RuntimeChange{FailOpen: new(false)}), object{"fail_open": false}, nil},
		{"limit", run(pages.RuntimeChange{CPULimit: new(200 * time.Millisecond)}), object{"limits": object{"cpu_ms": 200.0, "later": 7.0}}, nil},
		// The project answers with the limit it had.
		{"no limit", run(pages.RuntimeChange{CPULimit: new(time.Duration(0))}), object{"limits": object{"later": 7.0}}, pages.ErrLimitKept},
		{"nothing", run(pages.RuntimeChange{}), nil, nil},
	} {
		*body = nil
		if err := test.do(); !errors.Is(err, test.err) {
			t.Errorf("%s: %v, want %v", test.name, err, test.err)
		}
		var want object
		if test.want != nil {
			want = object{"deployment_configs": object{"preview": test.want}}
		}
		if !reflect.DeepEqual(*body, want) {
			t.Errorf("%s sent %v, want %v", test.name, *body, want)
		}
	}
}

// functions reads the project's bindings, variables and runtime.
func functions(t *testing.T, s *cftest.Server, project string) map[pages.Environment]pages.Config {
	t.Helper()
	p, err := pages.NewClient(s.Session()).Project(t.Context(), cftest.AccountID, project)
	if err != nil {
		t.Fatal(err)
	}
	return p.Configs
}

func TestClientFunctionsRead(t *testing.T) {
	s := cftest.New()
	patched(t, s, everyBinding())
	got := functions(t, s, "a")[pages.Production]
	want := []pages.Binding{{Name: "AI", Kind: pages.AI}, {Name: "AUTH", Kind: pages.Service, Target: "auth", Entrypoint: "Admin", Environment: "staging"}, {Name: "BROWSER", Kind: pages.Browser}, {Name: "CERT", Kind: pages.Certificate, Target: "c1"},
		{Name: "DB", Kind: pages.D1Database, Target: "db1"}, {Name: "EVENTS", Kind: pages.AnalyticsEngine, Target: "events"}, {Name: "FILES", Kind: pages.R2Bucket, Target: "files", Jurisdiction: "eu"}, {Name: "INDEX", Kind: pages.VectorizeIndex, Target: "docs"},
		{Name: "JOBS", Kind: pages.Queue, Target: "jobs"}, {Name: "KV", Kind: pages.KVNamespace, Target: "kv1"}, {Name: "KV2", Kind: pages.KVNamespace, Target: "kv2"}, {Name: "PG", Kind: pages.Hyperdrive, Target: "hd1"}, {Name: "ROOMS", Kind: pages.DurableObject, Target: "do1"}}
	if !reflect.DeepEqual(got.Bindings, want) {
		t.Errorf("the bindings are %+v", got.Bindings)
	}
	if run := (pages.Runtime{CompatibilityDate: "2026-01-31", CompatibilityFlags: []string{"nodejs_compat"}, CPULimit: 50 * time.Millisecond, FailOpen: true}); !reflect.DeepEqual(got.Runtime, run) || got.FromFile {
		t.Errorf("the runtime is %+v", got.Runtime)
	}
	// Settings that are null or missing read as none.
	patched(t, s, object{"name": "a", "deployment_configs": object{"production": object{"kv_namespaces": nil, "placement": object{}, "limits": nil}, "preview": nil}})
	for env, c := range functions(t, s, "a") {
		if len(c.Bindings) != 0 || !reflect.DeepEqual(c.Runtime, pages.Runtime{}) {
			t.Errorf("an empty %s reads as %+v", env, c)
		}
	}
}

// TestClientFunctionsKeep changes the demo in every way, and finds the rest as it was after each.
func TestClientFunctionsKeep(t *testing.T) {
	s := cftest.Demo()
	c, ctx := pages.NewClient(s.Session()), t.Context()
	before := functions(t, s, "acme-docs")
	without := func(list []pages.Binding, name string) []pages.Binding {
		return slices.DeleteFunc(slices.Clone(list), func(b pages.Binding) bool { return b.Name == name })
	}
	check := func(what, name string, want ...pages.Binding) {
		t.Helper()
		now := functions(t, s, "acme-docs")
		if !reflect.DeepEqual(now[pages.Preview], before[pages.Preview]) {
			t.Errorf("%s changed the preview to %+v", what, now[pages.Preview])
		}
		was, is := before[pages.Production], now[pages.Production]
		if !reflect.DeepEqual(is.Variables, was.Variables) || !reflect.DeepEqual(without(is.Bindings, name), without(was.Bindings, name)) {
			t.Errorf("%s changed the rest to %+v", what, is)
		}
		if got := slices.DeleteFunc(slices.Clone(is.Bindings), func(b pages.Binding) bool { return b.Name != name }); !slices.Equal(got, want) {
			t.Errorf("%s left %+v", what, got)
		}
	}
	b := pages.Binding{Name: "JOBS", Kind: pages.Queue, Target: "orders"}
	if err := c.AddBinding(ctx, cftest.AccountID, "acme-docs", pages.Production, b); err != nil {
		t.Fatal(err)
	}
	check("AddBinding", "JOBS", b)
	b.Target = "emails"
	if err := c.SetBinding(ctx, cftest.AccountID, "acme-docs", pages.Production, b); err != nil {
		t.Fatal(err)
	}
	check("SetBinding", "JOBS", b)
	for range 2 {
		if err := c.DeleteBinding(ctx, cftest.AccountID, "acme-docs", pages.Production, "JOBS"); err != nil {
			t.Fatal(err)
		}
		check("DeleteBinding", "JOBS")
	}
	if err := c.SetRuntime(ctx, cftest.AccountID, "acme-docs", pages.Production, pages.RuntimeChange{CPULimit: new(time.Duration(0)), SmartPlacement: new(false)}); err != nil {
		t.Fatal(err)
	}
	check("SetRuntime", "")
	if r := functions(t, s, "acme-docs")[pages.Production].Runtime; r.CPULimit != 0 || r.Placement != "" || !slices.Equal(r.CompatibilityFlags, []string{"nodejs_compat"}) || r.CompatibilityDate != "2026-06-01" || !r.FailOpen {
		t.Errorf("the runtime is %+v", r)
	}
}

// TestClientFunctionsFile changes nothing that a Wrangler file sets.
func TestClientFunctionsFile(t *testing.T) {
	s := cftest.Demo()
	c, ctx := pages.NewClient(s.Session()), t.Context()
	for name, err := range map[string]error{
		"AddBinding":    c.AddBinding(ctx, cftest.AccountID, "acme-storefront", pages.Production, pages.Binding{Name: "AI", Kind: pages.AI}),
		"SetBinding":    c.SetBinding(ctx, cftest.AccountID, "acme-storefront", pages.Production, pages.Binding{Name: "ORDERS", Kind: pages.Queue, Target: "x"}),
		"DeleteBinding": c.DeleteBinding(ctx, cftest.AccountID, "acme-storefront", pages.Production, "ORDERS"),
		"SetRuntime":    c.SetRuntime(ctx, cftest.AccountID, "acme-storefront", pages.Production, pages.RuntimeChange{FailOpen: new(false)}),
	} {
		if !errors.Is(err, pages.ErrFromFile) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if sent(s, "PATCH") != 0 {
		t.Error("something was sent all the same")
	}
}

// addBinding opens the form for a new binding of a kind.
func addBinding(app *nsgotest.App, kind pages.BindingKind, name string) {
	app.WaitFor("id:add-binding", wait)
	app.Press("id:add-binding")
	app.WaitFor("id:binding-kind", wait)
	app.Press("id:binding-kind")
	app.Press("id:kind-" + string(kind))
	app.WaitForGone("id:kind-"+string(kind), wait)
	app.Type("id:binding-name", name)
}

func openFunctions(t *testing.T, s *cftest.Server, width core.Points, project string) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, project)
	app.WaitFor("id:tabs", wait)
	app.ScrollIntoView("id:tab-functions")
	app.Press("id:tab-functions")
	app.WaitFor("id:compatibility-date", wait)
	return app
}

func hasBinding(t *testing.T, s *cftest.Server, env pages.Environment, b pages.Binding) bool {
	t.Helper()
	return slices.Contains(functions(t, s, "acme-docs")[env].Bindings, b)
}

func TestBindingFlow(t *testing.T) {
	s := cftest.Demo()
	app := openFunctions(t, s, 900, "acme-docs")
	before := functions(t, s, "acme-docs")
	save := func() {
		t.Helper()
		app.Press("id:binding-form-submit")
		app.WaitForGone("id:binding-form", wait)
	}
	app.WaitFor("label:PROFILES, KV namespace, 0f2ac74b498b48028cb68387c421e279", wait)
	addBinding(app, pages.Queue, "SEARCH_API_KEY")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:binding-target") })
	if app.Enabled("id:binding-form-submit") {
		t.Fatal("a binding to nothing can be saved")
	}
	app.Press("id:binding-target")
	app.Press("text:orders >> nth=0")
	app.Press("id:binding-form-submit")
	app.WaitFor("text:SEARCH_API_KEY exists already.", wait)
	app.Clear("id:binding-name")
	app.Type("id:binding-name", "ORDERS")
	save()
	app.WaitFor("id:binding-ORDERS", wait)
	if !hasBinding(t, s, pages.Production, pages.Binding{Name: "ORDERS", Kind: pages.Queue, Target: "orders"}) {
		t.Error("no queue ORDERS")
	}
	addBinding(app, pages.AI, "AI2")
	save()
	app.WaitFor("id:binding-AI2", wait)

	// A change of the Worker is made without what the old one had.
	app.Press("id:binding-SEARCH")
	app.WaitFor("id:binding-edit", wait)
	app.Press("id:binding-edit")
	app.WaitFor("id:binding-form", wait)
	if app.Exists("id:binding-name") || app.Enabled("id:binding-form-submit") {
		t.Fatal("an edit takes another name, or saves nothing new")
	}
	app.WaitUntil(wait, func() bool {
		return app.Enabled("id:binding-target") && len(s.Requests()) > 0 && sent(s, "GET /accounts/"+cftest.AccountID+"/workers/scripts") > 0
	})
	app.Type("id:binding-entrypoint", "Admin")
	save()
	app.WaitUntil(wait, func() bool {
		return hasBinding(t, s, pages.Production, pages.Binding{Name: "SEARCH", Kind: pages.Service, Target: "docs-search", Entrypoint: "Admin", Environment: "production"})
	})

	// What the form does not make can still go.
	app.Press("id:binding-ORIGIN")
	app.WaitFor("id:binding-delete", wait)
	if app.Exists("id:binding-edit") {
		t.Error("a certificate can be edited")
	}
	app.Press("id:binding-delete")
	app.WaitFor("text:Delete ORIGIN?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:binding-ORIGIN", wait)

	app.Press("text:Preview")
	app.WaitForGone("id:binding-DB", wait)
	addBinding(app, pages.AnalyticsEngine, "EVENTS")
	app.Type("id:binding-target", "docs_events")
	save()
	app.WaitFor("id:binding-EVENTS", wait)
	if !hasBinding(t, s, pages.Preview, pages.Binding{Name: "EVENTS", Kind: pages.AnalyticsEngine, Target: "docs_events"}) || hasBinding(t, s, pages.Production, pages.Binding{Name: "EVENTS", Kind: pages.AnalyticsEngine, Target: "docs_events"}) {
		t.Error("the dataset is not the preview's alone")
	}
	after := functions(t, s, "acme-docs")
	for env, was := range before {
		if !reflect.DeepEqual(was.Variables, after[env].Variables) || !reflect.DeepEqual(was.Runtime, after[env].Runtime) {
			t.Errorf("the variables or the runtime of %s changed to %+v", env, after[env])
		}
	}
	for _, name := range []string{"PROFILES", "DB", "MEDIA", "AI"} {
		if !slices.ContainsFunc(after[pages.Production].Bindings, func(b pages.Binding) bool { return b.Name == name }) {
			t.Errorf("%s is gone", name)
		}
	}
}

// TestBindingTyped takes a bucket by hand where the token may not list them, and says why.
func TestBindingTyped(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/r2/buckets", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := openFunctions(t, s, 900, "acme-docs")
	addBinding(app, pages.R2Bucket, "RECORDS")
	app.WaitFor("text:/lacks the permission/", wait)
	app.Type("id:binding-target", "acme-customer-records")
	app.Type("id:binding-jurisdiction", "eu")
	app.Press("id:binding-form-submit")
	app.WaitForGone("id:binding-form", wait)
	if !hasBinding(t, s, pages.Production, pages.Binding{Name: "RECORDS", Kind: pages.R2Bucket, Target: "acme-customer-records", Jurisdiction: "eu"}) {
		t.Error("no bucket RECORDS")
	}
}

func TestRuntimeFlow(t *testing.T) {
	s := cftest.Demo()
	app := openFunctions(t, s, 900, "acme-docs")
	app.WaitFor("label:CPU limit, 50 ms", wait)
	app.Press("id:cpu-limit")
	app.WaitFor("id:runtime-form", wait)
	if app.Enabled("id:runtime-form-submit") || app.Exists("id:runtime-latest") {
		t.Fatal("nothing new can be saved, or production has the newest date")
	}
	app.Clear("id:runtime-limit")
	app.Type("id:runtime-limit", "300001")
	app.Clear("id:runtime-date")
	app.Type("id:runtime-date", "2026-13-01")
	if app.Enabled("id:runtime-form-submit") || !app.Exists("text:/From 1 to 300,000/") || !app.Exists("text:/A date up to today/") {
		t.Fatal("a limit or a date that cannot be is not refused")
	}
	app.Clear("id:runtime-limit")
	app.Clear("id:runtime-date")
	app.Type("id:runtime-date", "2026-07-01")
	app.Type("id:runtime-flags", "\nexport_commonjs_default")
	app.Press("id:runtime-smart")
	app.Press("id:runtime-fail")
	app.Press("id:fail-closed")
	app.Press("id:runtime-form-submit")
	app.WaitForGone("id:runtime-form", wait)
	app.WaitFor("label:CPU limit, The plan's own", wait)
	app.WaitFor("label:Compatibility flags, nodejs_compat, export_commonjs_default", wait)
	if r := functions(t, s, "acme-docs")[pages.Production].Runtime; !reflect.DeepEqual(r, pages.Runtime{CompatibilityDate: "2026-07-01", CompatibilityFlags: []string{"nodejs_compat", "export_commonjs_default"}}) {
		t.Errorf("the runtime is %+v", r)
	}

	// A preview may take the newest date, which it does in the demo, and needs one of its own without it.
	app.Press("text:Preview")
	app.WaitFor("label:Compatibility date, Always the latest", wait)
	app.Press("id:compatibility-date")
	app.WaitFor("id:runtime-latest", wait)
	if app.Exists("id:runtime-date") {
		t.Fatal("the newest date still asks for one")
	}
	app.Press("id:runtime-latest")
	app.WaitFor("id:runtime-date", wait)
	app.Press("id:runtime-form-submit")
	app.WaitFor("label:Compatibility date, 2026-06-01", wait)
}

// TestRuntimeRefused says in the form that a limit did not go, and what Cloudflare refused.
func TestRuntimeRefused(t *testing.T) {
	s := cftest.Demo()
	app := openFunctions(t, s, 900, "acme-docs")
	app.Press("id:cpu-limit")
	app.WaitFor("id:runtime-form", wait)
	app.Clear("id:runtime-limit")
	refuse := true
	s.Handle("PATCH /accounts/{account}/pages/projects/{project}", func(*cftest.Request) cftest.Response {
		if refuse {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result(everyBinding())
	})
	app.Press("id:runtime-form-submit")
	app.WaitFor("text:/lacks the permission/", wait)
	refuse = false
	app.Press("id:runtime-form-submit")
	app.WaitFor("text:Cloudflare kept the CPU limit.", wait)
}

// TestFunctionsFile shows what a Wrangler file sets, and changes none of it.
func TestFunctionsFile(t *testing.T) {
	app := openFunctions(t, cftest.Demo(), 900, "acme-storefront")
	app.WaitFor("id:from-file", wait)
	opens := func() bool { return app.Find("id:compatibility-date").Events.Has(nsgotest.EventPress) }
	if app.Exists("id:add-binding") || opens() {
		t.Fatal("what a file sets can be changed")
	}
	app.Press("id:binding-ORDERS")
	app.WaitFor("id:binding-close", wait)
	if app.Exists("id:binding-delete") || app.Exists("id:binding-edit") {
		t.Fatal("a binding of a file can be changed")
	}
	app.Press("id:binding-close")
	// The file is production's alone.
	app.Press("text:Preview")
	app.WaitFor("id:add-binding", wait)
	app.WaitForGone("id:from-file", wait)
	if !opens() {
		t.Fatal("what no file sets cannot be changed")
	}
}

func TestFunctionsPhone(t *testing.T) {
	app := openFunctions(t, cftest.Demo(), 360, "acme-docs")
	inside := func(ids ...string) { t.Helper(); within(t, app, 360, ids...) }
	inside("id:tab-functions", "id:functions-environment", "id:binding-PROFILES", "id:add-binding", "id:daily-limit")
	app.Press("id:binding-PROFILES")
	inside("id:binding-delete", "id:binding-edit", "id:binding-close")
	app.Press("id:binding-close")
	app.WaitForGone("id:binding-close", wait)
	addBinding(app, pages.Service, "AUTH")
	inside("id:binding-kind", "id:binding-name", "id:binding-target", "id:binding-entrypoint", "id:binding-form-submit")
	for _, label := range []string{"Type", "Name", "Worker", "Entrypoint"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %s", label)
		}
	}
	app.Press("id:binding-form-cancel")
	app.WaitForGone("id:binding-form", wait)
	app.ScrollIntoView("id:cpu-limit")
	app.Press("id:cpu-limit")
	inside("id:runtime-date", "id:runtime-flags", "id:runtime-smart", "id:runtime-form-submit")
	app.ScrollIntoView("id:runtime-fail")
	inside("id:runtime-limit", "id:runtime-fail")
	for _, label := range []string{"Compatibility date", "Smart Placement", "CPU limit in ms, with Workers Paid", "At the daily limit of Workers Free"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %s", label)
		}
	}
}

// TestLookFunctions saves how the Functions' tab and its dialogs look.
func TestLookFunctions(t *testing.T) {
	for prefix, width := range map[string]core.Points{"": 900, "phone-": 390} {
		app := openFunctions(t, cftest.Demo(), width, "acme-docs")
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(prefix + name)
		}
		shot("functions")
		app.Press("id:binding-SEARCH")
		app.WaitFor("id:binding-edit", wait)
		shot("binding")
		app.Press("id:binding-close")
		app.WaitForGone("id:binding-close", wait)
		addBinding(app, pages.R2Bucket, "FILES")
		app.WaitUntil(wait, func() bool { return app.Enabled("id:binding-target") })
		app.Press("id:binding-target")
		app.WaitFor("text:/acme-customer/", wait)
		shot("binding-choices")
		app.Press("text:/acme-customer/")
		shot("add-binding")
		app.Press("id:binding-form-cancel")
		app.WaitForGone("id:binding-form", wait)
		app.ScrollIntoView("id:cpu-limit")
		app.Press("id:cpu-limit")
		app.WaitFor("id:runtime-form", wait)
		shot("runtime")
	}
}
