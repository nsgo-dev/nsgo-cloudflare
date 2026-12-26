package k2_test

import (
	"net/http"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/k2"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait = 5 * time.Second
	row  = "id:stream-" + cftest.K2StreamID
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return k2.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 860), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

func press(app *nsgotest.App, selectors ...string) {
	for _, s := range selectors {
		app.WaitUntil(wait, func() bool { return app.Exists(s) && app.Enabled(s) })
		app.Press(s)
	}
}

func open(t *testing.T, s *session.Session, row string) *nsgotest.App {
	t.Helper()
	app := start(t, s, 900, "en-US", false)
	press(app, row)
	app.WaitFor("id:stream-page", wait)
	return app
}

func TestList(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(row+" >> text:Workers, HTTP", wait)
	app.WaitFor(row+" >> text:7 days", wait)
	app.Type("id:search", "page")
	app.WaitForGone(row, wait)
	app.WaitFor("text:page_views", wait)
	app.Type("id:search", "zzz")
	app.WaitFor("id:no-match", wait)
}

func TestDetail(t *testing.T) {
	app := open(t, cftest.Demo().Session(), row)
	for _, want := range []string{"text:With an API token", "text:/^7 days$/", "id:endpoint", "text:Up to date", "text:1,284 records behind", "text:/^From the oldest record. Created /"} {
		app.WaitFor("id:stream-page >> "+want, wait)
	}
	press(app, "id:stream-page >> label:Back", "text:page_views")
	app.WaitFor("id:http >> text:Anyone", wait)
	app.WaitFor("text:https://example.com, https://shop.example.com", wait)
	app.WaitFor("text:No subscriptions", wait)
}

func TestCreate(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	press(app, "id:add")
	app.WaitFor("id:stream-form", wait)
	app.Type("id:stream-name", "raw-clicks")
	app.WaitFor("text:Up to 128 letters, digits and underscores", wait)
	app.Clear("id:stream-name")
	app.Type("id:stream-name", "clicks")
	press(app, "id:stream-workers")
	app.WaitFor("id:one-input", wait)
	if app.Enabled("id:stream-form-submit") {
		t.Error("a stream that nothing writes to can be created")
	}
	press(app, "id:stream-http")
	app.WaitForGone("id:one-input", wait)
	press(app, "id:stream-auth")
	app.WaitFor("id:open-note", wait)
	press(app, "id:stream-retention", "id:keep-1h0m0s")
	app.WaitUntil(wait, func() bool { return !app.Exists("role:option") })
	// What is typed and not entered counts.
	app.Type("id:stream-origins", "shop.example.com/cart")
	press(app, "id:stream-form-submit")
	for _, want := range []string{"text:clicks", "text:Anyone", "text:https://shop.example.com", "text:1 hour"} {
		app.WaitFor("id:stream-page >> "+want, wait)
	}
}

// TestUnsaved asks before what was typed is lost, also without a name, and not when nothing was.
func TestUnsaved(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	press(app, "id:add", "id:stream-http")
	app.WaitFor("id:stream-origins", wait)
	app.Type("id:stream-origins", "shop.example.com")
	press(app, "id:stream-form-cancel", "id:confirm-action")
	app.WaitForGone("id:stream-form", wait)
	press(app, "id:add", "id:stream-form-cancel")
	app.WaitForGone("id:stream-form", wait)
}

