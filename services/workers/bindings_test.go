package workers_test

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

const settingsPath = "/accounts/" + account + "/workers/scripts/acme-api/settings"

// changes keeps what each change of a script's settings sent.
type changes struct {
	detour
	sent []map[string]json.RawMessage
}

func watch(t *testing.T, s *cftest.Server) *changes {
	w := &changes{}
	w.detour = detour{s, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/settings") {
			_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil {
				t.Error(err)
			}
			data, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(data)))
			part, err := multipart.NewReader(strings.NewReader(string(data)), params["boundary"]).NextPart()
			if err != nil || part.FormName() != "settings" {
				t.Errorf("the first part is %v, %v", part, err)
				return nil, errors.New("no settings")
			}
			one := map[string]json.RawMessage{}
			if err := json.NewDecoder(part).Decode(&one); err != nil {
				t.Error(err)
			}
			w.sent = append(w.sent, one)
		}
		return s.RoundTrip(r)
	}}
	return w
}

// bindings are those of the last change, by name.
func (w *changes) bindings(t *testing.T) map[string]string {
	t.Helper()
	if len(w.sent) == 0 {
		t.Fatal("no change was sent")
	}
	var list []json.RawMessage
	if err := json.Unmarshal(w.sent[len(w.sent)-1]["bindings"], &list); err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, raw := range list {
		var b struct{ Name string }
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		if found[b.Name] != "" {
			t.Errorf("%s is sent twice", b.Name)
		}
		found[b.Name] = string(raw)
	}
	return found
}

