package durableobjects_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects"
)

// start shows the namespaces of the demo's account, in English on a desktop unless env says otherwise.
func start(t *testing.T, s *cftest.Server, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	env.OS, env.Idiom = core.OSMacOS, core.IdiomDesktop
	if env.Locale == "" {
		env.Locale = "en-US"
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node {
		return durableobjects.View{Session: s.Session(), AccountID: account}
	}, nsgotest.Size(width, 800), nsgotest.Environment(env))
}

// namespace goes to a namespace's page.
func namespace(t *testing.T, app *nsgotest.App, id string) {
	t.Helper()
	app.WaitFor("id:namespace-"+id, wait)
	app.Press("id:namespace-" + id)
	app.WaitFor("id:namespace-page", wait)
}

// object goes to an object of the namespace shown, by its ID or name.
func object(t *testing.T, app *nsgotest.App, name string) {
	t.Helper()
	app.Press("id:open-object")
	app.WaitFor("id:object-form", wait)
	app.Type("id:object-name", name)
	app.Press("id:object-form-submit")
	app.WaitFor("id:object-page", wait)
	app.WaitForGone("id:object-form", wait)
	// The namespace's page, with metrics of its own, is there until this one has slid in.
	app.WaitForGone("id:metric-duration >> nth=1", wait)
}

// write puts text in the console in place of what it holds.
func write(app *nsgotest.App, sql string) {
	app.Focus("id:sql")
	app.Key("mod+a")
	app.Type("id:sql", sql)
}

func has(app *nsgotest.App, metric, text string) bool {
	return strings.Contains(app.Find("id:metric-"+metric).Props.Label, text)
}

func TestList(t *testing.T) {
	app := start(t, cftest.Demo(), 900, core.Environment{})
	app.WaitFor("text:acme-api_ChatRoom", wait)
	app.Type("id:search", "deliverystate")
	app.WaitForGone("text:acme-api_ChatRoom", wait)
	app.WaitFor("text:webhooks_DeliveryState", wait)
	app.Type("id:search", "nothing like it")
	app.WaitFor("id:no-match", wait)
}

func TestListFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET "+base, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 390, core.Environment{})
	app.WaitFor("id:failure", wait)
	s.Handle("GET "+base, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

func TestNamespaceMetrics(t *testing.T) {
	app := start(t, cftest.Demo(), 900, core.Environment{})
	namespace(t, app, rooms)
	app.WaitFor("id:chart", wait)
	label := func() string { return app.Find("id:chart").Props.Label }
	if !strings.HasPrefix(label(), "Requests, highest ") {
		t.Fatalf("the chart is %q", label())
	}
	app.WaitUntil(wait, func() bool {
		return !has(app, "requests", "—") && !has(app, "errors", "—") && !has(app, "duration", "—") && has(app, "storage", "MB")
	})
	app.Hover("id:chart")
	app.WaitFor("id:reading", wait)
	before := app.Find("id:metric-requests").Props.Label
	app.Press("id:period-week")
	app.WaitUntil(wait, func() bool {
		l := app.Find("id:metric-requests").Props.Label
		return l != before && !strings.Contains(l, "—")
	})
	for metric, title := range map[string]string{"errors": "Errors, ", "duration": "Duration, ", "storage": "Storage, "} {
		app.Press("id:metric-" + metric)
		app.WaitUntil(wait, func() bool { return app.Exists("id:chart") && strings.HasPrefix(label(), title) })
	}
}

// TestSharedStorage says how many namespaces the storage of the older kind is of.
func TestSharedStorage(t *testing.T) {
	app := start(t, cftest.Demo(), 900, core.Environment{})
	namespace(t, app, legacy)
	app.WaitUntil(wait, func() bool { return has(app, "storage", "Storage, 2 namespaces") })
}

// TestSmallDuration writes what a quiet object took as more than nothing.
func TestSmallDuration(t *testing.T) {
	s := cftest.Demo()
	groups(s, "durableObjectsPeriodicGroups", time.Hour, map[string]any{"sum": map[string]any{"duration": 0.00321}}, map[string]any{})
	app := start(t, s, 900, core.Environment{})
	namespace(t, app, rooms)
	app.WaitUntil(wait, func() bool { return !has(app, "duration", "—") })
	if !has(app, "duration", "0.0032") {
		t.Fatalf("the tile says %q", app.Find("id:metric-duration").Props.Label)
	}
}

// TestMetricRefused keeps the other numbers when one dataset is refused.
func TestMetricRefused(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL("durableObjectsPeriodicGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"account does not have access to the path"}]}`))
	})
	app := start(t, s, 900, core.Environment{})
	namespace(t, app, rooms)
	app.WaitFor("id:chart", wait)
	app.Press("id:metric-duration")
	app.WaitFor("id:failure", wait)
	if !has(app, "duration", "—") {
		t.Fatal("a refused number shows")
	}
	app.Press("id:metric-errors")
	app.WaitFor("id:chart", wait)
}

