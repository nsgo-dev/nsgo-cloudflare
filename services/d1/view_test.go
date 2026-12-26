package d1_test

import (
	"bytes"
	"errors"
	"io"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// The app's catalog decides which languages show: this one is an app's in both.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

// start shows the databases of the demo's account, in English on a desktop unless env says otherwise.
func start(t *testing.T, s *session.Session, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	env.OS, env.Idiom = core.OSMacOS, core.IdiomDesktop
	if env.Locale == "" {
		env.Locale = "en-US"
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node { return d1.View{Session: s, AccountID: account} }, nsgotest.Size(width, 700), nsgotest.Environment(env))
}

// open goes to a table of a database, or to the database alone without one.
func open(t *testing.T, app *nsgotest.App, db, table string) {
	t.Helper()
	app.WaitFor("text:"+db, wait)
	app.Press("text:" + db)
	app.WaitFor("id:tabs", wait)
	if table == "" {
		return
	}
	app.WaitFor("id:table-"+table, wait)
	app.Press("id:table-" + table)
	app.WaitFor("id:grid", wait)
}

// fill puts text in a field in place of what it holds.
func fill(app *nsgotest.App, field, text string) {
	app.Focus(field)
	app.Key("mod+a")
	app.Type(field, text)
}

func TestCreateAndDeleteDatabase(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	app.WaitFor("text:acme-prod", wait)
	app.Press("id:create")
	if app.Enabled("id:database-form-submit") {
		t.Fatal("a database without a name can be made")
	}
	app.Type("id:database-name", "acme-prod")
	app.Press("id:database-form-submit")
	app.WaitFor("id:database-form-error", wait)
	fill(app, "id:database-name", "reports")
	app.Press("id:database-form-submit")
	app.WaitFor("id:no-tables", wait)
	app.Press("id:tab-settings")
	app.Press("id:delete")
	if app.Enabled("id:confirm-action") {
		t.Fatal("the database is deleted without its name")
	}
	app.Type("id:confirm-name", "reports")
	app.Press("id:confirm-action")
	app.WaitFor("text:legacy-import", wait)
	app.WaitForGone("text:reports", wait)
}

func TestSearch(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	app.WaitFor("text:acme-prod", wait)
	app.Type("id:search", "legacy")
	app.WaitForGone("text:acme-prod", wait)
	fill(app, "id:search", "nothing like it")
	app.WaitFor("id:no-match", wait)
}

// TestBrowse reads a table a page at a time, in the order asked for.
func TestBrowse(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "users")
	app.WaitFor("text:First 100 rows", wait)
	app.Press("id:load-more")
	app.WaitFor("text:First 200 rows", wait)
	app.Press("id:load-more")
	app.WaitFor("text:240 rows", wait)
	if app.Exists("id:load-more") {
		t.Fatal("there are more rows to load than all")
	}
	app.Press("id:sort:c0")
	app.WaitFor("text:First 100 rows", wait)
	app.Press("id:sort:c0")
	app.WaitFor("id:grid >> text:240 >> nth=0", wait)
	if app.Exists("text:240 rows") {
		t.Fatal("another order keeps the rows of the last")
	}
}

func TestEditRow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "users")
	app.WaitFor("text:bruno2@example.com", wait)
	app.Press("text:bruno2@example.com")
	app.WaitFor("id:row-form", wait)
	if app.Enabled("id:row-form-submit") {
		t.Fatal("a row nobody changed can be saved")
	}
	fill(app, "id:field-email", "bruno@example.org")
	app.Press("id:null-name")
	app.Press("id:row-form-submit")
	app.WaitFor("id:grid >> text:bruno@example.org", wait)
	c := d1.NewClient(s.Session())
	r, err := c.Query(t.Context(), account, prod, "SELECT id, email, name FROM users LIMIT 2")
	if err != nil || r.Rows[1][1].Text != "bruno@example.org" || !r.Rows[1][2].IsNull() {
		t.Fatalf("the row holds %+v, %v", r.Rows, err)
	}

	// The dialog holds the address too until it has faded out.
	app.WaitForGone("id:row-form", wait)
	app.Press("id:grid >> text:bruno@example.org")
	app.Press("id:row-delete")
	app.WaitFor("text:Row 2 of users is deleted for good.", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:grid >> text:bruno@example.org", wait)
	app.WaitFor("text:First 99 rows", wait)
}

