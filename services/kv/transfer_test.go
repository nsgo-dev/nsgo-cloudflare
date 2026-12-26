package kv_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv"
)

const bulkPath = "/accounts/{account}/storage/kv/namespaces/{ns}/bulk"

// pick has the namespace's page import text as a file.
func pick(t *testing.T, app *nsgotest.App, text string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: "keys.json", Path: file, Size: int64(len(text))}}
	}
	app.Press("id:more")
	app.Press("id:import")
	app.WaitFor("id:import-form", wait)
}

const flags = `[{"key":"banner","value":"new"},{"key":"checkout/new-flow","value":"off"},{"key":"beta","value":"on","metadata":{"by":"mika"}},{"key":"old","value":"x","expiration":1600000000}]`

// TestImport leaves the keys that are there unless told to replace them.
func TestImport(t *testing.T) {
	s := cftest.Demo()
	c := kv.NewClient(s.Session())
	ns := namespace(t, c, "feature-flags")
	value := func(key string) string {
		t.Helper()
		e, err := c.Get(t.Context(), cftest.AccountID, ns, key)
		if err != nil {
			t.Fatal(err)
		}
		return string(e.Value)
	}
	app := start(t, s, 900)
	open(t, app, "feature-flags")
	pick(t, app, flags)
	app.WaitFor("text:2 of them are already here", wait)
	app.WaitFor("text:/4 keys · 200 bytes|4 keys/", wait)
	app.Press("id:import-form-submit")
	app.WaitForGone("id:import-form", wait)
	app.WaitFor("text:1 key imported. 1 had expired.", wait)
	app.WaitFor("id:key >> text:beta", wait)
	if value("beta") != "on" || value("banner") == "new" {
		t.Fatal("the keys that were there were not left")
	}
	pick(t, app, flags)
	app.WaitFor("text:3 of them are already here", wait)
	app.Press("id:import-replace")
	app.Press("id:import-form-submit")
	app.WaitFor("text:3 keys imported. 1 had expired.", wait)
	if value("banner") != "new" || value("checkout/new-flow") != "off" {
		t.Fatal("the keys that were there were not replaced")
	}
	pick(t, app, `[{"key":"banner","value":"newer"}]`)
	app.WaitFor("text:1 of them is already here", wait)
	if app.Enabled("id:import-form-submit") {
		t.Fatal("an import of nothing can be started")
	}
	app.Press("id:import-form-cancel")
	app.WaitForGone("id:import-form", wait)
	// A file can name a key twice.
	pick(t, app, `[{"key":"banner","value":"1"},{"key":"banner","value":"2"}]`)
	app.WaitFor("text:1 of them is already here", wait)
	if app.Enabled("id:import-form-submit") {
		t.Fatal("an import of nothing can be started for a key named twice")
	}
}

// TestImportFailed lists the keys Cloudflare could not write, and sends those alone the next time.
func TestImportFailed(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "feature-flags")
	var sent [][]string
	s.Handle("PUT "+bulkPath, func(r *cftest.Request) cftest.Response {
		var pairs []struct{ Key string }
		r.Decode(&pairs)
		var names []string
		for _, p := range pairs {
			names = append(names, p.Key)
		}
		failed := []string{}
		if sent = append(sent, names); len(sent) == 1 {
			failed = names[1:]
		}
		return cftest.Result(map[string]any{"successful_key_count": len(names) - len(failed), "unsuccessful_keys": failed})
	})
	pick(t, app, `[{"key":"a","value":"1"},{"key":"b","value":"2"},{"key":"c","value":"3"}]`)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:import-form-submit") })
	if app.Exists("id:import-existing") {
		t.Fatal("it asks about keys that are not there")
	}
	app.Press("id:import-form-submit")
	app.WaitFor("text:/Cloudflare could not write 2 keys/", wait)
	app.WaitUntil(wait, func() bool { return app.Exists("id:import-failed") && app.Find("id:import-failed").Text == "b\nc" })
	app.WaitFor("text:1 of 3 keys written", wait)
	app.Press("id:import-form-submit")
	app.WaitForGone("id:import-form", wait)
	app.WaitFor("text:2 keys imported", wait)
	if got := fmt.Sprint(sent); got != "[[a b c] [b c]]" {
		t.Fatalf("sent %s", got)
	}
	app.WaitFor("id:key-c", wait)
}

