package kv_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// Without an app's languages every view speaks English.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

// start shows the demo account's namespaces in a window of width points, 900 for a desktop's.
func start(t *testing.T, s *cftest.Server, width core.Points, dark ...bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return kv.View{Session: s.Session(), AccountID: cftest.AccountID} },
		nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Dark: len(dark) > 0}))
}

// open goes to a namespace's page, and on to a key's when there is one.
func open(t *testing.T, app *nsgotest.App, namespace string, key ...string) {
	t.Helper()
	app.WaitFor("text:"+namespace, 5*time.Second)
	app.Press("text:" + namespace)
	app.WaitFor("id:count", 5*time.Second)
	for _, k := range key {
		app.Press("id:key >> text:" + k)
		app.WaitFor("id:entry-key", 5*time.Second)
	}
	app.Advance(time.Second)
}

// namespace is the ID of the demo's namespace with this title.
func namespace(t *testing.T, c *kv.Client, title string) string {
	t.Helper()
	list, err := c.Namespaces(t.Context(), cftest.AccountID)
	i := slices.IndexFunc(list, func(n kv.Namespace) bool { return n.Title == title })
	if err != nil || i < 0 {
		t.Fatalf("no namespace %s: %v, %v", title, list, err)
	}
	return list[i].ID
}