// TestBindings adds, changes and removes bindings. All others go back as names to inherit, never as what they hold: nobody can read a secret back, and a type this package does not know would lose what it does not show.
func TestBindings(t *testing.T) {
	s := cftest.Demo()
	w := watch(t, s)
	c, ctx := workers.NewClient(w.session()), t.Context()
	before, err := c.Settings(ctx, account, "acme-api")
	if err != nil {
		t.Fatal(err)
	}
	inherited := func(changed ...string) {
		t.Helper()
		sent := w.bindings(t)
		for _, b := range before.Bindings {
			if want := `{"name":"` + b.Name + `","type":"inherit"}`; !slices.Contains(changed, b.Name) && sent[b.Name] != want {
				t.Errorf("%s is sent as %s", b.Name, sent[b.Name])
			}
		}
		if len(w.sent[len(w.sent)-1]) != 1 {
			t.Errorf("more than the bindings is sent: %v", w.sent[len(w.sent)-1])
		}
		// Whatever changed, the Worker still has the others, with its secrets.
		now, err := c.Settings(ctx, account, "acme-api")
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range before.Bindings {
			if !slices.Contains(changed, b.Name) && !slices.Contains(now.Bindings, b) {
				t.Errorf("%s is gone", b.Name)
			}
		}
	}

	add := []workers.Binding{{Name: "HOST", Type: "plain_text", Target: `a "b" <c>`}, {Name: "FLAGS", Type: "json", Target: ` ["x", "1"] `}, {Name: "WORD", Type: "json", Target: `"on"`}, {Name: "RECORDS", Type: "r2_bucket", Target: "acme-customer-records", Jurisdiction: "eu"},
		{Name: "SEARCH", Type: "service", Target: "docs-search", Entrypoint: "Admin"}, {Name: "LOCKS", Type: "durable_object_namespace", Class: "IndexLock", Script: "docs-search"}, {Name: "LIMITER", Type: "durable_object_namespace", Class: "RateLimiter", Script: "acme-api"},
		{Name: "FLOW", Type: "workflow", Target: "order-fulfilment", Class: "OrderFulfilment", Script: "acme-api"}, {Name: "IMAGES_FLOW", Type: "workflow", Target: "image-pipeline", Class: "ImagePipeline", Script: "image-resizer"}, {Name: "DOCS", Type: "vectorize", Target: "docs"},
		{Name: "SQL", Type: "hyperdrive", Target: "h1"}, {Name: "OTHER_DB", Type: "d1", Target: "d1-id"}, {Name: "CACHE", Type: "kv_namespace", Target: "kv-id"}, {Name: "MAIL", Type: "queue", Target: "mail"}, {Name: "STATS", Type: "analytics_engine", Target: "stats"},
		{Name: "BROWSER", Type: "browser"}, {Name: "PICTURES", Type: "images"}, {Name: "META", Type: "version_metadata"}}
	if err := c.AddBindings(ctx, account, "acme-api", add...); err != nil {
		t.Fatal(err)
	}
	inherited()
	for name, want := range map[string]string{
		"HOST":        `{"name":"HOST","text":"a \"b\" \u003cc\u003e","type":"plain_text"}`,
		"FLAGS":       `{"json":["x","1"],"name":"FLAGS","type":"json"}`,
		"WORD":        `{"json":"on","name":"WORD","type":"json"}`,
		"RECORDS":     `{"bucket_name":"acme-customer-records","jurisdiction":"eu","name":"RECORDS","type":"r2_bucket"}`,
		"SEARCH":      `{"entrypoint":"Admin","name":"SEARCH","service":"docs-search","type":"service"}`,
		"LOCKS":       `{"class_name":"IndexLock","name":"LOCKS","script_name":"docs-search","type":"durable_object_namespace"}`,
		"LIMITER":     `{"class_name":"RateLimiter","name":"LIMITER","type":"durable_object_namespace"}`,
		"FLOW":        `{"class_name":"OrderFulfilment","name":"FLOW","type":"workflow","workflow_name":"order-fulfilment"}`,
		"IMAGES_FLOW": `{"name":"IMAGES_FLOW","script_name":"image-resizer","type":"workflow","workflow_name":"image-pipeline"}`,
		"DOCS":        `{"index_name":"docs","name":"DOCS","type":"vectorize"}`,
		"SQL":         `{"id":"h1","name":"SQL","type":"hyperdrive"}`,
		"OTHER_DB":    `{"database_id":"d1-id","name":"OTHER_DB","type":"d1"}`,
		"CACHE":       `{"name":"CACHE","namespace_id":"kv-id","type":"kv_namespace"}`,
		"MAIL":        `{"name":"MAIL","queue_name":"mail","type":"queue"}`,
		"STATS":       `{"dataset":"stats","name":"STATS","type":"analytics_engine"}`,
		"BROWSER":     `{"name":"BROWSER","type":"browser"}`,
		"PICTURES":    `{"name":"PICTURES","type":"images"}`,
		"META":        `{"name":"META","type":"version_metadata"}`,
	} {
		if got := w.bindings(t)[name]; got != want {
			t.Errorf("%s is sent as %s, not %s", name, got, want)
		}
	}
	now, err := c.Settings(ctx, account, "acme-api")
	if err != nil || len(now.Bindings) != len(before.Bindings)+len(add) || !slices.Contains(now.Bindings, workers.Binding{Name: "WORD", Type: "json", Target: `"on"`}) || !slices.Contains(now.Bindings, workers.Binding{Name: "FLAGS", Type: "json", Target: `["x","1"]`}) {
		t.Fatalf("Settings = %+v, %v", now, err)
	}

	if err := c.SetBindings(ctx, account, "acme-api", workers.Binding{Name: "REGION", Type: "plain_text", Target: "us"}, workers.Binding{Name: "NEW", Type: "plain_text"}); err != nil {
		t.Fatal(err)
	}
	inherited("REGION")
	if got := w.bindings(t)["NEW"]; got != `{"name":"NEW","text":"","type":"plain_text"}` {
		t.Errorf("an empty variable is sent as %s", got)
	}
	if err := c.DeleteBinding(ctx, account, "acme-api", "DB"); err != nil {
		t.Fatal(err)
	}
	inherited("REGION", "DB")
	if _, there := w.bindings(t)["DB"]; there {
		t.Error("what was deleted is sent")
	}
	n := len(w.sent)
	if err := c.DeleteBinding(ctx, account, "acme-api", "DB"); err != nil || len(w.sent) != n {
		t.Errorf("deleting what is gone: %v, %d changes", err, len(w.sent)-n)
	}
}

