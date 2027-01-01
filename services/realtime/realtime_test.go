package realtime_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/realtime"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait  = 10 * time.Second
	calls = "id:app >> label:/^acme-calls,/"
	turn  = "id:key >> label:/^production/"
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return realtime.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

func TestClient(t *testing.T) {
	c, ctx := realtime.NewClient(cftest.Demo().Session()), t.Context()
	for _, k := range []struct {
		name   string
		list   func() ([]realtime.Item, error)
		create func(name string) (realtime.Made, error)
		rename func(id, name string) error
		remove func(id string) error
	}{
		{"apps", func() ([]realtime.Item, error) { return c.Apps(ctx, cftest.AccountID) }, func(name string) (realtime.Made, error) { return c.CreateApp(ctx, cftest.AccountID, name) },
			func(id, name string) error { return c.RenameApp(ctx, cftest.AccountID, id, name) }, func(id string) error { return c.DeleteApp(ctx, cftest.AccountID, id) }},
		{"TURN keys", func() ([]realtime.Item, error) { return c.TURNKeys(ctx, cftest.AccountID) }, func(name string) (realtime.Made, error) { return c.CreateTURNKey(ctx, cftest.AccountID, name) },
			func(id, name string) error { return c.RenameTURNKey(ctx, cftest.AccountID, id, name) }, func(id string) error { return c.DeleteTURNKey(ctx, cftest.AccountID, id) }},
	} {
		before, err := k.list()
		if err != nil || len(before) != 2 || before[0].Created.IsZero() || before[0].Name > before[1].Name {
			t.Fatalf("%s: %+v, %v", k.name, before, err)
		}
		made, err := k.create("A new one")
		if err != nil || made.ID == "" || !strings.HasPrefix(made.Secret, "k1") || made.Name != "A new one" {
			t.Fatalf("%s: made %+v, %v", k.name, made, err)
		}
		if err := k.rename(made.ID, "Another name"); err != nil {
			t.Errorf("%s: renaming gives %v", k.name, err)
		}
		if now, err := k.list(); err != nil || len(now) != 3 || !slices.ContainsFunc(now, func(i realtime.Item) bool { return i.ID == made.ID && i.Name == "Another name" }) {
			t.Errorf("%s: %+v, %v", k.name, now, err)
		}
		if err := k.rename("gone", "x"); session.KindOf(err) != session.KindNotFound {
			t.Errorf("%s: renaming what is gone gives %v", k.name, err)
		}
		for range 2 {
			if err := k.remove(made.ID); err != nil {
				t.Errorf("%s: deleting gives %v", k.name, err)
			}
		}
		if now, err := k.list(); err != nil || len(now) != 2 {
			t.Errorf("%s: %+v, %v", k.name, now, err)
		}
	}
}