func TestNamespaces(t *testing.T) {
	c, ctx := kv.NewClient(cftest.Demo().Session()), t.Context()
	n, err := c.CreateNamespace(ctx, cftest.AccountID, "new")
	if err != nil || n.ID == "" || n.Title != "new" {
		t.Fatalf("CreateNamespace = %+v, %v", n, err)
	}
	if err := c.RenameNamespace(ctx, cftest.AccountID, n.ID, "newer"); err != nil || namespace(t, c, "newer") != n.ID {
		t.Fatalf("RenameNamespace: %v", err)
	}
	if err := c.DeleteNamespace(ctx, cftest.AccountID, n.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteNamespace(ctx, cftest.AccountID, n.ID); err != nil {
		t.Fatalf("deleting it again: %v", err)
	}
}

// TestKeyNames writes, reads, lists and deletes keys whose names would change a URL that did not escape them.
func TestKeyNames(t *testing.T) {
	s := cftest.Demo()
	c, ctx := kv.NewClient(s.Session()), t.Context()
	n, err := c.CreateNamespace(ctx, cftest.AccountID, "names")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"a b", " ", "a+b", "a#b", "a?b=c&d", "50%", "%2F", "%zz", "a/b", "/a", "a/", "a//b", "a/../b", "a/./b", "../a", "...", "こんにちは", "é🙂", "a:b;c,d@e", `"<a>\`, "tab\tline\n", strings.Repeat("k", kv.MaxKey)}
	for _, name := range names {
		e := kv.Entry{Key: kv.Key{Name: name, Metadata: json.RawMessage(`{"n":1}`)}, Value: []byte("v " + name)}
		if err := c.Put(ctx, cftest.AccountID, n.ID, e); err != nil {
			t.Fatalf("Put(%q): %v", name, err)
		}
		got, err := c.Get(ctx, cftest.AccountID, n.ID, name)
		if err != nil || string(got.Value) != "v "+name || got.Name != name || string(got.Metadata) != `{"n":1}` {
			t.Fatalf("Get(%q) = %+v, %v", name, got, err)
		}
	}
	page, err := c.List(ctx, cftest.AccountID, n.ID, kv.Query{})
	if err != nil || len(page.Keys) != len(names) {
		t.Fatalf("List has %d keys of %d, %v", len(page.Keys), len(names), err)
	}
	for _, name := range names {
		if err := c.Delete(ctx, cftest.AccountID, n.ID, name); err != nil {
			t.Fatalf("Delete(%q): %v", name, err)
		}
	}
	if page, err = c.List(ctx, cftest.AccountID, n.ID, kv.Query{}); err != nil || len(page.Keys) != 0 {
		t.Fatalf("left after deleting: %+v, %v", page, err)
	}

	before := len(s.Requests())
	for _, name := range []string{"", ".", "..", strings.Repeat("k", kv.MaxKey+1)} {
		_, get := c.Get(ctx, cftest.AccountID, n.ID, name)
		put, del := c.Put(ctx, cftest.AccountID, n.ID, kv.Entry{Key: kv.Key{Name: name}}), c.Delete(ctx, cftest.AccountID, n.ID, name)
		for _, err := range []error{get, put, del} {
			if !errors.Is(err, kv.ErrKeyName) {
				t.Errorf("%.5q is refused with %v", name, err)
			}
		}
	}
	if sent := s.Requests()[before:]; len(sent) > 0 {
		t.Fatalf("names KV cannot hold were sent: %v", sent)
	}
}

// TestSetValue keeps what a write to KV drops by itself.
func TestSetValue(t *testing.T) {
	c, ctx := kv.NewClient(cftest.Demo().Session()), t.Context()
	id := namespace(t, c, "acme-api-cache")
	const name = "rates/latest"
	old, err := c.Get(ctx, cftest.AccountID, id, name)
	if err != nil || old.Expires.IsZero() || old.Metadata == nil {
		t.Fatalf("Get = %+v, %v", old, err)
	}
	if err := c.SetValue(ctx, cftest.AccountID, id, name, []byte("new")); err != nil {
		t.Fatal(err)
	}
	got, err := c.Get(ctx, cftest.AccountID, id, name)
	if err != nil || string(got.Value) != "new" || !got.Expires.Equal(old.Expires) || string(got.Metadata) != string(old.Metadata) {
		t.Fatalf("after SetValue: %+v, %v", got, err)
	}
	if err := c.SetValue(ctx, cftest.AccountID, id, "missing", nil); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("SetValue of no key: %v", err)
	}
	// Put replaces all of it, and an empty value is one.
	if err := c.Put(ctx, cftest.AccountID, id, kv.Entry{Key: kv.Key{Name: name}, TTL: time.Hour}); err != nil {
		t.Fatal(err)
	}
	got, err = c.Get(ctx, cftest.AccountID, id, name)
	if left := time.Until(got.Expires); err != nil || len(got.Value) != 0 || got.Metadata != nil || left < 59*time.Minute || left > time.Hour {
		t.Fatalf("after Put: %+v, %v", got, err)
	}
}

func TestList(t *testing.T) {
	s := cftest.Demo()
	c, ctx := kv.NewClient(s.Session()), t.Context()
	id := namespace(t, c, "sessions")
	first, err := c.List(ctx, cftest.AccountID, id, kv.Query{Prefix: "session:"})
	if err != nil || len(first.Keys) != kv.MaxPage || first.Cursor == "" {
		t.Fatalf("the first page has %d keys, cursor %q, %v", len(first.Keys), first.Cursor, err)
	}
	last, err := c.List(ctx, cftest.AccountID, id, kv.Query{Prefix: "session:", Cursor: first.Cursor})
	if err != nil || len(last.Keys) != 240 || last.Cursor != "" || last.Keys[0].Name <= first.Keys[999].Name {
		t.Fatalf("the last page has %d keys, cursor %q, %v", len(last.Keys), last.Cursor, err)
	}
	// Deleted keys leave a page with a cursor and no keys, which is not the end.
	s.Handle("GET /accounts/{account}/storage/kv/namespaces/{ns}/keys", func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Get("cursor") == "" {
			return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":[],"result_info":{"count":0,"cursor":"next"}}`))
		}
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":[{"name":"late","metadata":{"id":12345678901234567890}}],"result_info":{"count":1,"cursor":""}}`))
	})
	page, err := c.List(ctx, cftest.AccountID, id, kv.Query{})
	if err != nil || len(page.Keys) != 1 || page.Cursor != "" || string(page.Keys[0].Metadata) != `{"id":12345678901234567890}` {
		t.Fatalf("after an empty page: %+v, %v", page, err)
	}
}