// TestBindingsRefused leaves the script as it is.
func TestBindingsRefused(t *testing.T) {
	s := cftest.Demo()
	w := watch(t, s)
	c, ctx := workers.NewClient(w.session()), t.Context()
	text := func(name string) workers.Binding { return workers.Binding{Name: name, Type: "plain_text", Target: "x"} }
	for _, one := range []struct {
		err, want error
	}{
		{c.AddBindings(ctx, account, "acme-api", text("REGION")), workers.ErrBindingExists},
		{c.AddBindings(ctx, account, "acme-api", text("STRIPE_SECRET")), workers.ErrBindingExists},
		{c.SetBindings(ctx, account, "acme-api", text("FINE"), text("STRIPE_SECRET")), workers.ErrSecretExists},
		{c.SetBindings(ctx, account, "acme-api", workers.Binding{Name: "KEY", Type: "secret_text", Target: "hush"}), workers.ErrBindingType},
		{c.SetBindings(ctx, account, "acme-api", workers.Binding{Name: "KEY", Type: "ratelimit"}), workers.ErrBindingType},
		{c.SetBindings(ctx, account, "acme-api", workers.Binding{Name: "KEY", Type: "json", Target: "{"}), workers.ErrBindingJSON},
	} {
		if !errors.Is(one.err, one.want) {
			t.Errorf("got %v, want %v", one.err, one.want)
		}
	}
	if len(w.sent) != 0 {
		t.Fatalf("%d changes were sent", len(w.sent))
	}
	for want, b := range map[string]workers.Binding{
		"references Worker 'nobody'":     {Name: "X", Type: "service", Target: "nobody"},
		"binding for class 'Nothing'":    {Name: "X", Type: "durable_object_namespace", Class: "Nothing"},
		"size limit":                     {Name: "X", Type: "plain_text", Target: strings.Repeat("x", 6<<10)},
		"A binding needs a name":         {Type: "ai"},
		"Service binding 'STRIPE' refer": {Name: "STRIPE", Type: "service"},
	} {
		if err := c.AddBindings(ctx, account, "acme-api", b); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("AddBindings(%+v) = %v, want %q", b, err, want)
		}
	}
	if now, err := c.Settings(ctx, account, "acme-api"); err != nil || len(now.Bindings) != 12 {
		t.Errorf("after the refusals: %+v, %v", now, err)
	}
}

// TestBindingsOfNewest keeps the bindings of the newest version, which Cloudflare looks inherited names up in, not of what the settings' own answer says.
func TestBindingsOfNewest(t *testing.T) {
	s := cftest.Demo()
	w := watch(t, s)
	c, ctx := workers.NewClient(w.session()), t.Context()
	s.Handle("GET /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"bindings": []any{map[string]any{"name": "OLD", "type": "ai"}}})
	})
	if err := c.AddBindings(ctx, account, "acme-api", workers.Binding{Name: "HOST", Type: "plain_text"}); err != nil {
		t.Fatal(err)
	}
	if got := w.bindings(t); len(got) != 13 || got["STRIPE_SECRET"] == "" || got["OLD"] != "" {
		t.Errorf("sent %v", got)
	}

	// A version that serves nothing cannot be changed.
	list, _, err := c.Versions(ctx, account, "acme-api", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Deploy(ctx, account, "acme-api", []workers.Share{{VersionID: list[1].ID, Percentage: 100}}, "", false); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{c.DeleteBinding(ctx, account, "acme-api", "DB"), c.PutSecret(ctx, account, "acme-api", "KEY", "x"), c.DeleteSecret(ctx, account, "acme-api", "STRIPE_SECRET")} {
		if !workers.NotDeployed(err) {
			t.Errorf("a change of a version that is not deployed: %v", err)
		}
	}
	if workers.NotDeployed(errors.New("other")) || workers.NotDeployed(nil) {
		t.Error("NotDeployed takes any error")
	}
}

