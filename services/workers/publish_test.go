package workers_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// sentPart is a part of a form: its type and content.
type sentPart struct{ contentType, content string }

// uploads keeps what is uploaded on its way to the fake, which answers no question about it.
type uploads struct {
	fake *cftest.Server
	// scripts are the forms that uploaded a script, assets those that uploaded files, by the names of their parts.
	scripts, assets []map[string]sentPart
}

func (w *uploads) RoundTrip(r *http.Request) (*http.Response, error) {
	mediaType, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if r.Body != nil && mediaType == "multipart/form-data" {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		parts := map[string]sentPart{}
		form := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		for part, err := form.NextPart(); err == nil; part, err = form.NextPart() {
			content, _ := io.ReadAll(part)
			parts[part.FormName()] = sentPart{part.Header.Get("Content-Type"), string(content)}
		}
		if r.Method == http.MethodPut || strings.HasSuffix(r.URL.Path, "/versions") {
			w.scripts = append(w.scripts, parts)
		} else {
			w.assets = append(w.assets, parts)
		}
	}
	return w.fake.RoundTrip(r)
}

func recording() (*uploads, *workers.Client) {
	w := &uploads{fake: cftest.Demo()}
	return w, workers.NewClient(session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: w}}))
}

// metadata is that of the last script uploaded.
func (w *uploads) metadata(t *testing.T) (m struct {
	Main     string                           `json:"main_module"`
	Date     string                           `json:"compatibility_date"`
	Flags    []string                         `json:"compatibility_flags"`
	Bindings []map[string]string              `json:"bindings"`
	Place    map[string]any                   `json:"placement"`
	Assets   *struct{ Config map[string]any } `json:"assets"`
	Keep     bool                             `json:"keep_assets"`
	Notes    map[string]string                `json:"annotations"`
	Limits   map[string]any                   `json:"limits"`
	Logpush  *bool                            `json:"logpush"`
	Exports  map[string]any                   `json:"exports"`
}) {
	t.Helper()
	if len(w.scripts) == 0 {
		t.Fatal("no script was uploaded")
	}
	if err := json.Unmarshal([]byte(w.scripts[len(w.scripts)-1]["metadata"].content), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func site() fstest.MapFS {
	files := fstest.MapFS{}
	for name, text := range map[string]string{"index.html": "<h1>hi</h1>", "copy.html": "<h1>hi</h1>", "app/main.js": "go()", "app/main.txt": "go()", "font.woff2": "\x00\xff", "LICENSE": "free",
		"_headers": "/*\n  X-Frame-Options: DENY", "_redirects": "/old /new 301"} {
		files[name] = &fstest.MapFile{Data: []byte(text)}
	}
	return files
}

func TestPublishSite(t *testing.T) {
	w, c := recording()
	ctx := t.Context()
	up := workers.Upload{Name: "site", File: "index.js", Source: []byte(`import { hi } from "./lib/hi.js"; export default { fetch: hi }`),
		Modules:            []workers.Module{{Name: "lib/hi.js", Content: []byte("export const hi = () => {}")}, {Name: "add.wasm", Content: []byte("\x00asm")}, {Name: "data.x", ContentType: "text/plain", Content: []byte("x")}},
		Assets:             &workers.Assets{Files: site(), Binding: "ASSETS", NotFoundHandling: "404-page", WorkerFirst: []string{"/api/*"}},
		CompatibilityFlags: []string{"nodejs_compat"}}
	if err := c.Create(ctx, account, up); err != nil {
		t.Fatal(err)
	}
	types := map[string]string{}
	for name, part := range w.scripts[0] {
		types[name] = part.contentType
	}
	if want := map[string]string{"metadata": "", "index.js": "application/javascript+module", "lib/hi.js": "application/javascript+module", "add.wasm": "application/wasm", "data.x": "text/plain"}; !maps.Equal(types, want) {
		t.Errorf("modules = %v", types)
	}
	m := w.metadata(t)
	if m.Main != "index.js" || !slices.Equal(m.Flags, up.CompatibilityFlags) || len(m.Bindings) != 1 || m.Bindings[0]["type"] != "assets" || m.Bindings[0]["name"] != "ASSETS" {
		t.Errorf("metadata = %+v", m)
	}
	if got := m.Assets.Config; got["_headers"] != "/*\n  X-Frame-Options: DENY" || got["_redirects"] != "/old /new 301" || got["not_found_handling"] != "404-page" || got["html_handling"] != nil || len(got["run_worker_first"].([]any)) != 1 {
		t.Errorf("assets' config = %v", got)
	}
	// The two pages are one file to Cloudflare, while the script and the text of the same bytes are two.
	files := []string{}
	for _, form := range w.assets {
		for hash, part := range form {
			content, err := base64.StdEncoding.DecodeString(part.content)
			if err != nil || len(hash) != 32 {
				t.Errorf("file %q: %v", hash, err)
			}
			files = append(files, part.contentType+" "+string(content))
		}
	}
	slices.Sort(files)
	if want := []string{"application/null free", "font/woff2 \x00\xff", "text/html; charset=utf-8 <h1>hi</h1>", "text/javascript; charset=utf-8 go()", "text/plain; charset=utf-8 go()"}; !slices.Equal(files, want) {
		t.Errorf("files = %q", files)
	}
	modules, err := c.Source(ctx, account, "site")
	if err != nil || len(modules) != 4 || modules[0].Name != "index.js" {
		t.Errorf("Source = %+v, %v", modules, err)
	}

	// Only what changed goes up again.
	w.assets = nil
	next := site()
	next["index.html"] = &fstest.MapFile{Data: []byte("<h1>bye</h1>")}
	up.Assets.Files = next
	if err := c.Create(ctx, account, up); !errors.Is(err, workers.ErrExists) || len(w.assets) != 0 {
		t.Fatalf("a second Create = %v", err)
	}
	if err := c.Publish(ctx, account, up); err != nil {
		t.Fatal(err)
	}
	if len(w.assets) != 1 || len(w.assets[0]) != 1 {
		t.Errorf("uploaded again: %v", w.assets)
	}
	w.assets = nil
	if err := c.Publish(ctx, account, up); err != nil || len(w.assets) != 0 {
		t.Errorf("Publish of the same files = %v, uploaded %v", err, w.assets)
	}
	if m := w.metadata(t); len(m.Bindings) != 1 {
		t.Errorf("bindings after Publish = %v", m.Bindings)
	}
	if v, _, err := c.Versions(ctx, account, "site", 1); err != nil || len(v) != 3 {
		t.Errorf("Versions = %+v, %v", v, err)
	}
}

func TestPublishAssetsAlone(t *testing.T) {
	w, c := recording()
	ctx := t.Context()
	up := workers.Upload{Name: "static", Assets: &workers.Assets{Files: site()}}
	for range 2 {
		if err := c.Publish(ctx, account, up); err != nil {
			t.Fatal(err)
		}
	}
	if m := w.metadata(t); len(w.scripts[1]) != 1 || m.Main != "" || m.Date == "" || m.Place != nil || m.Assets == nil {
		t.Errorf("uploaded %v", w.scripts[1])
	}
	if modules, err := c.Source(ctx, account, "static"); err != nil || len(modules) != 0 {
		t.Errorf("Source = %+v, %v", modules, err)
	}
}

func TestPublishKeeps(t *testing.T) {
	w, c := recording()
	ctx := t.Context()
	w.fake.Handle("GET /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"compatibility_date": "2025-01-02", "compatibility_flags": []string{"nodejs_compat"}, "placement": map[string]any{"mode": "smart", "status": "SUCCESS", "last_analyzed_at": "2026-12-01T00:00:00Z"},
			"logpush": true, "limits": nil, "bindings": []map[string]any{{"type": "secret_text", "name": "STRIPE_SECRET"}, {"type": "d1", "name": "DB", "id": "7f3c"}, {"type": "assets", "name": "OLD"}}})
	})
	up := workers.Upload{Name: "acme-api", File: "index.js", Source: []byte("export default {}")}
	if err := c.Publish(ctx, account, up); err != nil {
		t.Fatal(err)
	}
	m := w.metadata(t)
	if m.Date != "2025-01-02" || !slices.Equal(m.Flags, []string{"nodejs_compat"}) || !maps.Equal(m.Place, map[string]any{"mode": "smart"}) || m.Assets != nil {
		t.Errorf("metadata = %+v", m)
	}
	if len(m.Bindings) != 2 || !maps.Equal(m.Bindings[0], map[string]string{"type": "inherit", "name": "STRIPE_SECRET"}) || !maps.Equal(m.Bindings[1], map[string]string{"type": "inherit", "name": "DB"}) {
		t.Errorf("bindings = %v", m.Bindings)
	}
	if text := w.scripts[0]["metadata"].content; !strings.Contains(text, `"logpush":true`) || strings.Contains(text, "limits") {
		t.Errorf("metadata = %s", text)
	}
	up.CompatibilityDate, up.CompatibilityFlags = "2026-12-01", []string{}
	if err := c.Publish(ctx, account, up); err != nil {
		t.Fatal(err)
	}
	if m := w.metadata(t); m.Date != "2026-12-01" || len(m.Flags) != 0 {
		t.Errorf("metadata = %+v", m)
	}
}