// TestNoSecret refuses an answer without what nobody can ask for again, and reads a list of nothing.
func TestNoSecret(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/calls/apps", func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{"uid": "1", "name": "x"}) })
	s.Handle("GET /accounts/{account}/calls/apps", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	c := realtime.NewClient(s.Session())
	if made, err := c.CreateApp(t.Context(), cftest.AccountID, "x"); err == nil {
		t.Errorf("made %+v", made)
	}
	if list, err := c.Apps(t.Context(), cftest.AccountID); err != nil || len(list) != 0 {
		t.Errorf("Apps = %+v, %v", list, err)
	}
}

// TestCreate makes an SFU app, whose secret shows once and is copied as one.
func TestCreate(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(calls, wait)
	app.Press("id:add")
	app.WaitFor("id:name-form", wait)
	if app.Enabled("id:name-form-submit") {
		t.Error("an app without a name can be made")
	}
	app.Type("id:item-name", "acme-events")
	app.Press("id:name-form-submit")
	app.WaitFor("id:secret-dialog", wait)
	secret := app.Find("id:made-secret").Text
	app.Press("id:copy-secret")
	if !strings.HasPrefix(secret, "k1") || app.Clipboard != secret || !app.ClipboardSensitive {
		t.Errorf("copied %q of %q, sensitive %v", app.Clipboard, secret, app.ClipboardSensitive)
	}
	app.Press("id:secret-done")
	app.WaitForGone("id:secret-dialog", wait)
	app.WaitFor("id:app >> label:/^acme-events/", wait)
	app.Press("id:app >> label:/^acme-events/")
	app.WaitFor("id:app-page", wait)
	app.WaitFor("text:Shown only when it was created", wait)
	for _, text := range app.Texts() {
		if strings.Contains(text, secret) {
			t.Error("the secret is still there")
		}
	}
}

// TestKey renames a TURN key and deletes it, which takes its page away.
func TestKey(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor("id:tab-keys", wait)
	app.Press("id:tab-keys")
	app.WaitFor(turn, wait)
	app.Type("id:search", "office")
	app.WaitForGone(turn, wait)
	app.Clear("id:search")
	app.WaitFor(turn, wait)
	app.Press(turn)
	app.WaitFor("id:key-page", wait)
	app.Press("id:key-page >> id:rename")
	app.WaitFor("id:name-form", wait)
	if app.Enabled("id:name-form-submit") {
		t.Error("the name it has can be saved")
	}
	app.Clear("id:item-name")
	app.Type("id:item-name", "live")
	app.Press("id:name-form-submit")
	app.WaitForGone("id:name-form", wait)
	app.WaitFor("id:key-page >> text:live", wait)
	app.Press("id:key-page >> id:more")
	app.Press("id:delete")
	app.WaitFor("id:confirm-name", wait)
	app.WaitFor("text:/soon after the credentials/", wait)
	app.Type("id:confirm-name", "live")
	app.Press("id:confirm-action")
	app.WaitForGone("id:key-page", wait)
	app.WaitForGone("id:key >> label:/^live/", wait)
	app.WaitFor("id:key >> label:/^office demo/", wait)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(calls, wait)
	s.Handle("POST /accounts/{account}/calls/apps", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app.Press("id:add")
	app.WaitFor("id:name-form", wait)
	app.Type("id:item-name", "acme-events")
	app.Press("id:name-form-submit")
	app.WaitFor("id:name-form-error", wait)
	app.Press("id:name-form-cancel")
	app.WaitForGone("id:name-form", wait)
	s.Handle("GET /accounts/{account}/calls/turn_keys", func(*cftest.Request) cftest.Response { return cftest.Result([]any{}) })
	app.Press("id:tab-keys")
	app.WaitFor("id:empty", wait)
	s.Handle("GET /accounts/{account}/calls/turn_keys", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("text:/lacks the permission/", wait)
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 360, "zh-Hans", false)
	fits := func(of string) {
		t.Helper()
		app.WaitFor(of, wait)
		if f := app.Find(of).Frame; f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
			t.Errorf("%s goes past the edge: %+v", of, f)
		}
	}
	fits("id:app >> label:/^acme-calls-staging/")
	fits("label:创建 SFU 应用")
	app.Press("id:add")
	app.WaitFor("id:name-form", wait)
	app.Type("id:item-name", "acme-events")
	app.Press("id:name-form-submit")
	fits("id:made-secret")
	fits("label:复制私密密钥")
	app.Press("id:secret-done")
	app.WaitForGone("id:secret-dialog", wait)
	app.Press("id:app >> label:/^acme-calls-staging/")
	fits("id:id")
	fits("id:rename")
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
		dark   bool
	}{"": {900, "en-US", false}, "phone-": {360, "en-US", false}, "dark-": {900, "en-US", true}, "zh-": {900, "zh-Hans", false}, "zh-phone-": {360, "zh-Hans", false}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo().Session(), look.width, look.locale, look.dark)
			shot := func(of string) {
				app.Advance(time.Second)
				app.Screenshot(name + of)
			}
			app.WaitFor(calls, wait)
			shot("realtime")
			app.Press("id:add")
			app.WaitFor("id:name-form", wait)
			app.Type("id:item-name", "acme-events")
			shot("realtime-create")
			app.Press("id:name-form-submit")
			app.WaitFor("id:secret-dialog", wait)
			shot("realtime-secret")
			app.Press("id:secret-done")
			app.WaitForGone("id:secret-dialog", wait)
			app.Press("id:tab-keys")
			app.WaitFor(turn, wait)
			shot("realtime-keys")
			app.Press(turn)
			app.WaitFor("id:key-page", wait)
			shot("realtime-key")
		})
	}
}