func TestEmptyNamespace(t *testing.T) {
	app := start(t, cftest.Demo(), 900, core.Environment{})
	namespace(t, app, "e05c64d92b8a4f73915d7ab3c2f8061e")
	app.WaitFor("id:no-data", wait)
	app.Press("id:tab-objects")
	app.WaitFor("id:no-objects", wait)
}

func TestObjectList(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, core.Environment{})
	namespace(t, app, rooms)
	app.Press("id:tab-objects")
	app.WaitFor("text:1,000 objects loaded, more follow", wait)
	app.Press("id:with-data")
	app.WaitFor("text:/^8[0-9][0-9] of 1,000 loaded$/", wait)
	app.Press("id:load-more")
	app.WaitFor("text:/ of 1,240 loaded$/", wait)
	app.WaitForGone("id:load-more", wait)
	app.Press("id:with-data")
	app.WaitFor("text:1,240 objects", wait)
	empty := data(t, s, rooms, false)
	app.WaitFor("id:object-"+empty, wait)
	app.Press("id:object-" + empty + " >> label:Copy " + empty)
	if app.Clipboard != empty {
		t.Fatalf("the clipboard holds %q", app.Clipboard)
	}
	app.Press("id:object-" + empty)
	app.WaitFor("id:object-page", wait)
	if app.Find("id:object-target").Text != empty {
		t.Fatal("another object opened")
	}
	app.WaitFor("id:details >> text:None", wait)
	app.WaitFor("id:chart", wait)
	if app.Exists("id:metric-storage") {
		t.Fatal("an object has a size")
	}
	app.Press("id:export")
	app.WaitFor("text:/has no stored data/", wait)
	app.Press("label:Back")
	app.WaitForGone("id:object-page", wait)
	app.WaitFor("text:1,240 objects", wait)
}

func TestMoreRefused(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, core.Environment{})
	namespace(t, app, rooms)
	app.Press("id:tab-objects")
	app.WaitFor("id:load-more", wait)
	s.Handle("GET "+base+"/{ns}/objects", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10022, "invalid cursor")
	})
	app.Press("id:load-more")
	app.WaitFor("text:/invalid cursor/", wait)
	app.WaitFor("text:1,000 objects loaded, more follow", wait)
}

func TestOpenObject(t *testing.T) {
	s := cftest.Demo()
	id := data(t, s, legacy, true)
	app := start(t, s, 900, core.Environment{})
	namespace(t, app, legacy)
	app.Press("id:open-object")
	app.WaitFor("id:object-form", wait)
	if app.Enabled("id:object-form-submit") {
		t.Fatal("an object without a name opens")
	}
	app.WaitFor("id:object-jurisdiction", wait)
	app.Type("id:object-name", strings.ToUpper(id))
	app.WaitForGone("id:object-jurisdiction", wait)
	app.Press("id:object-form-submit")
	app.WaitFor("id:object-page", wait)
	if got := app.Find("id:object-target").Text; got != id {
		t.Fatalf("opened %q", got)
	}
	if app.Exists("id:tab-sql") || app.Exists("id:export") {
		t.Fatal("a key-value object has a database")
	}
}

