package browser_test

import (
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/browser"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait = 10 * time.Second
	back = "label:/^(Back|返回)$/"
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return browser.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

// saved returns what the next press on Save writes, and under which name.
func saved(t *testing.T, app *nsgotest.App) (name, text string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "saved")
	app.SaveFile = func(r nsgotest.FileSave) string { name = r.Name; return path }
	app.Press("id:save")
	app.WaitUntil(wait, func() bool { data, err := os.ReadFile(path); text = string(data); return err == nil && text != "" })
	return name, text
}

// open has Cloudflare open address, and leaves the test on the page that shows what came of it.
func open(app *nsgotest.App, address string) {
	app.WaitFor("id:add", wait)
	app.Press("id:add")
	app.WaitFor("id:run-form", wait)
	app.Clear("id:run-address")
	app.Type("id:run-address", address)
	app.Press("id:run-form-submit")
	app.WaitForGone("id:run-form", wait)
	app.WaitFor("id:run-page", wait)
}

// crawl starts a crawl of example.com and leaves the test on its page.
func crawl(app *nsgotest.App) {
	app.WaitFor("id:tab-crawls", wait)
	app.Press("id:tab-crawls")
	app.WaitFor("id:no-crawls", wait)
	app.Press("id:add")
	app.WaitFor("id:crawl-form", wait)
	app.Type("id:crawl-address", "example.com/?key=5ecret")
	app.Press("id:crawl-form-submit")
	app.WaitForGone("id:crawl-form", wait)
	app.WaitFor("id:crawl-page", wait)
}

// choose picks an option of a select.
func choose(app *nsgotest.App, field, option string) {
	app.Press("id:" + field)
	app.WaitFor("id:"+option, wait)
	app.Press("id:" + option)
	app.WaitForGone("id:"+option, wait)
}

// TestScreenshot takes a picture of a page and saves it.
func TestScreenshot(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("id:add", wait)
	app.Press("id:add")
	app.WaitFor("id:run-form", wait)
	app.Type("id:run-address", "no address")
	app.WaitFor("text:/such as https:/", wait)
	if app.Enabled("id:run-form-submit") {
		t.Fatal("what is no address can be opened")
	}
	app.Press("id:run-form-cancel")
	app.WaitForGone("id:run-form", wait)
	open(app, "example.com")
	app.WaitFor("id:picture", wait)
	app.WaitFor("text:/1.8 seconds of browser time/", wait)
	if name, text := saved(t, app); name != "example.com.png" || !strings.HasPrefix(text, "\x89PNG") {
		t.Fatalf("saved %s: %.20q", name, text)
	}
	app.Press(back)
	app.WaitForGone("id:run-page", wait)
	app.Press("id:tab-pages")
	app.WaitFor("id:run >> label:/^https:..example.com/", wait)
	app.Press("id:run >> label:/^https:..example.com/")
	app.WaitFor("id:picture", wait)
}

// TestOutputs makes the other things of a page.
func TestOutputs(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor("id:add", wait)
	for _, o := range []struct{ output, shows, file, copies string }{
		{"markdown", "id:text", "example.com.md", "# Acme"},
		{"content", "id:text", "example.com.html", "<!doctype html>"},
		{"pdf", "id:pdf", "example.com.pdf", ""},
		{"links", "id:link >> text:/standing-desk/", "example.com.txt", "https://example.com/\n"},
	} {
		app.Press("id:add")
		app.WaitFor("id:run-form", wait)
		choose(app, "run-output", "output-"+o.output)
		app.Clear("id:run-address")
		app.Type("id:run-address", "https://example.com/")
		app.Press("id:run-form-submit")
		app.WaitForGone("id:run-form", wait)
		app.WaitFor(o.shows, wait)
		if name, text := saved(t, app); name != o.file || !strings.HasPrefix(text, o.copies) {
			t.Fatalf("%s saved %s: %.40q", o.output, name, text)
		}
		if o.copies != "" {
			app.Press("id:run-page >> label:/^Copy (Markdown|HTML|Links)$/")
			if !strings.HasPrefix(app.Clipboard, o.copies) {
				t.Errorf("%s copied %q", o.output, app.Clipboard)
			}
		}
		app.Press(back)
		app.WaitForGone("id:run-page", wait)
	}
}

// TestRefused says what Cloudflare says of a page that does not open, in the form.
func TestRefused(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor("id:add", wait)
	app.Press("id:add")
	app.WaitFor("id:run-form", wait)
	app.Type("id:run-address", "https://nowhere.invalid")
	app.Press("id:run-form-submit")
	app.WaitFor("id:run-form-error", wait)
	app.WaitFor("text:/ERR_NAME_NOT_RESOLVED/", wait)
}