func TestEdit(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := open(t, s.Session(), row)
	press(app, "id:edit")
	app.WaitFor("id:stream-form", wait)
	if app.Exists("id:stream-name") || app.Enabled("id:stream-form-submit") {
		t.Error("the name can change, or nothing be saved")
	}
	press(app, "id:stream-http")
	app.WaitForGone("id:stream-auth", wait)
	no := s.Fail(faulty.Writes, faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	press(app, "id:stream-form-submit")
	app.WaitFor("id:stream-form-error", wait)
	no.Stop()
	press(app, "id:stream-form-submit")
	app.WaitForGone("id:stream-form", wait)
	app.WaitFor("id:http >> text:Off", wait)
}

// TestEditElsewhere refuses to undo a change made meanwhile, and keeps one of something else.
func TestEditElsewhere(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s.Session(), row)
	elsewhere := func(change func(*k2.Settings)) {
		t.Helper()
		if _, err := k2.NewClient(s.Session()).Update(t.Context(), cftest.AccountID, cftest.K2StreamID, func(s *k2.Settings) error { change(s); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	press(app, "id:edit", "id:stream-workers")
	elsewhere(func(s *k2.Settings) { s.Retention = time.Hour })
	press(app, "id:stream-form-submit")
	app.WaitForGone("id:stream-form", wait)
	app.WaitFor("id:stream-page >> text:1 hour", wait)
	press(app, "id:edit", "id:stream-auth")
	elsewhere(func(s *k2.Settings) { s.HTTP.Origins = []string{"*"} })
	press(app, "id:stream-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
}

// TestEditLost shows what became of a change whose answer never came.
func TestEditLost(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := open(t, s.Session(), row)
	press(app, "id:edit", "id:stream-http")
	lost := s.Fail(faulty.Writes, faulty.Lost)
	press(app, "id:stream-form-submit")
	app.WaitFor("text:/It may have been done all the same/", wait)
	lost.Stop()
	press(app, "id:stream-form-cancel", "id:confirm-action")
	app.WaitFor("id:http >> text:Off", wait)
}

func TestDelete(t *testing.T) {
	app := open(t, cftest.Demo().Session(), row)
	press(app, "id:more", "id:delete")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "orders")
	press(app, "id:confirm-action")
	app.WaitForGone("id:stream-page", wait)
	app.WaitForGone(row, wait)
}

func TestFailure(t *testing.T) {
	s := faulty.New(cftest.Demo())
	refused := faulty.Refused(http.StatusForbidden, 10000, "Authentication error")
	list := s.Fail(faulty.At(http.MethodGet, "/k2/streams"), refused)
	readers := s.Fail(faulty.At(http.MethodGet, "/subscriptions"), refused)
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:/lacks the permission/", wait)
	list.Stop()
	press(app, "id:retry", row)
	// The stream shows without its subscriptions.
	app.WaitFor("id:endpoint", wait)
	app.WaitFor("text:/lacks the permission/", wait)
	readers.Stop()
	press(app, "id:stream-page >> id:retry")
	app.WaitFor("id:subscription >> nth=0", wait)
}

// TestPhone keeps every control of the pages and the dialog within 360 points, each with a name.
func TestPhone(t *testing.T) {
	const width = 360
	app := start(t, cftest.Demo().Session(), width, "zh-Hans", false)
	within := func(where string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			app.WaitFor(id, wait)
			if f := app.Find(id).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > width {
				t.Errorf("%s: %s reaches from %v to %v", where, id, f.Origin.X, f.Origin.X+f.Size.Width)
			}
		}
	}
	within("list", "id:search", "label:创建流", row)
	press(app, row)
	within("stream", "label:编辑", "label:更多", "label:复制 地址", "label:复制 ID", "id:subscription >> nth=0")
	press(app, "id:edit")
	within("form", "label:记录保留时长", "label:允许 Worker 写入", "label:允许通过 HTTP 写入", "label:写入需要 API 令牌", "label:允许的网站", "id:stream-form-submit")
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
			shoot := func(picture string) {
				app.Advance(time.Second)
				app.Screenshot(name + picture)
			}
			app.WaitFor(row, wait)
			shoot("streams")
			press(app, "id:add", "id:stream-http", "id:stream-auth")
			app.WaitFor("id:open-note", wait)
			shoot("create-stream")
			press(app, "id:stream-form-cancel", "id:confirm-action")
			app.WaitForGone("id:stream-form", wait)
			press(app, row)
			app.WaitFor("id:subscription >> nth=0", wait)
			shoot("stream")
			press(app, "id:edit")
			app.WaitFor("id:stream-form", wait)
			shoot("edit-stream")
		})
	}
}