func TestConsole(t *testing.T) {
	app := start(t, cftest.Demo(), 900, core.Environment{})
	app.SaveFile = func(f nsgotest.FileSave) string { return filepath.Join(t.TempDir(), f.Name) }
	namespace(t, app, rooms)
	object(t, app, "lobby")
	app.Press("id:tab-sql")
	app.WaitFor("id:no-results", wait)
	if app.Enabled("id:run") {
		t.Fatal("nothing can be run")
	}
	app.Press("id:tables")
	app.WaitFor("id:result-grid >> text:members >> nth=0", wait)

	write(app, "SELECT id, author, edited_at FROM messages LIMIT 3")
	app.Key("mod+enter")
	app.WaitFor("text:/^3 rows · /", wait)
	app.WaitFor("id:result-grid >> text:NULL >> nth=0", wait)
	app.Press("id:copy-csv")
	if !strings.HasPrefix(app.Clipboard, "id,author,edited_at\n1,mika,\n2,jonas,\n3,ada,1") {
		t.Fatalf("the clipboard holds %q", app.Clipboard)
	}
	app.Press("id:save-csv")
	if len(app.Saves) != 1 || app.Saves[0].Name != "lobby.csv" || string(app.Saves[0].Data) != app.Clipboard {
		t.Fatalf("saved %+v", app.Saves)
	}
	app.Press("id:result-grid >> text:jonas")
	app.WaitFor("id:row-info", wait)
	if got := app.Find("id:value-edited_at").Text; got != "NULL" {
		t.Fatalf("the row has %q", got)
	}
	app.Key("escape")
	app.WaitForGone("id:row-info", wait)

	// An error keeps what the statements before it answered.
	write(app, "SELECT name FROM members; SELEC 1")
	app.Press("id:run")
	app.WaitFor(`text:/near "SELEC": syntax error/`, wait)
	app.WaitFor("id:result-grid >> text:ada", wait)
	write(app, "SELECT name FROM members LIMIT 0")
	app.WaitForGone("id:sql-error", wait)
	app.Press("id:run")
	app.WaitFor("id:no-rows", wait)

	// What takes every row away asks first.
	write(app, "DELETE FROM messages")
	app.Press("id:run")
	app.WaitFor("text:Changes every row: DELETE FROM messages", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", wait)
	if app.Exists("id:done") {
		t.Fatal("the statement ran unasked")
	}
	app.Press("id:run")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("text:/ 24 written$/", wait)

	write(app, "SELECT count(*) FROM messages; SELECT count(*) FROM members")
	app.Press("id:run")
	app.WaitFor("id:result", wait)
	app.WaitFor("id:result-grid >> text:3", wait)
	app.Press("id:result")
	app.WaitFor("text:1. SELECT count(*) FROM messages", wait)
	app.Press("text:1. SELECT count(*) FROM messages")
	app.WaitFor("id:result-grid >> text:0", wait)
}

func TestQueryRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST "+base+"/{ns}/query/v2", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 390, core.Environment{})
	namespace(t, app, rooms)
	object(t, app, "lobby")
	app.Press("id:tab-sql")
	app.Press("id:tables")
	app.WaitFor("id:sql-error", wait)
	if app.Find("id:sql-error-text").Text == "" {
		t.Fatal("the refusal has no words")
	}
}