// TestCrawling follows a crawl to its end, reads a page of it and finds it again when the view comes back.
func TestCrawling(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	crawl(app)
	app.WaitFor("id:progress", wait)
	app.WaitUntil(time.Minute, func() bool { return app.Exists("id:page >> label:/^Acme.*Completed/") })
	if !app.Exists("id:progress") || !app.Exists("id:page >> label:/Queued/ >> nth=0") {
		t.Fatal("no page showed before the crawl was over")
	}
	app.WaitUntil(time.Minute, func() bool { return app.Exists("text:/^8 of 8 pages/") })
	app.WaitForGone("id:progress", wait)
	app.WaitFor("id:page >> label:/^How to assemble a desk.*Completed/", wait)
	app.Press("id:page >> label:/^How to assemble a desk/")
	app.WaitFor("id:crawled-page", wait)
	app.WaitFor("id:text", wait)
	if name, text := saved(t, app); name != "How to assemble a desk.md" || !strings.HasPrefix(text, "# How") {
		t.Fatalf("saved %s: %.40q", name, text)
	}
	app.Press("id:crawled-page >> " + back)
	app.WaitForGone("id:crawled-page", wait)
	choose(app, "show", "show-errored")
	app.WaitForGone("id:page >> label:/^How to assemble a desk/", wait)
	app.Press("id:page >> label:/spring-sale/")
	app.WaitFor("text:/HTTP 404 · The page answered with an error/", wait)
	app.Press("id:crawled-page >> " + back)
	app.WaitForGone("id:crawled-page", wait)
	app.Press("id:crawl-page >> " + back)
	app.WaitForGone("id:crawl-page", wait)
	app.WaitFor("id:crawl >> label:/^https:..example.com.*Completed/", wait)
	storage := app.Storage()
	for _, key := range storage.Keys() {
		if v, _ := storage.GetItem(key); strings.Contains(v, "5ecret") {
			t.Error("what the address had in its query is kept")
		}
	}
	app.Press("id:crawl >> label:/^https:..example.com/")
	app.WaitFor("id:crawl-page", wait)
	app.Press("id:crawl-page >> id:more")
	app.Press("id:forget")
	app.WaitForGone("id:crawl-page", wait)
	app.WaitFor("id:no-crawls", wait)
}

// TestCrawlAgain goes on following a crawl once the user refreshes after a failure, and forgets none that an answer says nothing of.
func TestCrawlAgain(t *testing.T) {
	s := cftest.Demo()
	asked, state := 0, any("running")
	s.Handle("GET /accounts/{account}/browser-rendering/crawl/{id}", func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Get("limit") == "1" {
			if asked++; asked == 2 {
				return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
			}
			if asked > 3 {
				state = "completed"
			}
		}
		return cftest.Result(map[string]any{"id": r.PathValue("id"), "status": state, "total": 1, "finished": 0, "records": []any{}})
	})
	app := start(t, s.Session(), 900, "en-US", false)
	crawl(app)
	app.WaitFor("id:progress", wait)
	app.WaitUntil(time.Minute, func() bool { return asked >= 2 })
	app.Advance(time.Second)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:crawl-page >> id:refresh") })
	app.Press("id:crawl-page >> id:refresh")
	app.WaitUntil(time.Minute, func() bool { return !app.Exists("id:progress") })
	app.Press("id:crawl-page >> id:more")
	app.Press("id:forget")
	app.WaitForGone("id:crawl-page", wait)

	asked, state = 4, "running"
	s.Handle("GET /accounts/{account}/browser-rendering/crawl/{id}", func(r *cftest.Request) cftest.Response {
		asked++
		return cftest.Result(map[string]any{"status": state})
	})
	crawl(app)
	app.WaitFor("id:progress", wait)
	app.Press("id:crawl-page >> " + back)
	app.WaitForGone("id:crawl-page", wait)
	state = nil
	before := asked
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitUntil(wait, func() bool { return asked > before })
	app.Advance(time.Second)
	if !app.Exists("id:crawl") {
		t.Error("the crawl is forgotten, which nothing but this device knows of")
	}
}

// TestCancelCrawl stops a crawl, and opens one by its ID.
func TestCancelCrawl(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	crawl(app)
	app.WaitFor("id:progress", wait)
	app.Press("id:crawl-page >> id:more")
	app.Press("id:copy-id")
	id := app.Clipboard
	app.Press("id:crawl-page >> id:more")
	app.Press("id:cancel")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:crawl-page >> text:Cancelled >> nth=0", wait)
	app.Press("id:crawl-page >> id:more")
	app.Press("id:forget")
	app.WaitForGone("id:crawl-page", wait)
	app.Press("id:more")
	app.Press("id:find")
	app.WaitFor("id:find-form", wait)
	app.Type("id:find-id", "nothing")
	app.Press("id:find-form-submit")
	app.WaitFor("id:find-form-error", wait)
	app.Clear("id:find-id")
	app.Type("id:find-id", id)
	app.Press("id:find-form-submit")
	app.WaitFor("id:crawl-page", wait)
	app.WaitFor("id:crawl-page >> text:/^https:..example.com/ >> nth=0", wait)
}

