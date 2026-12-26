package analyticsengine_test

import (
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/analyticsengine"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait     = 5 * time.Second
	endpoint = "POST /accounts/{account}/analytics_engine/sql"
)

func start(t *testing.T, s *cftest.Server, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	env.OS, env.Idiom = core.OSMacOS, core.IdiomDesktop
	if env.Locale == "" {
		env.Locale = "en-US"
	}
	dark := env.Dark
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		if dark {
			cx.SetAppearance(core.AppearanceDark)
		}
		return analyticsengine.View{Session: s.Session(), AccountID: cftest.AccountID}
	}, nsgotest.Size(width, 780), nsgotest.Environment(env))
}

// open goes to the page of the dataset with the Worker's requests, whose last data points show.
func open(t *testing.T, app *nsgotest.App) {
	t.Helper()
	app.WaitFor("text:api_events", wait)
	app.Press("text:api_events")
	app.WaitFor("id:dataset-page", wait)
	app.WaitFor("id:result-grid", wait)
}

// write puts text in the editor in place of what it holds.
func write(app *nsgotest.App, sql string) {
	app.Focus("id:sql")
	app.Key("mod+a")
	app.Type("id:sql", sql)
}

func TestDatasets(t *testing.T) {
	got, err := analyticsengine.NewClient(cftest.Demo().Session()).Datasets(t.Context(), cftest.AccountID)
	if want := []string{"api_events", "checkout_steps", "page_speed"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("Datasets = %q, %v", got, err)
	}
}

// TestQuery sends a query as the text it is and always asks for JSON, and keeps the columns in the query's order.
func TestQuery(t *testing.T) {
	s := cftest.New()
	var body, kind string
	s.Handle(endpoint, func(r *cftest.Request) cftest.Response {
		body, kind = string(r.Body), r.Header.Get("Content-Type")
		return cftest.Raw("application/json", []byte(`{"meta":[{"name":"z","type":"String"},{"name":"n","type":"UInt64"},{"name":"a","type":"Nullable(Float64)"}],"data":[{"a":null,"n":"18446744073709551615","z":"x,y"},{"a":0.1,"n":"2","z":""}],"rows":2}`))
	})
	c := analyticsengine.NewClient(s.Session())
	for sql, sent := range map[string]string{
		"SELECT 1":                             "SELECT 1\nFORMAT JSON",
		"SELECT 1 -- one":                      "SELECT 1 -- one\nFORMAT JSON",
		"SELECT 1\nformat TabSeparated ;\n":    "SELECT 1\nFORMAT JSON",
		"SELECT 1 FROM a WHERE b = ' FORMAT '": "SELECT 1 FROM a WHERE b = ' FORMAT '\nFORMAT JSON",
	} {
		r, err := c.Query(t.Context(), cftest.AccountID, sql)
		if err != nil || body != sent || kind != "text/plain" {
			t.Fatalf("%q went as %q, %s: %v", sql, body, kind, err)
		}
		if len(r.Rows) != 2 || r.Columns[0].Name != "z" || r.Columns[0].Numeric() || !r.Columns[1].Numeric() || !r.Columns[2].Numeric() || r.Rows[0][2] != nil || analyticsengine.Text(r.Rows[0][1]) != "18446744073709551615" {
			t.Fatalf("Query = %+v", r)
		}
		var csv strings.Builder
		if err := r.WriteCSV(&csv); err != nil || csv.String() != "z,n,a\n\"x,y\",18446744073709551615,\n,2,0.1\n" {
			t.Errorf("the CSV is %q, %v", csv.String(), err)
		}
	}
}