func TestDeleteAll(t *testing.T) {
	s := cftest.Demo()
	c, ctx := kv.NewClient(s.Session()), t.Context()
	id := namespace(t, c, "sessions")
	names := make([]string, 10001)
	for i := range names {
		names[i] = "x"
	}
	before := len(s.Requests())
	if failed, err := c.DeleteAll(ctx, cftest.AccountID, id, names); err != nil || len(failed) > 0 || len(s.Requests())-before != 2 {
		t.Fatalf("DeleteAll = %v, %v with %d requests", failed, err, len(s.Requests())-before)
	}
	s.Handle("POST /accounts/{account}/storage/kv/namespaces/{ns}/bulk/delete", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"successful_key_count": 1, "unsuccessful_keys": []string{"b"}})
	})
	if failed, err := c.DeleteAll(ctx, cftest.AccountID, id, []string{"a", "b"}); err != nil || !slices.Equal(failed, []string{"b"}) {
		t.Fatalf("DeleteAll = %v, %v", failed, err)
	}
}

func TestManageNamespaces(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:sessions", 5*time.Second)
	app.Press("id:create")
	app.WaitUntil(5*time.Second, func() bool { return app.Find("id:namespace-name").Focused })
	if app.Enabled("id:namespace-form-submit") {
		t.Fatal("a namespace without a name can be created")
	}
	app.Type("id:namespace-name", "sessions")
	app.Press("id:namespace-form-submit")
	app.WaitFor("id:namespace-form-error", 5*time.Second)
	app.Type("id:namespace-name", "-eu")
	app.Press("id:namespace-form-submit")
	app.WaitFor("id:namespace >> text:sessions-eu", 5*time.Second)

	app.Press("id:namespace >> text:sessions-eu")
	app.WaitFor("id:no-keys", 5*time.Second)
	app.Press("id:more")
	app.Press("id:rename")
	app.Clear("id:namespace-name")
	app.Type("id:namespace-name", "sessions-us")
	app.Press("id:namespace-form-submit")
	app.WaitForGone("id:namespace-form", 5*time.Second)
	app.WaitFor("text:sessions-us", 5*time.Second)

	app.Press("id:more")
	app.Press("id:delete-namespace")
	app.WaitFor("id:confirm-name", 5*time.Second)
	if app.Enabled("id:confirm-action") {
		t.Fatal("a namespace can be deleted without typing its name")
	}
	app.Type("id:confirm-name", "sessions-us")
	app.Press("id:confirm-action")
	app.WaitFor("id:namespace >> text:sessions", 5*time.Second)
	app.WaitForGone("id:namespace >> text:sessions-us", 5*time.Second)
}

func TestKeys(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "sessions")
	if got := app.Find("id:count").Text; !strings.Contains(got, "1,000") {
		t.Fatalf("the count says %q", got)
	}
	app.Press("id:load-more")
	app.WaitUntil(5*time.Second, func() bool { return strings.Contains(app.Find("id:count").Text, "1,240") })
	if app.Exists("id:load-more") {
		t.Fatal("there is more to load after the last page")
	}
	before := len(s.Requests())
	app.Type("id:search", "session:100")
	app.WaitUntil(2*time.Second, func() bool { return strings.HasPrefix(app.Find("id:count").Text, "1 ") })
	if sent := s.Requests()[before:]; len(sent) != 1 || !strings.Contains(sent[0], "prefix=session%3A100") {
		t.Fatalf("typing a prefix sent %v", sent)
	}
	app.Type("id:search", "zz")
	app.WaitFor("id:no-prefix", 2*time.Second)
}

func TestDeleteKeys(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "feature-flags")
	app.Press("label:Select banner")
	app.WaitFor("id:selected", 5*time.Second)
	app.Press("id:select-all")
	if got := app.Find("id:selected").Text; !strings.Contains(got, "3") {
		t.Fatalf("all selected says %q", got)
	}
	app.Press("id:clear-selection")
	app.WaitFor("id:search", 5*time.Second)
	app.Press("label:Select banner")
	app.Press("label:Select search/semantic")
	app.Press("id:delete-keys")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:key >> text:banner", 5*time.Second)
	if !app.Exists("id:key >> text:checkout/new-flow") || app.Exists("id:key >> text:search/semantic") || !app.Exists("id:search") {
		t.Fatalf("after deleting two keys: %v", app.Texts())
	}
	app.Press("id:key >> text:checkout/new-flow")
	app.WaitFor("id:entry-key", 5*time.Second)
	app.Press("id:more")
	app.Press("id:delete-key")
	app.Press("id:confirm-action")
	app.WaitFor("id:no-keys", 5*time.Second)
}