// TestLineBreaks changes a word of a text without changing how its other lines end.
func TestLineBreaks(t *testing.T) {
	s := cftest.Demo()
	c := d1.NewClient(s.Session())
	users := table(t, c, prod, "users")
	set := func(value string) {
		t.Helper()
		rows, err := c.Rows(t.Context(), account, prod, users, d1.RowsOptions{Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.UpdateRow(t.Context(), account, prod, users, rows[1], map[string]d1.Value{"name": {Kind: d1.Text, Text: value}}); err != nil {
			t.Fatal(err)
		}
	}
	set("one\r\ntwo\r\nthree")
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "users")
	app.WaitFor("text:bruno2@example.com", wait)
	app.Press("text:bruno2@example.com")
	app.WaitFor("id:row-form", wait)
	// The systems' text fields hand back plain line breaks.
	fill(app, "id:field-name", "one\ntwo\nthree")
	if app.Enabled("id:row-form-submit") {
		t.Error("a row nobody changed can be saved")
	}
	fill(app, "id:field-name", "one\ntwo\nfour")
	app.Press("id:row-form-submit")
	app.WaitForGone("id:row-form", wait)
	r, err := c.Query(t.Context(), account, prod, "SELECT id, email, name FROM users LIMIT 2")
	if err != nil || r.Rows[1][2].Text != "one\r\ntwo\r\nfour" {
		t.Fatalf("the row holds %+v, %v", r.Rows, err)
	}
}

// TestRowChangedMeanwhile keeps what another program wrote to a row since it was read.
func TestRowChangedMeanwhile(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "users")
	app.WaitFor("text:bruno2@example.com", wait)
	app.Press("text:bruno2@example.com")
	app.WaitFor("id:row-form", wait)
	c := d1.NewClient(s.Session())
	users := table(t, c, prod, "users")
	rows, err := c.Rows(t.Context(), account, prod, users, d1.RowsOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.UpdateRow(t.Context(), account, prod, users, rows[1], map[string]d1.Value{"email": {Kind: d1.Text, Text: "theirs@example.com"}}); err != nil {
		t.Fatal(err)
	}
	fill(app, "id:field-email", "mine@example.com")
	app.Press("id:row-form-submit")
	app.WaitFor("id:row-form-error", wait)
	if got := app.Find("id:row-form-error").Text; !strings.Contains(got, "since it was read") {
		t.Fatalf("the dialog says %q", got)
	}
}

// TestLongValue reads a value the grid cut before it shows or saves it.
func TestLongValue(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "events")
	c := d1.NewClient(s.Session())
	events := table(t, c, prod, "events")
	rows, err := c.Rows(t.Context(), account, prod, events, d1.RowsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(rows, func(r d1.Row) bool {
		return slices.ContainsFunc(r.Values, func(v d1.Value) bool { return v.Whole > 0 })
	})
	if at < 0 {
		t.Fatal("the demo has no long value")
	}
	whole, err := c.Row(t.Context(), account, prod, events, rows[at].Key)
	if err != nil {
		t.Fatal(err)
	}
	app.Press("id:grid >> text:" + rows[at].Values[0].Text)
	app.WaitFor("id:row-form", wait)
	for i, col := range events.Columns {
		if rows[at].Values[i].Whole > 0 {
			if got := app.Find("id:field-" + col.Name).Text; got != whole.Values[i].Text {
				t.Fatalf("the field holds %d characters of %d", len(got), len(whole.Values[i].Text))
			}
		}
	}
}

// TestComputedColumn offers no field for what SQLite computes, and finds a row by its two keys.
func TestComputedColumn(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "order_items")
	app.Press("id:grid >> text:/^[0-9]+$/ >> nth=0")
	app.WaitFor("id:row-form", wait)
	app.WaitFor("text:computed", wait)
	if app.Exists("id:field-total") {
		t.Fatal("a computed column can be edited")
	}
}