// TestImportBreaksOff sends the whole file again when a request failed after one that left out a key, as the keys after it were never sent.
func TestImportBreaksOff(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "feature-flags")
	requests, sent := 0, 0
	s.Handle("PUT "+bulkPath, func(r *cftest.Request) cftest.Response {
		var pairs []struct{ Key string }
		r.Decode(&pairs)
		failed := []string{}
		switch requests++; requests {
		case 1:
			failed = append(failed, pairs[3].Key)
		case 2:
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		default:
			sent += len(pairs)
		}
		return cftest.Result(map[string]any{"successful_key_count": len(pairs) - len(failed), "unsuccessful_keys": failed})
	})
	var file strings.Builder
	for i := range 1500 {
		fmt.Fprintf(&file, `,{"key":"many/%04d","value":"%d"}`, i, i)
	}
	pick(t, app, "["+file.String()[1:]+"]")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:import-form-submit") })
	app.Press("id:import-form-submit")
	app.WaitFor("text:/lacks the permission/", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:import-form-submit") })
	app.Press("id:import-form-submit")
	app.WaitForGone("id:import-form", wait)
	if sent != 1500 {
		t.Fatalf("%d of 1500 keys were sent again", sent)
	}
	app.WaitFor("text:/1,?500 keys imported/", wait)
}

// TestImportStops ends with the dialog, keeping what is written, and says what a bad file has wrong before anything is sent.
func TestImportStops(t *testing.T) {
	s := late.New(cftest.Demo())
	c := kv.NewClient(s.Server.Session())
	ns := namespace(t, c, "feature-flags")
	app := startLate(t, s)
	open(t, app, "feature-flags")
	for text, want := range map[string]string{
		"a,b": "Not a JSON list of keys, as wrangler writes and reads it", "[]": "This file has no keys.", `[{"key":"a","value":1}]`: "Entry 1 is not a key with a value, both as text.",
		`[{"key":"a","value":"%","base64":true}]`: "The value of a is not base64.", `[{"key":"a","value":"1","expiration_ttl":5}]`: "a would expire within a minute.",
	} {
		pick(t, app, text)
		app.WaitUntil(wait, func() bool { return app.Exists("id:import-problem") && app.Find("id:import-problem").Text == want })
		if app.Enabled("id:import-form-submit") {
			t.Errorf("%s can be imported", text)
		}
		app.Press("id:import-form-cancel")
		app.WaitForGone("id:import-form", wait)
	}

	var file strings.Builder
	for i := range 2500 {
		fmt.Fprintf(&file, `,{"key":"many/%04d","value":"%d"}`, i, i)
	}
	pick(t, app, "["+file.String()[1:]+"]")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:import-form-submit") })
	first := s.Hold(http.MethodPut, "/bulk")
	second := s.Hold(http.MethodPut, "/bulk")
	app.Press("id:import-form-submit")
	first.Given()
	first.Arrive()
	app.WaitFor("text:1,000 of 2,500 keys written", wait)
	second.Given()
	app.Press("id:import-form-cancel")
	app.WaitForGone("id:import-form", wait)
	second.Arrive()
	n := 0
	for _, err := range c.All(t.Context(), cftest.AccountID, ns, "many/") {
		if err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n != 2000 {
		t.Fatalf("%d keys were written after the import was stopped", n)
	}
	app.WaitFor("id:key >> text:many/0000", wait)
}

// TestExport writes the selected keys, or those the prefix leaves, to the file the user names.
func TestExport(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "acme-docs-assets")
	path := filepath.Join(t.TempDir(), "out.json")
	suggested := ""
	app.SaveFile = func(r nsgotest.FileSave) string { suggested = r.Name; return path }
	export := func(what string) (keys []string) {
		t.Helper()
		_ = os.Remove(path)
		app.WaitUntil(wait, func() bool { return app.Exists("id:export-what") && app.Find("id:export-what").Text == what })
		app.Press("id:export-form-submit")
		app.WaitForGone("id:export-form", wait)
		var pairs []struct {
			Key, Value string
			Base64     bool
		}
		app.WaitUntil(wait, func() bool { data, _ := os.ReadFile(path); return json.Unmarshal(data, &pairs) == nil })
		for _, p := range pairs {
			keys = append(keys, p.Key)
			if p.Base64 != (p.Key == "favicon.ico") || p.Value == "" {
				t.Errorf("%s is written as %+v", p.Key, p)
			}
		}
		return keys
	}
	app.Press("id:more")
	app.Press("id:export")
	if got := fmt.Sprint(export("Every key")); got != "[favicon.ico robots.txt]" || suggested != "acme-docs-assets.json" {
		t.Fatalf("exported %s to %s", got, suggested)
	}
	app.Press("label:Select favicon.ico")
	app.Press("id:export-keys")
	if got := fmt.Sprint(export("1 selected key")); got != "[favicon.ico]" {
		t.Fatalf("exported %s", got)
	}
	app.Press("id:clear-selection")
	app.Type("id:search", "robots")
	app.WaitForGone("id:key >> text:favicon.ico", wait)
	app.Press("id:more")
	app.Press("id:export")
	if got := fmt.Sprint(export("Every key that starts with “robots”")); got != "[robots.txt]" {
		t.Fatalf("exported %s", got)
	}
}