func TestPublishRefuses(t *testing.T) {
	w, c := recording()
	ctx := t.Context()
	files := func(name string, size int) fstest.MapFS {
		return fstest.MapFS{"index.html": {Data: []byte("hi")}, name: {Data: make([]byte, size)}}
	}
	for name, a := range map[string]*workers.Assets{"no code": nil, "no files": {Files: fstest.MapFS{}}, "a file too large": {Files: files("film.mp4", 25<<20+1)}} {
		if err := c.Publish(ctx, account, workers.Upload{Name: "site", Assets: a}); err == nil {
			t.Errorf("Publish with %s succeeded", name)
		}
	}
	for _, name := range []string{".assetsignore", "_worker.js", "_worker.js/index.js"} {
		if err := c.Publish(ctx, account, workers.Upload{Name: "site", Assets: &workers.Assets{Files: files(name, 1)}}); !errors.Is(err, workers.ErrIgnore) {
			t.Errorf("Publish with %s = %v", name, err)
		}
	}
	if len(w.scripts)+len(w.assets) != 0 {
		t.Errorf("uploaded %v, %v", w.scripts, w.assets)
	}
	all := files("_worker.js/index.js", 1)
	all[".assetsignore"] = &fstest.MapFile{Data: []byte("_worker.js")}
	if err := c.Publish(ctx, account, workers.Upload{Name: "site", Assets: &workers.Assets{Files: all, Ignore: func(name string) bool { return name == "_worker.js" }}}); err != nil {
		t.Fatal(err)
	}
	if len(w.assets) != 1 || len(w.assets[0]) != 1 {
		t.Errorf("uploaded %v", w.assets)
	}

	// A script whose secrets would have nowhere to go is left as it is.
	if err := c.Publish(ctx, account, workers.Upload{Name: "auth", Assets: &workers.Assets{Files: site()}}); err == nil {
		t.Error("static assets replaced a script with secrets")
	}
	if s, err := c.Secrets(ctx, account, "auth"); err != nil || len(s) != 1 {
		t.Errorf("Secrets = %+v, %v", s, err)
	}
	w.fake.Handle("POST /accounts/{account}/workers/assets/upload", func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{}) })
	if err := c.Publish(ctx, account, workers.Upload{Name: "other", Assets: &workers.Assets{Files: files("new.txt", 3)}}); err == nil {
		t.Error("an upload Cloudflare did not confirm went on")
	}
}

func TestCreateWithoutSettings(t *testing.T) {
	w, c := recording()
	w.fake.Handle("GET /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if err := c.Create(t.Context(), account, workers.Upload{Name: "auth", File: "index.js"}); err == nil || len(w.scripts) != 0 {
		t.Errorf("Create = %v, uploaded %v", err, w.scripts)
	}
}