// TestView shows the rows of a view, which none can change.
func TestView(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "paying_users")
	app.WaitFor("text:Read-only", wait)
	app.Press("id:grid >> text:/@example.com/ >> nth=0")
	app.WaitFor("id:row-info", wait)
	if app.Exists("id:row-form") {
		t.Fatal("a view's row can be edited")
	}
}

func TestHostileTableName(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "legacy-import", "")
	app.WaitFor("id:table", wait)
	app.Press("text:/DROP TABLE users/")
	app.WaitFor("id:grid", wait)
	app.Press("id:more")
	app.Press("id:open-console")
	app.WaitFor("id:run", wait)
	app.Press("id:run")
	app.WaitFor("id:usage", wait)
}

func TestConsole(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	app.SaveFile = func(f nsgotest.FileSave) string { return filepath.Join(t.TempDir(), f.Name) }
	open(t, app, "acme-prod", "")
	app.Press("id:tab-console")
	if app.Enabled("id:run") {
		t.Fatal("nothing can be run")
	}
	write := func(sql string) { fill(app, "id:sql", sql) }
	write("SELECT 1; SELECT id, email FROM users LIMIT 2")
	app.Key("mod+enter")
	app.WaitFor("text:/^2 rows · 2 read/", wait)
	app.Press("id:copy-csv")
	if !strings.HasPrefix(app.Clipboard, "id,email\n1,") {
		t.Fatalf("the clipboard holds %q", app.Clipboard)
	}
	app.Press("id:save-csv")
	if len(app.Saves) != 1 || app.Saves[0].Name != "acme-prod.csv" || string(app.Saves[0].Data) != app.Clipboard {
		t.Fatalf("saved %+v", app.Saves)
	}

	write("SELEC 1")
	app.Press("id:run")
	app.WaitFor(`text:/near "SELEC": syntax error/`, wait)
	if app.Exists("id:result-grid") {
		t.Fatal("the last results stay under an error")
	}

	// What takes every row away asks first.
	write("DELETE FROM order_items")
	app.Press("id:run")
	app.WaitFor("text:Changes every row: DELETE FROM order_items", wait)
	app.Press("id:confirm-cancel")
	if app.Exists("id:changed") {
		t.Fatal("the statement ran unasked")
	}
	app.Press("id:run")
	app.Press("id:confirm-action")
	app.WaitFor("id:changed", wait)

	app.Press("id:history")
	app.WaitFor("text:SELECT 1; SELECT id, email FROM users LIMIT 2", wait)
	app.Press("text:SELECT 1; SELECT id, email FROM users LIMIT 2")
	app.Press("id:run")
	app.WaitFor("id:result", wait)
}

func TestExportView(t *testing.T) {
	app := start(t, signedSession(t, cftest.Demo()), 900, core.Environment{})
	path := filepath.Join(t.TempDir(), "out.sql")
	app.SaveFile = func(nsgotest.FileSave) string { return path }
	open(t, app, "acme-prod", "")
	app.Press("id:tab-settings")
	app.Press("id:export")
	app.WaitUntil(wait, func() bool { return len(app.Saves) > 0 })
	if app.Saves[0].Name != "acme-prod.sql" {
		t.Fatalf("saved %+v", app.Saves[0])
	}
	app.WaitUntil(wait, func() bool { b, _ := os.ReadFile(path); return strings.Contains(string(b), "CREATE TABLE") })
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(app.Saves[0].Path), "d1-export-*")); len(left) > 0 {
		t.Fatalf("the export stays behind: %v", left)
	}
}

func TestRestore(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "")
	app.Press("id:tab-settings")
	app.WaitUntil(wait, func() bool { return app.Find("id:bookmark").Text != "" })
	mark := app.Find("id:bookmark").Text
	app.Type("id:restore-bookmark", mark)
	app.Press("id:restore-to-bookmark")
	app.Type("id:confirm-name", "acme-prod")
	app.Press("id:confirm-action")
	app.WaitFor("id:restore-undo", wait)
	app.Press("id:restore-undo")
	app.Type("id:confirm-name", "acme-prod")
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", wait)
	restores := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, "POST ") && strings.Contains(r, "/time_travel/restore") {
			restores++
		}
	}
	if restores != 2 {
		t.Fatalf("%d restores of 2", restores)
	}
}