// TestSessionClose ends the browser that something holds.
func TestSessionClose(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("id:session >> text:In use", wait)
	app.WaitFor("id:session >> text:Browser crashed", wait)
	app.Type("id:search", "crash")
	app.WaitForGone("id:session >> text:In use", wait)
	app.Clear("id:search")
	app.WaitFor("id:session >> text:In use", wait)
	// A table keeps its rows in no set order, so the button is named.
	app.Press("label:/^Close session: 5c2029cc/")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:session >> text:In use", wait)
	app.WaitUntil(wait, func() bool { return !app.Exists("id:session >> text:Closing") })
	if !slices.ContainsFunc(s.Requests(), func(r string) bool {
		return strings.HasPrefix(r, "DELETE ") && strings.Contains(r, "/devtools/browser/")
	}) {
		t.Fatal("nothing asked Cloudflare to close it")
	}
}

// TestSessionStays lets the user close a session again that Cloudflare did not close.
func TestSessionStays(t *testing.T) {
	s := cftest.Demo()
	s.Handle("DELETE /accounts/{account}/browser-rendering/devtools/browser/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"status":"closing"}`))
	})
	app := start(t, s.Session(), 900, "en-US", false)
	const button = "label:/^Close session: 5c2029cc/"
	app.WaitFor(button, wait)
	app.Press(button)
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:session >> text:Closing", wait)
	app.WaitForGone(button, wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor(button, wait)
}

// TestOutcome says in words why a page of a crawl has no text, and opens a site by a name that is not ASCII as browsers do.
func TestOutcome(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/browser-rendering/crawl/{id}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": r.PathValue("id"), "status": "completed", "total": 1, "finished": 1, "records": []any{map[string]any{"url": "https://example.com/odd", "status": "errored", "outcome": "format_generation_error"}}})
	})
	app := start(t, s.Session(), 900, "en-US", false)
	crawl(app)
	app.WaitFor("id:page >> label:/odd/", wait)
	app.Press("id:page >> label:/odd/")
	app.WaitFor("text:/could not be turned into this format/", wait)
	app.Press("id:crawled-page >> " + back)
	app.WaitForGone("id:crawled-page", wait)
	app.Press("id:crawl-page >> " + back)
	app.WaitForGone("id:crawl-page", wait)
	app.Press("id:tab-sessions")
	open(app, "bücher.example")
	app.WaitFor("id:run-page >> text:https://xn--bcher-kva.example", wait)
}

// TestFailure shows a refusal in place of the sessions, and gets over it.
func TestFailure(t *testing.T) {
	s := cftest.Demo()
	const list = "GET /accounts/{account}/browser-rendering/devtools/session"
	s.Handle(list, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:/lacks the permission/", wait)
	// An answer with holes in it still shows.
	s.Handle(list, func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`[{"sessionId":"bare"},{"sessionId":"null","startTime":null,"endTime":null,"closeReasonText":null}]`))
	})
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("id:session-bare", wait)
	app.WaitFor("id:session-null", wait)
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
	fits("id:session >> text:使用中")
	open(app, "https://example.com/a/rather/long/address/that/does/not/fit/on/one/line/of/a/phone")
	fits("id:picture")
	fits("id:address")
	app.Press(back)
	app.WaitForGone("id:run-page", wait)
	crawl(app)
	fits("id:progress")
	fits("id:page >> label:/^Acme/")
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
			app.WaitFor("id:session >> text:/^(Browser crashed|浏览器崩溃)$/", wait)
			shot("browser")
			app.Press("id:add")
			app.WaitFor("id:run-form", wait)
			app.Type("id:run-address", "https://example.com/")
			shot("browser-open")
			app.Press("id:run-form-submit")
			app.WaitFor("id:picture", wait)
			shot("browser-screenshot")
			app.Press(back)
			app.WaitForGone("id:run-page", wait)
			app.Press("id:add")
			app.WaitFor("id:run-form", wait)
			choose(app, "run-output", "output-markdown")
			app.Press("id:run-form-submit")
			app.WaitFor("id:text", wait)
			shot("browser-markdown")
			app.Press(back)
			app.WaitForGone("id:run-page", wait)
			app.Press("id:tab-pages")
			app.WaitFor("id:run", wait)
			shot("browser-pages")
			app.Press("id:tab-crawls")
			app.WaitFor("id:no-crawls", wait)
			app.Press("id:add")
			app.WaitFor("id:crawl-form", wait)
			app.Type("id:crawl-address", "https://example.com/")
			shot("browser-crawl-form")
			app.Press("id:crawl-form-submit")
			app.WaitFor("id:crawl-page", wait)
			app.WaitFor("id:progress", wait)
			app.WaitFor("id:page >> label:/^Acme/", wait)
			shot("browser-crawl")
			app.Press(back)
			app.WaitForGone("id:crawl-page", wait)
			shot("browser-crawls")
		})
	}
}