// TestExportFails says why, saves no file and leaves none behind.
func TestExportFails(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST "+bulkPath+"/get", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	open(t, app, "feature-flags")
	app.SaveFile = func(nsgotest.FileSave) string { t.Error("a file is saved"); return "" }
	app.Press("id:more")
	app.Press("id:export")
	app.Press("id:export-form-submit")
	app.WaitFor("text:/lacks the permission/", wait)
}

// TestTransferPhone keeps the dialogs and the selection's bar within 360 points, in Chinese as in English.
func TestTransferPhone(t *testing.T) {
	const width = 360
	for _, locale := range []string{"en-US", "zh-Hans"} {
		t.Run(locale, func(t *testing.T) {
			app := nsgotest.Start(t, func(*core.Scope) core.Node {
				return kv.View{Session: cftest.Demo().Session(), AccountID: cftest.AccountID}
			},
				nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale}))
			within := func(ids ...string) {
				t.Helper()
				for _, id := range ids {
					app.WaitFor(id, wait)
					if f := app.Find(id).Frame; f.Origin.X < 0 || f.Origin.X+f.Size.Width > width || f.Size.Width == 0 {
						t.Errorf("%s reaches from %v to %v", id, f.Origin.X, f.Origin.X+f.Size.Width)
					}
				}
			}
			open(t, app, "feature-flags")
			pick(t, app, flags)
			within("id:import-count", "id:import-leave", "id:import-replace", "id:import-form-submit")
			app.Press("id:import-form-cancel")
			app.WaitForGone("id:import-form", wait)
			app.AccessibilityAction("id:key-banner", map[string]string{"en-US": "Select", "zh-Hans": "选择"}[locale])
			within("id:selected", "id:clear-selection", "id:export-keys", "id:delete-keys")
			if name := app.Find("id:export-keys").Props.Label; name == "" {
				t.Error("the export has no name")
			}
			app.Press("id:export-keys")
			within("id:export-what", "id:export-form-submit")
		})
	}
}

// TestTransferLook saves how the dialogs look; only a run on a platform draws.
func TestTransferLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
		dark   bool
	}{"": {900, "en-US", false}, "phone-": {360, "en-US", false}, "dark-": {900, "en-US", true}, "zh-": {900, "zh-Hans", false}} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			app := nsgotest.Start(t, func(*core.Scope) core.Node { return kv.View{Session: s.Session(), AccountID: cftest.AccountID} },
				nsgotest.Size(look.width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: look.locale, Dark: look.dark}))
			shoot := func(picture string) {
				app.Advance(time.Second)
				app.Screenshot(name + picture)
			}
			open(t, app, "feature-flags")
			pick(t, app, flags)
			app.WaitFor("id:import-existing", wait)
			shoot("import")
			s.Handle("PUT "+bulkPath, func(*cftest.Request) cftest.Response {
				return cftest.Result(map[string]any{"successful_key_count": 1, "unsuccessful_keys": []string{"banner", "checkout/new-flow"}})
			})
			app.Press("id:import-replace")
			app.Press("id:import-form-submit")
			app.WaitFor("id:import-failed", wait)
			shoot("import-failed")
			app.Press("id:import-form-cancel")
			app.WaitForGone("id:import-form", wait)
			app.Press("id:more")
			shoot("menu")
			app.Press("id:export")
			shoot("export")
		})
	}
}