// TestFailure says why the databases do not load, and loads them on Retry.
func TestFailure(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/d1/database", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s.Session(), 900, core.Environment{})
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle("GET /accounts/{account}/d1/database", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 390, core.Environment{Locale: "zh-Hans"})
	open(t, app, "acme-prod", "users")
	app.WaitFor("text:前 100 行", wait)
}

// TestChinese says what one statement does and what the database runs on in Chinese.
func TestChinese(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{Locale: "zh-Hans"})
	app.WaitFor("text:acme-prod", wait)
	if app.Exists("text:production") || !app.Exists("text:正式版") {
		t.Error("the list's version is what the API calls it")
	}
	open(t, app, "acme-prod", "")
	app.Press("id:tab-settings")
	if app.Exists("text:production") || !app.Exists("text:正式版") {
		t.Error("the settings' version is what the API calls it")
	}
	app.Press("id:tab-console")
	fill(app, "id:sql", "DELETE FROM order_items")
	app.Press("id:run")
	app.WaitFor("id:confirm", wait)
	if !app.Exists("text:运行这条语句？") {
		t.Error("one statement is asked about as several")
	}
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	s := cftest.Demo()
	look := func(name string, width core.Points, env core.Environment, steps func(app *nsgotest.App, shot func(string))) {
		t.Run(name, func(t *testing.T) {
			app := start(t, s.Session(), width, env)
			steps(app, func(what string) {
				app.Advance(time.Second)
				app.Screenshot(name + "-" + what)
			})
		})
	}
	tour := func(app *nsgotest.App, shot func(string)) {
		app.WaitFor("text:acme-prod", wait)
		shot("databases")
		app.Press("id:menu")
		app.WaitFor("id:undelete", wait)
		app.Press("id:undelete")
		app.WaitFor("id:undelete-id", wait)
		app.Type("id:undelete-id", cftest.D1ForgottenID)
		app.Press("id:undelete-form-submit")
		app.WaitFor("id:undelete-form-error", wait)
		shot("undelete")
		app.Press("id:undelete-form-cancel")
		app.WaitForGone("id:undelete-form", wait)
		app.Press("id:create")
		shot("create")
		app.Press("id:database-form-cancel")
		open(t, app, "acme-prod", "")
		app.WaitFor("id:table-users", wait)
		shot("tables")
		app.Press("id:create-table")
		app.WaitFor("id:create-form", wait)
		app.Type("id:new-table-name", "notes")
		app.Press("id:new-column")
		app.Type("id:column-name-1", "body")
		app.Press("id:column-not-null-1")
		app.Press("id:new-column")
		app.Type("id:column-name-2", "state")
		app.Type("id:column-default-2", "draft")
		shot("create-table")
		app.Press("id:create-form-cancel")
		shot("discard")
		app.Press("id:confirm-action")
		app.WaitForGone("id:confirm", wait)
		app.Press("id:table-users")
		app.WaitFor("id:grid", wait)
		shot("rows")
		app.Press("id:grid >> text:bruno2@example.com")
		shot("row")
		app.Press("id:row-form-cancel")
		app.Press("id:add-row")
		app.WaitFor("id:add-form", wait)
		app.Type("id:new-email", "zoe@example.com")
		shot("add-row")
		app.Press("id:add-form-cancel")
		app.Press("id:confirm-action")
		app.WaitForGone("id:confirm", wait)
		app.Press("id:more")
		app.WaitFor("id:columns", wait)
		shot("table-menu")
		app.Press("id:columns")
		app.WaitFor("id:column-plan", wait)
		shot("columns")
		app.Press("id:column-plan")
		app.WaitFor("id:column-form", wait)
		shot("column")
		app.Press("id:column-form-cancel")
		app.Press("id:add-column")
		app.WaitFor("id:new-column-form", wait)
		app.Type("id:edit-name", "score")
		app.Press("id:edit-not-null")
		app.Press("id:new-column-form-submit")
		app.WaitFor("id:new-column-form-error", wait)
		shot("add-column-error")
		app.Press("id:new-column-form-cancel")
		back := "label:Back"
		if !app.Exists(back) {
			back = "label:返回"
		}
		app.Press(back)
		app.WaitForGone("id:add-column", wait)
		app.Press("id:filter")
		app.WaitFor("id:filter-form", wait)
		pick(app, "filter-column", 1)
		pick(app, "filter-op", slices.Index(d1.Ops, d1.OpContains))
		app.Type("id:filter-value", "2@example")
		shot("filter")
		app.Press("id:filter-form-submit")
		app.WaitFor("id:grid >> text:bruno12@example.com", wait)
		shot("filtered")
		app.Press("id:more")
		app.WaitFor("id:definition", wait)
		app.Press("id:definition")
		shot("definition")
		app.Press("id:definition-info-close")
		app.Press("id:more")
		app.WaitFor("id:open-console", wait)
		app.Press("id:open-console")
		app.WaitFor("id:run", wait)
		app.Press("id:run")
		app.WaitFor("id:result-grid", wait)
		shot("console")
		// A real window's editor takes a line break as the key alone.
		fill(app, "id:sql", "-- who pays")
		for _, line := range []string{"SELECT plan, count(*) AS users FROM users GROUP BY plan;", "SELECT * FROM events LIMIT 40;"} {
			app.Key("enter")
			app.Type("id:sql", line)
		}
		app.Press("id:run")
		app.WaitFor("id:result", wait)
		shot("several")
		app.Press("id:result-grid >> text:signup >> nth=0")
		app.WaitFor("id:row-info", wait)
		shot("value")
		app.Press("id:row-info-close")
		fill(app, "id:sql", "SELECT id, kind FROM events LIMIT 3")
		app.Press("id:run")
		// The last result shows, rounded too, until this one's three rows are here.
		app.WaitUntil(wait, func() bool { return strings.HasPrefix(app.Find("id:usage").Text, "3 ") })
		app.WaitFor("id:rounded", wait)
		shot("rounded")
		fill(app, "id:sql", "SELEC * FROM users")
		app.Press("id:run")
		app.WaitFor("id:sql-error", wait)
		shot("error")
		fill(app, "id:sql", "DELETE FROM users; DROP TABLE events")
		app.Press("id:run")
		app.WaitFor("id:confirm", wait)
		shot("risk")
		app.Press("id:confirm-cancel")
		app.Press("id:tab-metrics")
		app.WaitFor("id:chart", wait)
		shot("metrics")
		app.WaitFor("id:statements", wait)
		app.ScrollIntoView("id:statements >> role:button >> nth=2")
		shot("statements")
		app.Press("id:statements >> role:button >> nth=0")
		app.WaitFor("id:sql >> text:EXPLAIN QUERY PLAN", wait)
		app.Press("id:run")
		app.WaitFor("id:result-grid >> text:SCAN events", wait)
		shot("plan")
		app.Press("id:tab-metrics")
		app.WaitFor("id:chart", wait)
		app.Press("id:metric-latency")
		app.Press("id:period-week")
		app.WaitUntil(wait, func() bool { return app.Exists("id:chart") })
		shot("latency")
		app.Press("id:tab-settings")
		app.WaitUntil(wait, func() bool { return app.Find("id:bookmark").Text != "" })
		shot("settings")
		app.ScrollIntoView("id:delete")
		app.Press("id:delete")
		app.WaitFor("id:confirm", wait)
		shot("delete")
		app.Press("id:confirm-cancel")
		app.WaitForGone("id:confirm", wait)
		file := writeSQL(t, "customers.sql", "SELEC 1;")
		app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{file} }
		app.Press("id:import")
		app.WaitFor("id:import-file", wait)
		shot("import")
		app.Press("id:import-form-submit")
		app.WaitFor("id:import-form-error", wait)
		shot("import-error")
		app.Press("id:import-form-cancel")
		app.Press("id:migrations")
		app.WaitFor("id:migration-0002_events.sql", wait)
		shot("migrations")
		dir := demoMigrations(t)
		app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{dir} }
		app.Press("id:apply-migrations")
		app.WaitFor("id:migrations-form", wait)
		shot("apply")
		app.Press("id:migrations-form-cancel")
	}
	look("desktop", 960, core.Environment{}, tour)
	look("phone", 390, core.Environment{}, tour)
	look("chinese", 960, core.Environment{Locale: "zh-Hans"}, tour)
	look("dark", 960, core.Environment{Dark: true}, tour)
}