// TestBindingsDropped says which bindings Cloudflare's answer lacks, which it drops without a word.
func TestBindingsDropped(t *testing.T) {
	s := cftest.Demo()
	c := workers.NewClient(s.Session())
	s.Handle("PATCH /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"bindings": []any{map[string]any{"name": "SIGNING", "type": "plain_text", "text": "x"}}})
	})
	err := c.AddBindings(t.Context(), account, "auth", workers.Binding{Name: "SIGNING", Type: "plain_text", Target: "x"})
	if d, ok := errors.AsType[*workers.DroppedError](err); !ok || !slices.Equal(d.Names, []string{"SIGNING_KEY"}) || !strings.Contains(err.Error(), "SIGNING_KEY") {
		t.Errorf("AddBindings = %v", err)
	}

	// An answer without a list says nothing, so the settings are asked.
	s.Handle("PATCH /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"bindings": nil})
	})
	if err := c.DeleteBinding(t.Context(), account, "acme-api", "DB"); err != nil {
		t.Errorf("DeleteBinding = %v, though the settings have the rest", err)
	}
	s.Handle("GET /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"bindings": nil})
	})
	err = c.DeleteBinding(t.Context(), account, "acme-api", "DB")
	if d, ok := errors.AsType[*workers.DroppedError](err); !ok || len(d.Names) != 11 {
		t.Errorf("DeleteBinding = %v, with nothing left", err)
	}
}

// TestBindingsUntold does not take a version whose answer has no list for one without bindings, which would delete them all.
func TestBindingsUntold(t *testing.T) {
	s := cftest.Demo()
	w := watch(t, s)
	s.Handle("GET /accounts/{account}/workers/scripts/{script}/versions/{version}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "v", "resources": map[string]any{}})
	})
	if err := workers.NewClient(w.session()).AddBindings(t.Context(), account, "acme-api", workers.Binding{Name: "NEW", Type: "ai"}); err != nil {
		t.Fatal(err)
	}
	if got := w.bindings(t); len(got) != 13 || got["STRIPE_SECRET"] != `{"name":"STRIPE_SECRET","type":"inherit"}` {
		t.Errorf("sent %v", got)
	}
	has(t, s, workers.Binding{})
}

// TestBindingsUnknown inherits types newer than this package, keeps the binding of static assets as what it is, and does not offer to write again what it knows a part of.
func TestBindingsUnknown(t *testing.T) {
	s := cftest.Demo()
	w := watch(t, s)
	c, ctx := workers.NewClient(w.session()), t.Context()
	had := []any{map[string]any{"name": "ASSETS", "type": "assets"}, map[string]any{"name": "SOON", "type": "teleporter", "place": map[string]any{"x": 1}}, map[string]any{"name": "KEY", "type": "secret_key", "format": "raw"},
		map[string]any{"name": "Q", "type": "queue", "queue_name": "jobs", "priority": 7}, map[string]any{"name": "Q2", "type": "queue", "queue_name": "jobs", "priority": nil}}
	s.Handle("GET /accounts/{account}/workers/scripts/{script}/versions/{version}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "v", "resources": map[string]any{"bindings": had}})
	})
	s.Handle("PATCH /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"bindings": append([]any{map[string]any{"name": "NEW", "type": "ai"}}, had...)})
	})
	if err := c.AddBindings(ctx, account, "auth", workers.Binding{Name: "NEW", Type: "ai"}); err != nil {
		t.Fatal(err)
	}
	got := w.bindings(t)
	if len(got) != 6 || got["ASSETS"] != `{"name":"ASSETS","type":"assets"}` {
		t.Errorf("sent %v", got)
	}
	for _, name := range []string{"SOON", "KEY", "Q", "Q2"} {
		if got[name] != `{"name":"`+name+`","type":"inherit"}` {
			t.Errorf("%s is sent as %s", name, got[name])
		}
	}
	v, err := c.Version(ctx, account, "auth", "v")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range v.Bindings {
		if b.Settable() != (b.Name == "Q2") {
			t.Errorf("Settable of %+v = %v", b, b.Settable())
		}
	}
}