// TestRefusedRun leaves no earlier answer under an error it is not of, and holds what never ran.
func TestRefusedRun(t *testing.T) {
	holds := &kit.Holds{}
	s := cftest.Demo()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.HoldsKey.Provide(cx, holds)
		return durableobjects.View{Session: s.Session(), AccountID: account}
	}, nsgotest.Size(900, 800), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	namespace(t, app, rooms)
	object(t, app, "lobby")
	app.Press("id:tab-sql")
	write(app, "SELECT name FROM members")
	app.Press("id:run")
	app.WaitFor("id:result-grid", wait)
	write(app, "SELEC author FROM messages")
	app.Press("id:run")
	app.WaitFor("id:sql-error", wait)
	if !holds.Any() {
		t.Error("leaving loses a refused statement unasked")
	}
	write(app, "SELECT name FROM members")
	app.Press("id:run")
	app.WaitFor("id:result-grid", wait)
	s.Handle("POST "+base+"/{ns}/query/v2", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	write(app, "SELECT author FROM messages")
	app.Press("id:run")
	app.WaitFor("id:sql-error", wait)
	if app.Exists("id:result-grid") {
		t.Error("the rows of the run before show under the error")
	}
	if !holds.Any() {
		t.Error("leaving loses a statement that never ran unasked")
	}
}

// TestDraftKept keeps what was written but never run when the object's page is left, for that object alone.
func TestDraftKept(t *testing.T) {
	holds := &kit.Holds{}
	s := cftest.Demo().Session()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.HoldsKey.Provide(cx, holds)
		return durableobjects.View{Session: s, AccountID: account}
	}, nsgotest.Size(900, 800), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	namespace(t, app, rooms)
	object(t, app, "lobby")
	app.Press("id:tab-sql")
	if holds.Any() {
		t.Fatal("nothing written is held")
	}
	write(app, "SELECT author FROM messages")
	if !holds.Any() {
		t.Fatal("leaving loses the draft unasked")
	}
	app.Press("label:Back")
	app.WaitForGone("id:object-page", wait)
	object(t, app, "room-2")
	app.Press("id:tab-sql")
	app.WaitFor("id:no-results", wait)
	if app.Enabled("id:run") {
		t.Fatal("another object has the draft")
	}
	app.Press("label:Back")
	app.WaitForGone("id:object-page", wait)
	object(t, app, "lobby")
	app.Press("id:tab-sql")
	app.WaitFor("id:sql >> text:SELECT author", wait)
	app.Press("id:run")
	app.WaitFor("id:result-grid", wait)
	if holds.Any() {
		t.Fatal("what has run is held")
	}
}

func TestExportView(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, core.Environment{})
	path := filepath.Join(t.TempDir(), "out.zip")
	app.SaveFile = func(nsgotest.FileSave) string { return path }
	namespace(t, app, rooms)
	object(t, app, "lobby")
	app.WaitFor("id:export", wait)
	app.Press("id:export")
	app.WaitUntil(wait, func() bool { return len(app.Saves) > 0 })
	if app.Saves[0].Name != "lobby.zip" {
		t.Fatalf("saved %+v", app.Saves[0])
	}
	app.WaitUntil(wait, func() bool {
		f, err := os.Open(path)
		if err != nil {
			return false
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return false
		}
		whole, err := durableobjects.Complete(f, info.Size())
		return whole && err == nil
	})
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(app.Saves[0].Path), "durable-object-*")); len(left) > 0 {
		t.Fatalf("the export stays behind: %v", left)
	}
	if app.Exists("id:incomplete") {
		t.Fatal("a whole export counts as incomplete")
	}
	answer := func(b []byte) {
		s.Handle("GET "+base+"/{ns}/export", func(*cftest.Request) cftest.Response { return cftest.Raw("application/zip", b) })
	}
	answer([]byte("PK cut short"))
	app.Press("id:export")
	app.WaitFor("text:/cannot be read/", wait)
	if len(app.Saves) != 1 {
		t.Fatal("a broken archive was saved")
	}
	answer(archive(t, "main.sqlite", "main.sqlite-wal", "INCOMPLETE.txt"))
	app.WaitUntil(wait, func() bool { return app.Enabled("id:export") })
	app.Press("id:export")
	app.WaitFor("id:incomplete", wait)
}

