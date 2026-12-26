package workers_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestVersionHost(t *testing.T) {
	const id = "9e3779b1-0001-4c1d-8a2b-000000000001"
	if got := (workers.WorkersDev{Subdomain: "acme-labs"}).VersionHost("auth", id); got != "9e3779b1-auth.acme-labs.workers.dev" {
		t.Errorf("VersionHost = %q", got)
	}
	if got := (workers.WorkersDev{}).VersionHost("auth", id); got != "" {
		t.Errorf("without a subdomain VersionHost = %q", got)
	}
}

// TestUploadVersion repeats what a version has of its own, and changes neither the traffic nor what every version shares.
func TestUploadVersion(t *testing.T) {
	w, c := recording()
	ctx := t.Context()
	before, _, err := c.Deployments(ctx, account, "acme-api", 1)
	if err != nil {
		t.Fatal(err)
	}
	made, err := c.UploadVersion(ctx, account, workers.Upload{Name: "acme-api", File: "new.js", Source: []byte("export default {}"), KeepAssets: true}, "Try it")
	if err != nil || made.Number != 32 || made.Message != "Try it" || made.Preview {
		t.Fatalf("UploadVersion = %+v, %v", made, err)
	}
	if after, _, err := c.Deployments(ctx, account, "acme-api", 1); err != nil || after[0].ID != before[0].ID {
		t.Errorf("the traffic goes to %+v, %v", after[0], err)
	}
	m := w.metadata(t)
	if m.Main != "new.js" || m.Date != "2026-11-02" || !slices.Equal(m.Flags, []string{"nodejs_compat"}) || m.Place["mode"] != "smart" || m.Limits["cpu_ms"] != 200.0 || m.Notes["workers/message"] != "Try it" || len(m.Bindings) != 12 {
		t.Errorf("metadata = %+v", m)
	}
	if m.Keep || m.Logpush != nil {
		t.Errorf("it asks for assets the Worker lacks, or sets what is not a version's: %+v", m)
	}
	if got := sent(w.fake, "POST /accounts/"+account+"/workers/scripts/acme-api/versions"); len(got) != 1 || !strings.HasSuffix(got[0], "bindings_inherit=strict") {
		t.Errorf("sent %v", got)
	}
	// Without a message there is no annotation.
	if _, err := c.UploadVersion(ctx, account, workers.Upload{Name: "auth", File: "index.js", Source: []byte("export default {}")}, ""); err != nil || w.metadata(t).Notes != nil {
		t.Errorf("UploadVersion = %v with %v", err, w.metadata(t).Notes)
	}
	if _, err := c.UploadVersion(ctx, account, workers.Upload{Name: "nobody", File: "index.js"}, ""); session.KindOf(err) != session.KindNotFound {
		t.Errorf("a version of no Worker = %v", err)
	}
	if _, err := c.UploadVersion(ctx, account, workers.Upload{Name: "auth"}, ""); err == nil {
		t.Error("a version of nothing was uploaded")
	}
	w.fake.Handle("POST /accounts/{account}/workers/scripts/{script}/versions", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if made, err := c.UploadVersion(ctx, account, workers.Upload{Name: "auth", File: "index.js"}, ""); err != nil || made.ID != "" {
		t.Errorf("an answer without a version = %+v, %v", made, err)
	}
}

// TestUploadKeepsExports repeats what the newest version says of its exports, or the cache could keep what a signed-in visitor got.
func TestUploadKeepsExports(t *testing.T) {
	w, c := recording()
	up := workers.Upload{Name: "auth", File: "index.js", Source: []byte("export default {}")}
	version := func() error { _, err := c.UploadVersion(t.Context(), account, up, ""); return err }
	replace := func() error { return c.Publish(t.Context(), account, up) }
	// After the first the newest version is one that was uploaded here.
	for i, send := range []func() error{version, replace, replace, version} {
		if err := send(); err != nil {
			t.Fatal(err)
		}
		if got, _ := json.Marshal(w.metadata(t).Exports); string(got) != `{"default":{"cache":{"enabled":false},"type":"worker"}}` {
			t.Errorf("upload %d: exports = %s", i, got)
		}
	}
	up.Name = "image-resizer"
	if _, err := c.UploadVersion(t.Context(), account, up, ""); err != nil || w.metadata(t).Exports != nil {
		t.Errorf("of a Worker that says nothing of them: %v with %v", err, w.metadata(t).Exports)
	}
	w.fake.Handle("GET /accounts/{account}/workers/scripts/{script}/versions/{version}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusInternalServerError, 10013, "An unknown error has occurred.")
	})
	before := len(w.scripts)
	for i, send := range []func() error{version, replace} {
		if err := send(); err == nil || len(w.scripts) != before {
			t.Errorf("upload %d went without knowing them: %v", i, err)
		}
	}
}

// TestKeepAssets leaves the static files and the binding to them with a new version.
func TestKeepAssets(t *testing.T) {
	w, c := recording()
	ctx := t.Context()
	up := workers.Upload{Name: "site", File: "index.js", Source: []byte("export default {}"), Assets: &workers.Assets{Files: site(), Binding: "ASSETS"}}
	if err := c.Create(ctx, account, up); err != nil {
		t.Fatal(err)
	}
	up.Assets, up.KeepAssets = nil, true
	if _, err := c.UploadVersion(ctx, account, up, ""); err != nil {
		t.Fatal(err)
	}
	if m := w.metadata(t); !m.Keep || m.Assets != nil || len(m.Bindings) != 1 || m.Bindings[0]["type"] != "assets" || m.Bindings[0]["name"] != "ASSETS" {
		t.Errorf("metadata = %+v", m)
	}
	up.KeepAssets = false
	if err := c.Publish(ctx, account, up); err != nil {
		t.Fatal(err)
	}
	if m := w.metadata(t); m.Keep || len(m.Bindings) != 0 {
		t.Errorf("metadata without the assets = %+v", m)
	}
}