// TestRestoreToTime goes back to the start of today, in the user's own time zone.
func TestRestoreToTime(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "")
	app.Press("id:tab-settings")
	if app.Enabled("id:restore-to-time") {
		t.Fatal("no time can be restored")
	}
	app.Press("id:restore-time")
	now := app.Clock.Now().Local()
	app.Press("label:" + now.Format("Monday, January 2, 2006"))
	app.Key("Escape")
	app.Press("id:restore-to-time")
	app.WaitFor("text:/"+now.Format("Jan 2, 2006")+", 12:00:00/", wait)
	app.Type("id:confirm-name", "acme-prod")
	app.Press("id:confirm-action")
	app.WaitFor("id:restore-undo", wait)
}

// lost answers as a gateway does when Cloudflare's own answer never comes, after next did the work, for the paths that end in suffix and the bodies that hold only.
type lost struct {
	next         http.RoundTripper
	suffix, only string
	sent         int
}

func (l *lost) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	resp, err := l.next.RoundTrip(r)
	if err != nil || r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, l.suffix) || !bytes.Contains(body, []byte(l.only)) {
		return resp, err
	}
	l.sent++
	return &http.Response{Status: "502 Bad Gateway", StatusCode: http.StatusBadGateway, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
}

func (l *lost) session() *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: l}})
}