// TestExportLeft leaves no copy of the database behind when the page is left as the last of it arrives.
func TestExportLeft(t *testing.T) {
	s := cftest.Demo()
	asked, answer := make(chan struct{}), make(chan struct{})
	whole := archive(t, "main.sqlite")
	s.Handle("GET "+base+"/{ns}/export", func(*cftest.Request) cftest.Response {
		close(asked)
		<-answer
		return cftest.Raw("application/zip", whole)
	})
	var dir string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		dir = cx.CacheDir()
		return durableobjects.View{Session: s.Session(), AccountID: account}
	}, nsgotest.Size(900, 800), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	copies := func() []string { found, _ := filepath.Glob(filepath.Join(dir, "durable-object-*")); return found }
	namespace(t, app, rooms)
	object(t, app, "lobby")
	app.WaitUntil(wait, func() bool { return !has(app, "duration", "—") && !has(app, "requests", "—") })
	app.Press("id:export")
	<-asked
	app.Press("label:Back")
	app.WaitForGone("id:object-page", wait)
	if dir == "" || len(copies()) != 1 {
		t.Fatalf("in %q: %v", dir, copies())
	}
	close(answer)
	app.WaitUntil(wait, func() bool { return len(copies()) == 0 })
	if len(app.Saves) > 0 {
		t.Fatal("a page that is gone asks where to save")
	}
}

// TestExportTime asks for the database as it was at the start of today, by the user's clock.
func TestExportTime(t *testing.T) {
	s := cftest.Demo()
	asked := make(chan string, 1)
	s.Handle("GET "+base+"/{ns}/export", func(r *cftest.Request) cftest.Response {
		asked <- r.URL.Query().Get("timestamp")
		return cftest.Refuse(http.StatusNotFound, 10065, "This Durable Object has no stored data.")
	})
	app := start(t, s, 900, core.Environment{})
	namespace(t, app, rooms)
	object(t, app, "lobby")
	app.WaitFor("id:export-at", wait)
	app.Press("id:export-at")
	now := app.Clock.Now().Local()
	day := "label:" + now.Format("Monday, January 2, 2006")
	app.WaitFor(day, wait)
	app.Press(day)
	app.Key("escape")
	app.Press("id:export")
	app.WaitFor("text:/has no stored data/", wait)
	at, err := time.Parse(time.RFC3339, <-asked)
	if y, m, d := at.Local().Date(); err != nil || at.After(now) || y != now.Year() || m != now.Month() || d != now.Day() {
		t.Fatalf("asked for %v, %v", at, err)
	}
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360, core.Environment{})
	namespace(t, app, rooms)
	app.WaitFor("id:chart", wait)
	within := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			b := app.Find("id:" + id).Bounds()
			if b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360.5 {
				t.Errorf("%s is at %+v", id, b)
			}
		}
	}
	within("metric-requests", "metric-storage", "chart", "open-object", "period-month")
	app.Press("id:tab-objects")
	app.WaitFor("id:load-more", wait)
	within("load-more", "with-data")
	object(t, app, "lobby")
	app.WaitFor("id:chart", wait)
	within("metric-duration", "export")
	app.Press("id:tab-sql")
	app.WaitFor("id:run", wait)
	within("run", "tables")
}

// The button's shortcut takes the room of a window as narrow as a phone, not of the note on what the console costs.
func TestNarrowNote(t *testing.T) {
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return durableobjects.View{Session: cftest.Demo().Session(), AccountID: account}
	}, nsgotest.Size(390, 800), nsgotest.Environment(core.Environment{Locale: "en-US", OS: core.OSLinux, Idiom: core.IdiomDesktop}))
	namespace(t, app, rooms)
	object(t, app, "lobby")
	app.Press("id:tab-sql")
	app.WaitFor("id:run", wait)
	if note := app.Find("text:and is billed").WindowFrame(); note.Size.Width < 150 {
		t.Errorf("two lines of %v points do not hold the note", note.Size.Width)
	}
	if run := app.Find("id:run").WindowFrame(); run.Origin.X < 0 || run.Origin.X+run.Size.Width > 390.5 {
		t.Errorf("run is at %+v", run)
	}
}

