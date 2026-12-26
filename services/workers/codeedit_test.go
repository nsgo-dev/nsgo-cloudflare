package workers_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

// TestPublishCode changes the code alone, of the version that serves.
func TestPublishCode(t *testing.T) {
	w, c := recording()
	ctx := t.Context()
	code, err := c.EditableCode(ctx, account, "auth")
	if err != nil || !code.Module.Main || code.Version == "" {
		t.Fatalf("EditableCode = %+v, %v", code, err)
	}
	old := code
	code.Module.Content = []byte("export default { fetch: () => new Response('hi') };\n")
	if err := c.PublishCode(ctx, account, "auth", code, "Say hi"); err != nil {
		t.Fatal(err)
	}
	if m := w.metadata(t); m.Main != code.Module.Name || m.Date != "2026-11-02" || m.Notes["workers/message"] != "Say hi" || slices.ContainsFunc(m.Bindings, func(b map[string]string) bool { return b["type"] != "inherit" }) {
		t.Errorf("metadata = %+v", m)
	}
	now, err := c.EditableCode(ctx, account, "auth")
	if err != nil || string(now.Module.Content) != string(code.Module.Content) || now.Version == old.Version {
		t.Errorf("it runs %+v, %v", now, err)
	}
	if d, _, err := c.Deployments(ctx, account, "auth", 1); err != nil || d[0].Message != "Say hi" || len(d[0].Shares) != 1 || d[0].Shares[0].VersionID != now.Version {
		t.Errorf("deployed %+v, %v", d[0], err)
	}
	// What was read before that is out of date, and so is the newest code once another version waits.
	if err := c.PublishCode(ctx, account, "auth", old, ""); !errors.Is(err, workers.ErrVersionChanged) {
		t.Errorf("over a newer version: %v", err)
	}
	if _, err := c.UploadVersion(ctx, account, workers.Upload{Name: "auth", File: "index.js", Source: []byte("export default {}")}, ""); err != nil {
		t.Fatal(err)
	}
	if err := c.PublishCode(ctx, account, "auth", now, ""); !errors.Is(err, workers.ErrVersionChanged) {
		t.Errorf("over a version that waits: %v", err)
	}
	if _, err := c.EditableCode(ctx, account, "auth"); !errors.Is(err, workers.ErrNotServing) {
		t.Errorf("with a version that waits EditableCode = %v", err)
	}
	if n := len(sent(w.fake, "POST /accounts/"+account+"/workers/scripts/auth/deployments")); n != 1 {
		t.Errorf("%d deployments", n)
	}
}

// TestPublishCodeRace leaves the version it made without traffic when another was deployed while it was uploaded.
func TestPublishCodeRace(t *testing.T) {
	s := cftest.Demo()
	c, ctx := workers.NewClient(s.Session()), t.Context()
	code, err := c.EditableCode(ctx, account, "auth")
	if err != nil {
		t.Fatal(err)
	}
	other := workers.Upload{Name: "auth", File: "index.js", Source: []byte("export default { other: 1 }")}
	raced := false
	racing := workers.NewClient(detour{s, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/auth/versions") && !raced {
			raced = true
			if err := c.Publish(ctx, account, other); err != nil {
				t.Error(err)
			}
		}
		return s.RoundTrip(r)
	}}.session())
	if err := racing.PublishCode(ctx, account, "auth", code, ""); !errors.Is(err, workers.ErrVersionChanged) {
		t.Errorf("PublishCode = %v", err)
	}
	if modules, err := c.Source(ctx, account, "auth"); err != nil || string(modules[0].Content) != string(other.Source) {
		t.Errorf("it runs %+v, %v", modules, err)
	}
}

func TestEditableCode(t *testing.T) {
	for name, c := range map[string]struct {
		script, contentType, body string
		want                      error
	}{
		"several modules": {"acme-api", "", "", workers.ErrSeveralModules},
		"service worker":  {"auth", "application/javascript", "addEventListener('fetch', () => {})", workers.ErrSeveralModules},
		"assets alone":    {"auth", "application/javascript", "", workers.ErrSeveralModules},
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			if c.contentType != "" {
				s.Handle("GET /accounts/{account}/workers/scripts/{script}/content/v2", func(*cftest.Request) cftest.Response { return cftest.Raw(c.contentType, []byte(c.body)) })
			}
			client, ctx := workers.NewClient(s.Session()), t.Context()
			newest, _, err := client.Versions(ctx, account, c.script, 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := client.Deploy(ctx, account, c.script, []workers.Share{{VersionID: newest[0].ID, Percentage: 100}}, "", true); err != nil {
				t.Fatal(err)
			}
			if code, err := client.EditableCode(ctx, account, c.script); !errors.Is(err, c.want) {
				t.Errorf("EditableCode = %+v, %v", code, err)
			}
		})
	}
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/workers/scripts/{script}/versions", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if _, err := workers.NewClient(s.Session()).EditableCode(t.Context(), account, "auth"); !errors.Is(err, workers.ErrNotServing) {
		t.Errorf("without versions EditableCode = %v", err)
	}
}