// TestSaveKeeps edits a value and finds the metadata and the expiry it had.
func TestSaveKeeps(t *testing.T) {
	s := cftest.Demo()
	c, ctx := kv.NewClient(s.Session()), t.Context()
	id := namespace(t, c, "acme-api-cache")
	const name = "https://api.example.com/v1/products?page=2&sort=name#top"
	old, err := c.Get(ctx, cftest.AccountID, id, name)
	if err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	open(t, app, "acme-api-cache", name)
	if app.Enabled("id:save") {
		t.Fatal("a key without changes can be saved")
	}
	if !app.Exists("id:kind >> text:/^JSON$/") {
		t.Fatal("JSON is not said to be it")
	}
	app.Focus("label:Value")
	app.Key("cmd+a")
	app.Type("label:Value", `{ "items": []`)
	if app.Exists("id:kind >> text:/^JSON$/") {
		t.Fatal("half an object is JSON")
	}
	app.Type("label:Value", ` }`)
	app.Press("id:save")
	app.WaitUntil(5*time.Second, func() bool { return !app.Enabled("id:save") })
	got, err := c.Get(ctx, cftest.AccountID, id, name)
	if err != nil || string(got.Value) != `{"items":[]}` || !got.Expires.Equal(old.Expires) || string(got.Metadata) != string(old.Metadata) {
		t.Fatalf("saved %s, %v, %s, %v", got.Value, got.Expires, got.Metadata, err)
	}

	// Then only the expiry and the metadata change.
	app.Press("id:expiry")
	app.Press("id:expiry-never")
	app.Clear("id:entry-metadata")
	app.Type("id:entry-metadata", "{")
	if app.Enabled("id:save") || !app.Exists("id:metadata-problem") {
		t.Fatal("broken metadata can be saved")
	}
	app.Type("id:entry-metadata", `"v": 2}`)
	app.Press("id:save")
	app.WaitUntil(5*time.Second, func() bool { return !app.Enabled("id:save") })
	if got, err = c.Get(ctx, cftest.AccountID, id, name); err != nil || string(got.Value) != `{"items":[]}` || !got.Expires.IsZero() || string(got.Metadata) != `{"v":2}` {
		t.Fatalf("saved %s, %v, %s, %v", got.Value, got.Expires, got.Metadata, err)
	}
}

func TestAddKey(t *testing.T) {
	s := cftest.Demo()
	c := kv.NewClient(s.Session())
	app := start(t, s, 900)
	open(t, app, "feature-flags")
	app.Press("id:add-key")
	app.WaitFor("id:entry-name", 5*time.Second)
	app.Type("id:entry-name", "..")
	if app.Enabled("id:save") || !app.Exists("id:name-problem") {
		t.Fatal("a key named .. can be saved")
	}
	app.Clear("id:entry-name")
	app.Type("id:entry-name", "banner")
	app.Type("label:Value", "mine")
	app.Press("id:save")
	app.WaitFor("text:/already/", 5*time.Second)
	id := namespace(t, c, "feature-flags")
	if e, err := c.Get(t.Context(), cftest.AccountID, id, "banner"); err != nil || string(e.Value) == "mine" {
		t.Fatalf("a new key replaced one: %+v, %v", e, err)
	}
	app.Type("id:entry-name", "/50% off?")
	app.Press("id:expiry")
	app.Press("id:expiry-86400")
	app.Press("id:save")
	app.WaitFor("id:entry-key", 5*time.Second)
	e, err := c.Get(t.Context(), cftest.AccountID, id, "banner/50% off?")
	if left := time.Until(e.Expires); err != nil || string(e.Value) != "mine" || left < 23*time.Hour || left > 24*time.Hour {
		t.Fatalf("added %+v, %v", e, err)
	}
	app.Press("label:Back")
	app.WaitFor("id:key >> text:banner/50% off?", 5*time.Second)
}