func TestLook(t *testing.T) {
	look := func(t *testing.T, width core.Points, env core.Environment) (*nsgotest.App, func(name string)) {
		t.Helper()
		env.OS, env.Idiom = core.OSMacOS, core.IdiomDesktop
		dark := env.Dark
		s := cftest.Demo()
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			if dark {
				cx.SetAppearance(core.AppearanceDark)
			}
			return durableobjects.View{Session: s.Session(), AccountID: account}
		}, nsgotest.Size(width, 800), nsgotest.Environment(env))
		return app, func(name string) {
			t.Helper()
			app.Advance(time.Second)
			app.Screenshot(name)
		}
	}
	walk := func(t *testing.T, app *nsgotest.App, shot func(string), prefix string) {
		t.Helper()
		app.WaitFor("id:namespace-"+rooms, wait)
		shot(prefix + "list")
		namespace(t, app, rooms)
		app.WaitFor("id:chart", wait)
		app.WaitUntil(wait, func() bool { return !has(app, "storage", "—") && !has(app, "duration", "—") })
		shot(prefix + "namespace")
		app.Press("id:tab-objects")
		app.WaitFor("id:load-more", wait)
		shot(prefix + "objects")
		app.Press("id:open-object")
		app.WaitFor("id:object-form", wait)
		shot(prefix + "open")
		app.Type("id:object-name", "lobby")
		app.Press("id:object-form-submit")
		app.WaitFor("id:object-page", wait)
		app.WaitFor("id:chart", wait)
		app.WaitUntil(wait, func() bool { return !has(app, "duration", "—") })
		shot(prefix + "object")
		app.Press("id:tab-sql")
		app.WaitFor("id:no-results", wait)
		app.Press("id:tables")
		app.WaitFor("id:result-grid", wait)
		write(app, "SELECT * FROM messages LIMIT 12")
		app.Press("id:run")
		app.WaitFor("id:result-grid >> text:mika >> nth=0", wait)
		shot(prefix + "sql")
	}
	t.Run("desktop", func(t *testing.T) {
		app, shot := look(t, 940, core.Environment{Locale: "en-US"})
		walk(t, app, shot, "")
		app.Press("id:result-grid >> text:jonas >> nth=0")
		app.WaitFor("id:row-info", wait)
		shot("row")
		app.Key("escape")
		app.WaitForGone("id:row-info", wait)
		write(app, "SELECT count(*) FROM messages; SELEC * FROM members")
		app.Press("id:run")
		app.WaitFor("id:sql-error", wait)
		shot("sql-error")
		write(app, "DELETE FROM messages; DROP TABLE members")
		app.Press("id:run")
		app.WaitFor("id:confirm-action", wait)
		shot("risk")
	})
	t.Run("legacy", func(t *testing.T) {
		app, shot := look(t, 940, core.Environment{Locale: "en-US"})
		namespace(t, app, legacy)
		app.WaitUntil(wait, func() bool { return has(app, "storage", "2 namespaces") })
		app.Press("id:period-month")
		app.Press("id:metric-storage")
		app.WaitUntil(wait, func() bool { return app.Exists("id:chart") && !has(app, "storage", "—") })
		app.Hover("id:chart")
		shot("legacy")
	})
	t.Run("phone", func(t *testing.T) {
		app, shot := look(t, 390, core.Environment{Locale: "en-US"})
		walk(t, app, shot, "phone-")
	})
	t.Run("chinese", func(t *testing.T) {
		app, shot := look(t, 390, core.Environment{Locale: "zh-Hans"})
		walk(t, app, shot, "chinese-")
	})
	t.Run("dark", func(t *testing.T) {
		app, shot := look(t, 940, core.Environment{Locale: "en-US", Dark: true})
		walk(t, app, shot, "dark-")
	})
	t.Run("refused", func(t *testing.T) {
		s := cftest.Demo()
		s.Handle("POST /graphql", func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		})
		app := start(t, s, 940, core.Environment{})
		namespace(t, app, rooms)
		app.WaitFor("id:failure", wait)
		app.Advance(time.Second)
		app.Screenshot("refused")
	})
}