// TestRestoreLosesAnswer restores once, and can undo it although the answer was lost.
func TestRestoreLosesAnswer(t *testing.T) {
	s := cftest.Demo()
	c := d1.NewClient(s.Session())
	users := table(t, c, prod, "users")
	count := func() int {
		rows, err := c.Rows(t.Context(), account, prod, users, d1.RowsOptions{Limit: 500})
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	full, err := c.Bookmark(t.Context(), account, prod, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(t.Context(), account, prod, "DELETE FROM users"); err != nil {
		t.Fatal(err)
	}
	l := &lost{next: s, suffix: "/restore"}
	app := start(t, l.session(), 900, core.Environment{})
	open(t, app, "acme-prod", "")
	app.Press("id:tab-settings")
	app.Type("id:restore-bookmark", full)
	app.Press("id:restore-to-bookmark")
	app.Type("id:confirm-name", "acme-prod")
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", wait)
	if l.sent != 1 || count() != 240 {
		t.Fatalf("restored %d times to %d rows", l.sent, count())
	}
	app.Press("id:confirm-cancel")
	app.WaitFor("id:restore-undo", wait)
	l.suffix = "/none"
	app.Press("id:restore-undo")
	app.Type("id:confirm-name", "acme-prod")
	app.Press("id:confirm-action")
	app.WaitForGone("id:confirm", wait)
	if count() != 0 {
		t.Fatalf("undoing it leaves %d rows, not the state before", count())
	}
}

// TestCreateLosesAnswer makes a database once, and shows it although the answer was lost.
func TestCreateLosesAnswer(t *testing.T) {
	l := &lost{next: cftest.Demo(), suffix: "/d1/database"}
	app := start(t, l.session(), 900, core.Environment{})
	app.WaitFor("text:acme-prod", wait)
	app.Press("id:create")
	app.Type("id:database-name", "fresh")
	app.Press("id:database-form-submit")
	app.WaitFor("id:database-form-error", wait)
	if got := app.Find("id:database-form-error").Text; l.sent != 1 || strings.Contains(got, "already") {
		t.Fatalf("sent %d times, says %q", l.sent, got)
	}
	app.Press("id:database-form-cancel")
	app.WaitFor("id:database >> text:fresh", wait)
}

// TestBookmarkFails has nothing to copy while there is no bookmark.
func TestBookmarkFails(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/d1/database/{db}/time_travel/bookmark", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 7400, "No bookmark now")
	})
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "")
	app.Press("id:tab-settings")
	app.WaitUntil(wait, func() bool { return strings.Contains(app.Find("id:bookmark").Text, "No bookmark now") })
	if app.Exists("id:copy-bookmark") {
		t.Fatal("a bookmark that is not there can be copied")
	}
	s.Handle("GET /accounts/{account}/d1/database/{db}/time_travel/bookmark", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"bookmark": "00000085-0000024c"})
	})
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("id:copy-bookmark", wait)
	app.Press("id:copy-bookmark >> role:button")
	if app.Clipboard != "00000085-0000024c" {
		t.Fatalf("copied %q", app.Clipboard)
	}
}