func TestFiles(t *testing.T) {
	s := cftest.Demo()
	c := kv.NewClient(s.Session())
	app := start(t, s, 900)
	open(t, app, "acme-docs-assets", "favicon.ico")
	if !app.Exists("id:not-text >> text:/1.1 kB/") || app.Exists("id:value") {
		t.Fatal("bytes are not said to be them, with their size")
	}
	dir := t.TempDir()
	app.SaveFile = func(r nsgotest.FileSave) string { return filepath.Join(dir, r.Name) }
	app.Press("id:more")
	app.Press("id:download")
	app.WaitUntil(5*time.Second, func() bool { _, err := os.Stat(filepath.Join(dir, "favicon.ico")); return err == nil })
	if data, err := os.ReadFile(filepath.Join(dir, "favicon.ico")); err != nil || len(data) != 1150 {
		t.Fatalf("downloaded %d bytes, %v", len(data), err)
	}

	file := filepath.Join(dir, "new.ico")
	data := []byte{0, 0, 1, 0, 2, 0xff}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{{Name: "new.ico", Path: file, Size: 6}} }
	app.Press("id:more")
	app.Press("id:upload")
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:save") })
	app.Press("id:save")
	app.WaitUntil(5*time.Second, func() bool { return !app.Enabled("id:save") })
	e, err := c.Get(t.Context(), cftest.AccountID, namespace(t, c, "acme-docs-assets"), "favicon.ico")
	if err != nil || !slices.Equal(e.Value, data) || string(e.Metadata) != `{"contentType":"image/x-icon"}` {
		t.Fatalf("uploaded %+v, %v", e, err)
	}
}

func TestDiscard(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "feature-flags", "banner")
	app.Type("label:Value", "!")
	app.Press("label:Back")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	if !app.Exists("id:entry-key") {
		t.Fatal("keeping the changes left the page")
	}
	app.Press("label:Back")
	app.Press("id:confirm-action")
	app.WaitForGone("id:entry-key", 2*time.Second)
}

// TestFailure says why the namespaces do not load, and loads them on Retry.
func TestFailure(t *testing.T) {
	s := cftest.New()
	const at = "GET /accounts/{account}/storage/kv/namespaces"
	s.Handle(at, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	s.Handle(at, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:no-namespaces", 5*time.Second)
}

// TestPhone selects and opens keys in a narrow window.
func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	open(t, app, "feature-flags")
	app.Press("label:Select banner")
	app.WaitFor("id:delete-keys", 5*time.Second)
	app.Press("id:clear-selection")
	app.Press("id:key >> text:banner")
	app.WaitFor("id:entry-key", 5*time.Second)
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	shot := func(app *nsgotest.App, name string) {
		app.Advance(time.Second)
		app.Screenshot(name)
	}
	t.Run("wide", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		app.WaitFor("text:sessions", 5*time.Second)
		shot(app, "namespaces")
		app.Press("id:create")
		shot(app, "create")
		app.Press("id:namespace-form-cancel")
		open(t, app, "acme-api-cache")
		shot(app, "keys")
		app.Press("label:Select rates/latest")
		app.Press("label:Select offer/50% off & more")
		shot(app, "selected")
		app.Press("id:delete-keys")
		shot(app, "delete-keys")
		app.Press("id:confirm-cancel")
		app.Press("id:clear-selection")
		app.Press("id:key >> text:/products/")
		app.WaitFor("id:entry-key", 5*time.Second)
		shot(app, "json")
		app.Press("id:expiry")
		app.Press("id:expiry-date")
		shot(app, "expiry")
	})
	t.Run("files", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		open(t, app, "acme-docs-assets", "favicon.ico")
		shot(app, "binary")
		app.Press("label:Back")
		app.Press("id:add-key")
		app.WaitFor("id:entry-name", 5*time.Second)
		shot(app, "add-key")
	})
	t.Run("more", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		open(t, app, "sessions")
		shot(app, "many")
		app.Press("id:tab-metrics")
		app.WaitFor("id:chart", 5*time.Second)
		shot(app, "metrics")
		app.Press("id:tab-keys")
		app.Press("id:more")
		app.Press("id:delete-namespace")
		shot(app, "delete-namespace")
	})
	t.Run("phone", func(t *testing.T) {
		app := start(t, cftest.Demo(), 390)
		open(t, app, "acme-api-cache")
		shot(app, "phone-keys")
		app.Press("label:Select rates/latest")
		shot(app, "phone-selected")
		app.Press("id:clear-selection")
		app.Press("id:key >> text:/products/")
		app.WaitFor("id:entry-key", 5*time.Second)
		shot(app, "phone-json")
		app.Press("label:Back")
		app.Press("id:tab-metrics")
		app.WaitFor("id:chart", 5*time.Second)
		shot(app, "phone-metrics")
	})
	for prefix, width := range map[string]core.Points{"": 900, "phone-": 390} {
		t.Run(prefix+"transfer", func(t *testing.T) {
			app := start(t, cftest.Demo(), width)
			open(t, app, "feature-flags")
			pick(t, app, flags)
			app.WaitFor("id:import-existing", wait)
			shot(app, prefix+"import")
			app.Press("id:import-form-cancel")
			app.WaitForGone("id:import-form", wait)
			app.Press("id:more")
			app.Press("id:export")
			app.WaitFor("id:export-form", wait)
			shot(app, prefix+"export")
		})
	}
	t.Run("dark", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900, true)
		open(t, app, "feature-flags", "checkout/new-flow")
		shot(app, "dark-json")
	})
}