// TestRefused has the engine's own words, which come without the envelope of Cloudflare's other answers.
func TestRefused(t *testing.T) {
	c := analyticsengine.NewClient(cftest.Demo().Session())
	_, err := c.Query(t.Context(), cftest.AccountID, "SELECT nothing FROM api_events")
	if err == nil || session.Message(err) != "Input was invalid: unknown column: nothing" {
		t.Errorf("a query with a mistake says %q", session.Message(err))
	}
	s := cftest.New()
	s.Handle(endpoint, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	if _, err := analyticsengine.NewClient(s.Session()).Query(t.Context(), cftest.AccountID, "SELECT 1"); session.KindOf(err) != session.KindForbidden {
		t.Errorf("without the permission it says %v", err)
	}
	s.Handle(endpoint, func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"meta":null,"data":null}`))
	})
	if r, err := analyticsengine.NewClient(s.Session()).Query(t.Context(), cftest.AccountID, "SELECT 1"); err != nil || len(r.Rows) != 0 {
		t.Errorf("nothing at all reads as %+v, %v", r, err)
	}
}

func TestList(t *testing.T) {
	app := start(t, cftest.Demo(), 900, core.Environment{})
	app.WaitFor("text:api_events", wait)
	app.Type("id:search", "speed")
	app.WaitForGone("text:api_events", wait)
	app.WaitFor("text:page_speed", wait)
	app.Type("id:search", "nothing like it")
	app.WaitFor("id:no-match", wait)
}

func TestListFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle(endpoint, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 360, core.Environment{})
	app.WaitFor("id:failure", wait)
	s.Handle(endpoint, func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"meta":[{"name":"dataset","type":"String"}],"data":[],"rows":0}`))
	})
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

// TestConsole opens a dataset with its last data points, reads one whole, runs the examples and a query of the user's own, and takes the rows away.
func TestConsole(t *testing.T) {
	for _, width := range []core.Points{900, 360} {
		app := start(t, cftest.Demo(), width, core.Environment{})
		open(t, app)
		if n := app.Find("id:row-count").Text; !strings.HasSuffix(n, " rows") || strings.HasPrefix(n, "0") {
			t.Errorf("it starts with %q", n)
		}
		app.Press("id:result-grid >> text:/^20[0-9-]+ [0-9:]+$/ >> nth=0")
		app.WaitFor("id:row-info", wait)
		app.WaitFor("id:value-blob1", wait)
		if app.Exists("id:value-blob20") {
			t.Error("the row shows a blob without text")
		}
		app.Key("escape")
		app.WaitForGone("id:row-info", wait)

		app.Press("id:queries")
		app.WaitFor("id:per-index", wait)
		app.Press("id:per-index")
		app.WaitFor("id:result-grid >> text:northwind", wait)
		if got := app.Find("id:row-count").Text; got != "3 rows" {
			t.Errorf("the data points of three indexes are %q", got)
		}
		app.Press("id:copy-csv")
		app.WaitUntil(wait, func() bool { return strings.HasPrefix(app.Clipboard, "index1,points\nacme-shop,") })

		write(app, "SELECT blob3 AS country, AVG(double1) AS ms FROM api_events WHERE double2 = 503 GROUP BY country ORDER BY ms DESC LIMIT 2")
		app.Press("id:run")
		app.WaitUntil(wait, func() bool { return app.Exists("id:row-count") && app.Find("id:row-count").Text == "2 rows" })
		app.Press("id:queries")
		app.WaitFor("role:menuitem >> text:/^SELECT blob3 AS country/", wait)
	}
}

// TestQuotedName opens a dataset whose name is no word of SQL.
func TestQuotedName(t *testing.T) {
	s := cftest.New()
	var asked atomic.Value
	s.Handle(endpoint, func(r *cftest.Request) cftest.Response {
		if strings.HasPrefix(string(r.Body), "SHOW") {
			return cftest.Raw("application/json", []byte(`{"meta":[{"name":"dataset","type":"String"},{"name":"type","type":"String"}],"data":[{"dataset":"my-dataset","type":"dataset"}],"rows":1}`))
		}
		asked.Store(string(r.Body))
		return cftest.Raw("application/json", []byte(`{"meta":[{"name":"n","type":"UInt64"}],"data":[{"n":"7"}],"rows":1}`))
	})
	app := start(t, s, 900, core.Environment{})
	app.WaitFor("text:my-dataset", wait)
	app.Press("text:my-dataset")
	app.WaitFor("id:result-grid", wait)
	if sql, _ := asked.Load().(string); !strings.Contains(sql, "FROM \"my-dataset\"\n") {
		t.Errorf("it asks %q", sql)
	}
}