// TestDraftKept keeps what was written in the console but never run, when other SQL takes its place and when the page is left.
func TestDraftKept(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "")
	app.Press("id:tab-console")
	app.Type("id:sql", "SELECT email FROM users WHERE plan = 'pro'")
	app.Press("id:tab-tables")
	app.WaitFor("id:table-users", wait)
	app.Press("id:table-users")
	app.WaitFor("id:grid", wait)
	app.Press("id:more")
	app.Press("id:open-console")
	app.WaitFor("id:sql >> text:SELECT * FROM", wait)
	app.Press("id:history")
	app.WaitFor("text:SELECT email FROM users WHERE plan = 'pro'", wait)
	app.Press("text:SELECT email FROM users WHERE plan = 'pro'")
	app.WaitFor("id:sql >> text:SELECT email", wait)

	app.Press("label:Back")
	app.WaitForGone("id:tabs", wait)
	open(t, app, "acme-prod", "")
	app.Press("id:tab-console")
	if !app.Exists("id:sql >> text:SELECT email") {
		t.Fatal("the console does not hold what was written")
	}
	app.Press("label:Back")
	app.WaitForGone("id:tabs", wait)
	open(t, app, "legacy-import", "")
	app.Press("id:tab-console")
	if app.Exists("id:sql >> text:SELECT email") {
		t.Fatal("another database's console holds it too")
	}
}

// TestRounded marks the integers whose last digits D1 may have lost, in the results and in a row.
func TestRounded(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "")
	app.Press("id:tab-console")
	app.Type("id:sql", "SELECT kind, id FROM events LIMIT 2")
	app.Press("id:run")
	app.WaitFor("id:rounded", wait)
	if got := app.Find("id:rounded").Text; !strings.Contains(got, `CAST("id" AS TEXT)`) {
		t.Fatalf("the note says %q", got)
	}
	app.Press("id:result-grid >> text:/^≈ 1157920892373162/ >> nth=0")
	app.WaitFor("id:row-info", wait)
	if !app.Exists("id:row-info >> text:rounded") {
		t.Fatal("the row does not say that its number is rounded")
	}
	app.Press("id:row-info-close")
	fill(app, "id:sql", "SELECT id FROM users LIMIT 2")
	app.Press("id:run")
	app.WaitForGone("id:rounded", wait)
}

// TestExportStops says why an export came to nothing in the user's language.
func TestExportStops(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/d1/database/{db}/export", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"type": "export", "success": true, "messages": []string{}})
	})
	app := start(t, s.Session(), 900, core.Environment{Locale: "zh-Hans"})
	open(t, app, "acme-prod", "")
	app.Press("id:tab-settings")
	app.Press("id:export")
	app.WaitFor("text:Cloudflare 在导出完成之前停止了导出。", wait)

	c := d1.NewClient(s.Session())
	if err := c.Export(t.Context(), account, prod, io.Discard, d1.ExportOptions{}); !errors.Is(err, d1.ErrExportStopped) {
		t.Fatalf("Export = %v", err)
	}
	s.Handle("POST /accounts/{account}/d1/database/{db}/export", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"type": "export", "success": true, "status": "complete", "result": map[string]any{"signed_url": "https://cloudflare.invalid/client/v4/signed/gone"}, "messages": []string{}})
	})
	if err := c.Export(t.Context(), account, prod, io.Discard, d1.ExportOptions{}); !errors.Is(err, d1.ErrExportDownload) {
		t.Fatalf("Export = %v", err)
	}
}