// TestChangedMeanwhile asks before saving over what another program wrote since the page opened, and not about this page's own writes.
func TestChangedMeanwhile(t *testing.T) {
	s := cftest.Demo()
	c, ctx := kv.NewClient(s.Session()), t.Context()
	id := namespace(t, c, "acme-api-cache")
	const name = "rates/latest"
	value := func() string {
		e, err := c.Get(ctx, cftest.AccountID, id, name)
		if err != nil {
			t.Fatal(err)
		}
		return string(e.Value)
	}
	first := value()
	app := start(t, s, 900)
	open(t, app, "acme-api-cache", name)
	if err := c.SetValue(ctx, cftest.AccountID, id, name, []byte("theirs")); err != nil {
		t.Fatal(err)
	}
	app.Press("id:expiry")
	app.Press("id:expiry-86400")
	app.Press("id:save")
	app.WaitFor("text:Overwrite newer changes?", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	if value() != "theirs" || !app.Enabled("id:save") {
		t.Fatal("a newer value is written over, or the change is lost")
	}
	app.Press("id:save")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitUntil(5*time.Second, func() bool { return !app.Enabled("id:save") })
	if value() != first {
		t.Fatalf("the key holds %q", value())
	}
}

// TestSaveAgain saves twice while KV still answers what the key was before.
func TestSaveAgain(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "feature-flags", "search/semantic")
	const at = "GET /accounts/{account}/storage/kv/namespaces/{ns}/"
	s.Handle(at+"values/{key}", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/octet-stream", []byte(`{"enabled":false,"rollout":0}`))
	})
	s.Handle(at+"metadata/{key}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"updatedBy": "jonas", "version": 2})
	})
	puts := func() int {
		return len(slices.DeleteFunc(s.Requests(), func(r string) bool { return !strings.HasPrefix(r, "PUT ") }))
	}
	for i := range 2 {
		app.Type("label:Value", " ")
		app.Press("id:save")
		app.WaitUntil(5*time.Second, func() bool { return !app.Enabled("id:save") })
		if puts() != i+1 || app.Exists("id:confirm") {
			t.Fatalf("save %d sent %d writes", i+1, puts())
		}
	}
}

// lost answers as a gateway does when Cloudflare's own answer never comes, after next did the work.
type lost struct {
	next   http.RoundTripper
	method string
	sent   int
}