// TestExampleWhileBusy keeps the examples until the query that runs is answered: a press would change the text and run nothing.
func TestExampleWhileBusy(t *testing.T) {
	s := cftest.New()
	release := make(chan struct{})
	s.Handle(endpoint, func(r *cftest.Request) cftest.Response {
		switch sql := string(r.Body); {
		case strings.HasPrefix(sql, "SHOW"):
			return cftest.Raw("application/json", []byte(`{"meta":[{"name":"dataset","type":"String"},{"name":"type","type":"String"}],"data":[{"dataset":"api_events","type":"dataset"}],"rows":1}`))
		case strings.HasPrefix(sql, "SELECT *"):
			<-release
		}
		return cftest.Raw("application/json", []byte(`{"meta":[{"name":"index1","type":"String"}],"data":[{"index1":"northwind"}],"rows":1}`))
	})
	app := start(t, s, 900, core.Environment{})
	app.WaitFor("text:api_events", wait)
	app.Press("text:api_events")
	app.WaitFor("id:queries", wait)
	app.Press("id:queries")
	app.WaitFor("id:per-index", wait)
	if app.Enabled("id:per-index") {
		t.Error("an example can be chosen while another query runs")
	}
	close(release)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:per-index") })
	app.Press("id:per-index")
	app.WaitFor("id:sql >> text:/GROUP BY index1/", wait)
	app.WaitFor("id:result-grid >> text:northwind", wait)
}

// TestMistake shows why a query is refused, without the rows of the one before, until the text changes.
func TestMistake(t *testing.T) {
	app := start(t, cftest.Demo(), 900, core.Environment{})
	open(t, app)
	write(app, "SELECT nothing FROM api_events")
	app.Press("id:run")
	app.WaitFor("id:sql-error", wait)
	if text := app.Find("id:sql-error-text").Text; text != "Input was invalid: unknown column: nothing" {
		t.Errorf("it says %q", text)
	}
	app.WaitForGone("id:result-grid", wait)
	app.Type("id:sql", " ")
	app.WaitForGone("id:sql-error", wait)
}

// TestDraft keeps the text of a dataset's page for when it opens again, and runs it only when asked.
func TestDraft(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, core.Environment{})
	open(t, app)
	write(app, "SELECT COUNT() AS n FROM api_events")
	app.Press("id:dataset-page >> label:Back")
	app.WaitForGone("id:dataset-page", wait)
	before := len(s.Requests())
	app.Press("text:api_events")
	app.WaitFor("id:no-results", wait)
	app.WaitFor("id:sql >> text:SELECT COUNT", wait)
	if n := len(s.Requests()) - before; n != 0 {
		t.Errorf("it runs what was not run before: %d requests", n)
	}
	app.Press("id:run")
	app.WaitFor("id:result-grid >> text:600", wait)
}

// TestLook saves what the view looks like; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, c := range map[string]struct {
		width core.Points
		env   core.Environment
	}{"": {940, core.Environment{}}, "phone-": {360, core.Environment{}}, "dark-": {940, core.Environment{Dark: true}}, "chinese-": {940, core.Environment{Locale: "zh-Hans-CN"}}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo(), c.width, c.env)
			shot := func(what string) {
				app.Advance(time.Second)
				app.Screenshot(name + what)
			}
			app.WaitFor("text:api_events", wait)
			shot("list")
			open(t, app)
			shot("dataset")
			app.Press("id:queries")
			app.WaitFor("id:per-hour", wait)
			shot("queries")
			app.Press("id:per-hour")
			app.WaitUntil(wait, func() bool { return len(app.Query("id:result-grid >> text:hour")) > 0 })
			shot("per-hour")
			app.Press("id:queries")
			app.WaitFor("id:latest", wait)
			app.Press("id:latest")
			// The hours look like the times of data points, but only these have a dataset.
			app.WaitFor("id:result-grid >> text:api_events >> nth=0", wait)
			app.WaitForGone("id:latest", wait)
			app.Press("id:result-grid >> text:/^20[0-9-]+ [0-9:]+$/ >> nth=0")
			app.WaitFor("id:row-info", wait)
			shot("row")
			app.Key("escape")
			app.WaitForGone("id:row-info", wait)
			write(app, "SELECT index1, SUM(points) FROM api_events GROUP BY index1")
			app.Press("id:run")
			app.WaitFor("id:sql-error", wait)
			shot("error")
		})
	}
}