// TestUploadFlow uploads a version from a picked file, opens it, and deploys it.
func TestUploadFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "image-resizer", "deployments")
	pick(t, app, "resize.js")
	app.WaitFor("text:Active", wait)
	app.Press("label:Upload version")
	app.WaitFor("id:upload >> text:resize.js", wait)
	app.Type("id:upload-message", "Resize to WebP")
	app.Press("id:upload-submit")
	app.WaitForGone("id:upload", wait)
	app.WaitFor("id:version-info >> text:Resize to WebP", wait)
	app.WaitFor("id:version-info >> text:v2", wait)
	if len(sent(s, "POST /accounts/"+account+"/workers/scripts/image-resizer/deployments")) != 0 {
		t.Fatal("the version was deployed")
	}
	app.WaitFor("id:version-url >> text:/^[0-9a-f]{8}-image-resizer.acme-labs.workers.dev$/", wait)
	app.Press("id:version-url >> label:Copy URL")
	if got := app.Clipboard; !strings.HasPrefix(got, "https://") || !strings.HasSuffix(got, "-image-resizer.acme-labs.workers.dev") {
		t.Errorf("copied %q", got)
	}
	app.Press("id:deploy")
	app.WaitFor("text:Deploy v2?", wait)
	app.Press("id:roll-back-submit")
	app.WaitForGone("id:roll-back", wait)
	app.Press("id:show-deployments")
	app.WaitFor("text:Resize to WebP", wait)
	app.Press("id:tab-code")
	app.WaitFor("text:resize.js", wait)
}

// TestUploadRefused keeps the dialog with what Cloudflare said about the code.
func TestUploadRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/workers/scripts/{script}/versions", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10021, "Uncaught SyntaxError: Unexpected identifier 'error'")
	})
	app := start(t, s, 360)
	open(t, app, "image-resizer", "deployments")
	pick(t, app, "resize.js")
	app.WaitFor("text:Active", wait)
	app.Press("id:upload-version")
	app.WaitFor("id:upload-submit", wait)
	app.Press("id:upload-submit")
	app.WaitFor("text:/Unexpected identifier/", wait)
}

// TestVersionURL shows no address that does not answer: with the addresses turned off, or for a Worker with a Durable Object of its own.
func TestVersionURL(t *testing.T) {
	for _, c := range []struct{ script, version, body string }{
		{"auth", "v1", ""},
		{"acme-api", "v31", `{"enabled": true, "previews_enabled": true}`},
	} {
		s := cftest.Demo()
		if c.body != "" {
			s.Handle("GET /accounts/{account}/workers/scripts/{script}/subdomain", func(*cftest.Request) cftest.Response { return cftest.Result(json.RawMessage(c.body)) })
		}
		app := start(t, s, 900)
		open(t, app, c.script, "deployments")
		app.WaitFor("text:Active", wait)
		app.Press("id:show-versions")
		app.WaitFor("text:"+c.version, wait)
		app.Press("text:" + c.version)
		app.WaitFor("id:version-info >> text:Compatibility date", wait)
		app.Settle()
		if app.Exists("id:version-url") {
			t.Errorf("%s of %s shows an address", c.version, c.script)
		}
	}
}

// TestUploadPhone keeps the button beside the tabs in a phone's width, and the address within the dialog.
func TestUploadPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(t, app, "image-resizer", "deployments")
	app.WaitFor("text:Active", wait)
	app.Advance(time.Second)
	if f := app.Find("id:upload-version").WindowFrame(); f.Origin.X+f.Size.Width > 360 {
		t.Errorf("the button ends at %v", f.Origin.X+f.Size.Width)
	}
	app.Press("id:show-versions")
	app.WaitFor("text:v1", wait)
	app.Press("text:v1")
	app.WaitFor("id:version-url", wait)
	app.Advance(time.Second)
	if f := app.Find("id:version-url >> id:visit").WindowFrame(); f.Origin.X+f.Size.Width > 360 {
		t.Errorf("the address's button ends at %v", f.Origin.X+f.Size.Width)
	}
}

// TestLookUpload saves how a version's address and the upload look.
func TestLookUpload(t *testing.T) {
	look := func(prefix string, width core.Points, env core.Environment) {
		app := show(t, cftest.Demo().Session(), width, env)
		open(t, app, "image-resizer", "deployments")
		pick(t, app, "resize.js")
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(prefix + name)
		}
		app.WaitFor("id:deployment >> nth=0", wait)
		app.Press("id:upload-version")
		app.WaitFor("id:upload-submit", wait)
		app.Type("id:upload-message", "Resize to WebP")
		shot("version-upload")
		app.Press("id:upload-submit")
		app.WaitFor("id:version-url", wait)
		shot("version-url")
	}
	looks(look)
}

// looks runs look for a wide window, a phone's in English and in Chinese, and a dark one.
func looks(look func(prefix string, width core.Points, env core.Environment)) {
	look("", 960, desktop)
	look("phone-", 360, desktop)
	chinese, dark := desktop, desktop
	chinese.Locale, dark.Dark = "zh-Hans", true
	look("zh-", 960, chinese)
	look("dark-", 960, dark)
}