func (l *lost) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := l.next.RoundTrip(r)
	if err != nil || r.Method != l.method {
		return resp, err
	}
	l.sent++
	return &http.Response{Status: "502 Bad Gateway", StatusCode: http.StatusBadGateway, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
}

// TestCreateLosesAnswer makes a namespace once, and shows it although the answer was lost.
func TestCreateLosesAnswer(t *testing.T) {
	l := &lost{next: cftest.Demo(), method: http.MethodPost}
	signed := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: l}})
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return kv.View{Session: signed, AccountID: cftest.AccountID} },
		nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("text:sessions", 5*time.Second)
	app.Press("id:create")
	app.Type("id:namespace-name", "fresh")
	app.WaitFor("id:namespace-form-submit >> text:Create namespace", 5*time.Second)
	app.Press("id:namespace-form-submit")
	app.WaitFor("id:namespace-form-error", 5*time.Second)
	if got := app.Find("id:namespace-form-error").Text; l.sent != 1 || strings.Contains(got, "already") {
		t.Fatalf("sent %d times, says %q", l.sent, got)
	}
	app.Press("id:namespace-form-cancel")
	app.WaitFor("id:namespace >> text:fresh", 5*time.Second)
}

// TestListRepeats ends where the cursor of an empty page leads back to it.
func TestListRepeats(t *testing.T) {
	s, asked := cftest.New(), 0
	s.Handle("GET /accounts/{account}/storage/kv/namespaces/{ns}/keys", func(*cftest.Request) cftest.Response {
		if asked++; asked > 20 {
			return cftest.Refuse(http.StatusBadRequest, 10000, "asked for ever")
		}
		return cftest.Raw("application/json", []byte(`{"success":true,"result":[],"result_info":{"cursor":"again"}}`))
	})
	page, err := kv.NewClient(s.Session()).List(t.Context(), cftest.AccountID, "ns", kv.Query{})
	if err != nil || len(page.Keys) != 0 || page.Cursor != "" {
		t.Fatalf("List = %+v, %v after %d requests", page, err, asked)
	}
}

// TestSaveLosesAnswer saves again after the answer was lost, which is no change of somebody else's to ask about.
func TestSaveLosesAnswer(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return kv.View{Session: s.Session(), AccountID: cftest.AccountID} },
		nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	open(t, app, "feature-flags", "banner")
	app.Type("label:Value", "!")
	lost := s.FailNext(faulty.Writes, faulty.Lost)
	app.Press("id:save")
	app.WaitFor("text:/It may have been done all the same/", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return lost.Hits() == 1 && app.Enabled("id:save") })
	app.Press("id:save")
	app.WaitUntil(5*time.Second, func() bool { return !app.Enabled("id:save") || app.Exists("id:confirm") })
	if app.Exists("id:confirm") {
		t.Fatalf("asks about the user's own change: %q", app.Texts())
	}
}

// TestRefusedWithOK takes an answer for the refusal it says it is, though its status is that of a success.
func TestRefusedWithOK(t *testing.T) {
	s := faulty.New(cftest.Demo())
	c := kv.NewClient(s.Session())
	id := namespace(t, c, "sessions")
	s.Fail(faulty.At(http.MethodPut, "/values/k"), faulty.Answer(http.StatusOK, "application/json", `{"success":false,"errors":[{"code":10013,"message":"Not today"}],"messages":[],"result":null}`))
	if err := c.Put(t.Context(), cftest.AccountID, id, kv.Entry{Key: kv.Key{Name: "k"}, Value: []byte("v")}); session.Message(err) != "Not today (10013)" {
		t.Fatalf("Put = %v", err)
	}
}

// TestSelectAction selects a key from its row, inside which VoiceOver on a phone does not reach the checkbox.
func TestSelectAction(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	open(t, app, "feature-flags")
	app.WaitFor("id:key-banner", 5*time.Second)
	app.AccessibilityAction("id:key-banner", "Select")
	app.WaitFor("text:1 selected", 5*time.Second)
	app.AccessibilityAction("id:key-banner", "Deselect")
	app.WaitForGone("text:1 selected", 5*time.Second)
}