// edit opens the code of auth for changes and puts text in place of it.
func edit(t *testing.T, app *nsgotest.App, text string) {
	t.Helper()
	app.WaitFor("id:edit-code", wait)
	app.Press("id:edit-code")
	app.WaitFor("id:edit-source", wait)
	if app.Find("id:publish").Props.Disabled != true {
		t.Error("code that did not change can be published")
	}
	app.Clear("id:edit-source")
	app.Type("id:edit-source", text)
}

// TestEditFlow changes the code, asks before it goes live, and shows what runs then.
func TestEditFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "auth", "code")
	edit(t, app, "export default 1;")
	// The change outlives a look at another tab.
	app.Press("id:tab-deployments")
	app.WaitFor("text:Active", wait)
	app.Press("id:tab-code")
	app.WaitFor("id:edit-source >> text:/export default 1/", wait)
	app.Press("id:publish")
	app.WaitFor("text:/takes all traffic at once/", wait)
	app.Type("id:publish-message", "Shorter")
	if len(sent(s, "POST /accounts/"+account+"/workers/scripts/auth/versions")) != 0 {
		t.Fatal("it was uploaded without asking")
	}
	app.Press("id:publish-form-submit")
	app.WaitForGone("id:edit-source", wait)
	app.WaitFor("text:Code published", wait)
	app.WaitFor("id:source >> text:/export default 1/", wait)
	app.Press("id:tab-deployments")
	app.WaitFor("text:Shorter", wait)
	app.Press("label:Back")
	app.WaitForGone("id:tabs", wait)
}

// TestEditLeave asks before a change is lost, by Cancel and by Back.
func TestEditLeave(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "auth", "code")
	app.WaitFor("id:edit-code", wait)
	app.Press("id:edit-code")
	app.WaitFor("id:edit-source", wait)
	app.Press("id:edit-cancel")
	app.WaitForGone("id:edit-source", wait)
	edit(t, app, "1;")
	app.Press("id:edit-cancel")
	app.WaitFor("text:Discard your changes to the code?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:edit-source", wait)
	edit(t, app, "2;")
	app.Press("label:Back")
	app.WaitFor("text:Discard your changes to the code?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:tabs", wait)
}

// TestEditRefused keeps the change with what Cloudflare said about it, or with why it was not published.
func TestEditRefused(t *testing.T) {
	s := cftest.Demo()
	c := workers.NewClient(s.Session())
	app := start(t, s, 360)
	open(t, app, "auth", "code")
	edit(t, app, "export default (;")
	if f := app.Find("id:publish").WindowFrame(); f.Origin.X+f.Size.Width > 360 {
		t.Errorf("the button ends at %v", f.Origin.X+f.Size.Width)
	}
	if err := c.Publish(t.Context(), account, workers.Upload{Name: "auth", File: "index.js", Source: []byte("export default {}")}); err != nil {
		t.Fatal(err)
	}
	app.Press("id:publish")
	app.WaitFor("id:publish-form-submit", wait)
	app.Press("id:publish-form-submit")
	app.WaitFor("text:/Another version was uploaded/", wait)
	app.Press("id:publish-form-cancel")
	app.WaitForGone("id:publish-form", wait)
	app.WaitFor("id:edit-source >> text:/export default/ >> nth=0", wait)
	app.Press("id:edit-cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:edit-source", wait)

	s.Handle("POST /accounts/{account}/workers/scripts/{script}/versions", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10021, "Uncaught SyntaxError: Unexpected token ';'")
	})
	edit(t, app, "export default (;")
	app.Press("id:publish")
	app.WaitFor("id:publish-form-submit", wait)
	app.Press("id:publish-form-submit")
	app.WaitFor("text:/Unexpected token/", wait)
}

// TestReadOnlyCode says why the code of several modules is only shown, and what stands in the way of a change.
func TestReadOnlyCode(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "code")
	app.WaitFor("id:read-only", wait)
	if app.Exists("id:edit-code") {
		t.Error("several modules can be edited")
	}
	app = start(t, s, 900)
	open(t, app, "auth", "code")
	app.WaitFor("id:edit-code", wait)
	if _, err := workers.NewClient(s.Session()).UploadVersion(t.Context(), account, workers.Upload{Name: "auth", File: "index.js", Source: []byte("export default {}")}, ""); err != nil {
		t.Fatal(err)
	}
	app.Press("id:edit-code")
	app.WaitFor("text:/Deploy it to all traffic first/", wait)
}

// TestLookEdit saves how the code looks while it is changed and before it goes live.
func TestLookEdit(t *testing.T) {
	looks(func(prefix string, width core.Points, env core.Environment) {
		app := show(t, cftest.Demo().Session(), width, env)
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(prefix + name)
		}
		open(t, app, "acme-api", "code")
		app.WaitFor("id:read-only", wait)
		shot("code-read-only")
		app = show(t, cftest.Demo().Session(), width, env)
		open(t, app, "auth", "code")
		app.WaitFor("id:edit-code", wait)
		app.Press("id:edit-code")
		app.WaitFor("id:edit-source", wait)
		app.Type("id:edit-source", "// Sessions last a day.\n")
		shot("code-edit")
		app.Press("id:publish")
		app.WaitFor("id:publish-form-submit", wait)
		app.Type("id:publish-message", "Sessions last a day")
		shot("code-publish")
	})
}
