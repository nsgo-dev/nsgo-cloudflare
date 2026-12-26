package d1_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
)

func TestInsights(t *testing.T) {
	c := d1.NewClient(cftest.Demo().Session())
	for order, of := range map[d1.Order]func(d1.Insight) float64{
		d1.ByRowsRead: func(i d1.Insight) float64 { return float64(i.RowsRead) }, d1.ByRowsWritten: func(i d1.Insight) float64 { return float64(i.RowsWritten) },
		d1.ByTime: func(i d1.Insight) float64 { return float64(i.Time) }, d1.ByRuns: func(i d1.Insight) float64 { return float64(i.Runs) },
	} {
		list, err := c.Insights(t.Context(), account, prod, d1.Last7Days, order)
		if err != nil || len(list) < 5 || of(list[0]) == 0 {
			t.Fatalf("order %d: %+v, %v", order, list, err)
		}
		if !slices.IsSortedFunc(list, func(a, b d1.Insight) int { return int(of(b)/1e6 - of(a)/1e6) }) {
			t.Errorf("order %d: %+v", order, list)
		}
	}
	list, err := c.Insights(t.Context(), account, prod, d1.Last24Hours, d1.ByTime)
	if err != nil {
		t.Fatal(err)
	}
	first := list[0]
	if share, ok := first.Efficiency(); !ok || share < 0.001 || share > 0.0012 || first.Average().Round(time.Millisecond/10) != 41300*time.Microsecond {
		t.Errorf("%+v is %v efficient in %v", first, share, first.Average())
	}
	if share, ok := (d1.Insight{RowsWritten: 3}).Efficiency(); ok {
		t.Errorf("a statement that only writes is %v efficient", share)
	}
	if list, err := c.Insights(t.Context(), account, scratch, d1.Last30Days, d1.ByRuns); err != nil || len(list) != 0 {
		t.Errorf("Insights of an idle database = %+v, %v", list, err)
	}
	if _, err := c.Insights(t.Context(), account, prod, d1.Last30Days, 9); err == nil {
		t.Error("an order there is not is asked for")
	}
}

// TestInsightsAnswers reads answers that lack what one usually has.
func TestInsightsAnswers(t *testing.T) {
	s := cftest.New()
	c := d1.NewClient(s.Session())
	for answer, want := range map[string]int{
		`{"data":{"viewer":{"accounts":[]}},"errors":null}`:                -1,
		`{"data":{"viewer":{"accounts":[{"groups":null}]}},"errors":null}`: 0,
		`{"data":{"viewer":{"accounts":[{"groups":[{"count":2,"sum":null,"dimensions":{"query":"SELECT 1"}},{"count":9,"dimensions":{"query":""}},{"count":1,"dimensions":null}]}]}},"errors":null}`: 1,
	} {
		s.HandleGraphQL("d1QueriesAdaptiveGroups", func(*cftest.Request) cftest.Response { return cftest.Raw("application/json", []byte(answer)) })
		if list, err := c.Insights(t.Context(), account, "db", d1.Last7Days, d1.ByRuns); (err != nil) != (want < 0) || len(list) != max(want, 0) {
			t.Errorf("%s: %+v, %v", answer, list, err)
		}
	}
}

func TestRecommendations(t *testing.T) {
	s := cftest.Demo()
	c := d1.NewClient(s.Session())
	list, err := c.Recommendations(t.Context(), account, prod)
	if err != nil || len(list) != 2 || !list[0].High || list[1].High || !strings.HasPrefix(list[0].SQL, "CREATE INDEX ") || list[0].Made.IsZero() || list[0].Statements[0].RowsRead == 0 || list[0].Statements[0].P95 == 0 {
		t.Fatalf("Recommendations = %+v, %v", list, err)
	}
	if list, err := c.Recommendations(t.Context(), account, scratch); err != nil || len(list) != 0 {
		t.Fatalf("Recommendations of an idle database = %+v, %v", list, err)
	}
	pages := map[string]string{
		"":  `{"success":true,"result":{"recommendations":{"items":[{"id":"a","priority":"low","suggestions":[{"kind":"index_creation","sql":"CREATE INDEX a ON t(a);"}],"impacted_queries":null},{"id":"b","suggestions":null}]}},"result_info":{"next_cursor":"2"}}`,
		"2": `{"success":true,"result":{"recommendations":{"items":[{"id":"c","suggestions":[{"kind":"index_creation","sql":"CREATE INDEX c ON t(c);"}]}]}},"result_info":{"next_cursor":null}}`,
	}
	s.Handle("GET /accounts/{account}/d1/insights/recommendations", func(r *cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(pages[r.URL.Query().Get("cursor")]))
	})
	if list, err := c.Recommendations(t.Context(), account, prod); err != nil || len(list) != 2 || list[1].ID != "c" {
		t.Fatalf("Recommendations of two pages = %+v, %v", list, err)
	}
	pages[""] = `{"success":true,"result":null}`
	if list, err := c.Recommendations(t.Context(), account, prod); err != nil || len(list) != 0 {
		t.Fatalf("Recommendations of an empty answer = %+v, %v", list, err)
	}
}

func TestExplain(t *testing.T) {
	for sql, want := range map[string]string{
		"SELECT * FROM users WHERE id = ? AND plan = ?2;":           "EXPLAIN QUERY PLAN SELECT * FROM users WHERE id = NULL AND plan = NULL;",
		`SELECT '?', "a?" FROM t -- why?` + "\n" + `WHERE b IN (?)`: `EXPLAIN QUERY PLAN SELECT '?', "a?" FROM t -- why?` + "\n" + `WHERE b IN (NULL)`,
		"explain query plan SELECT ?":                               "explain query plan SELECT NULL",
		"EXPLAIN SELECT 1":                                          "EXPLAIN SELECT 1",
		"SELECT ';' ; DELETE FROM users WHERE id = ?1; -- done":     "EXPLAIN QUERY PLAN SELECT ';';\nEXPLAIN QUERY PLAN DELETE FROM users WHERE id = NULL",
	} {
		if got := d1.Explain(sql); got != want {
			t.Errorf("Explain(%q) = %q", sql, got)
		}
	}
}

// openMetrics goes to the numbers of acme-prod and waits for its statements.
func openMetrics(t *testing.T, app *nsgotest.App) {
	t.Helper()
	open(t, app, "acme-prod", "")
	app.Press("id:tab-metrics")
	app.WaitFor("id:statements", wait)
	app.WaitFor("id:recommended", wait)
}

// TestStatementsView shows what takes the most in a window as narrow as a phone, and asks for the plan of one.
func TestStatementsView(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 360, core.Environment{})
	openMetrics(t, app)
	rows := func() []*nsgotest.View { return app.Query("id:statements >> role:button") }
	reads := func() string { return rows()[0].Props.Label }
	if label := reads(); !strings.HasPrefix(label, "SELECT events.id, ") || !strings.Contains(label, " runs · 41 ms on average · ") || !strings.Contains(label, " rows read, 0 written · 0.11% returned, ") {
		t.Errorf("the first statement reads %q", label)
	}
	for _, id := range []string{"order", "statements", "recommended", "statements >> role:button >> nth=0"} {
		if b := app.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360.5 {
			t.Errorf("%s is at %+v", id, b)
		}
	}
	few := len(rows())
	app.ScrollIntoView("id:more-statements")
	app.Press("id:more-statements")
	if now := len(rows()); now <= few-1 {
		t.Errorf("%d rows of %d after asking for all", now, few)
	}
	app.ScrollIntoView("id:order")
	app.Press("id:order")
	app.Press("id:order-3")
	app.WaitUntil(wait, func() bool { return strings.HasPrefix(reads(), "SELECT * FROM users WHERE id = ?") })

	app.Press("id:statements >> role:button >> nth=0")
	app.WaitFor("id:sql >> text:EXPLAIN QUERY PLAN SELECT * FROM users", wait)
	app.Press("id:run")
	app.WaitFor("id:result-grid >> text:/^SEARCH users USING INTEGER PRIMARY KEY/", wait)
}

// TestRecommendedView puts an index in the console, and leaves it to the user to run it.
func TestRecommendedView(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	openMetrics(t, app)
	if n := len(app.Query("id:recommended >> text:High priority")); n != 1 {
		t.Errorf("%d recommendations of high priority", n)
	}
	raw := func() int {
		n := 0
		for _, r := range s.Requests() {
			if strings.HasSuffix(r, "/raw") {
				n++
			}
		}
		return n
	}
	before := raw()
	app.Press("label:Open in console: Create an index on events.user_id")
	app.WaitFor("id:sql >> text:CREATE INDEX idx_events_user_id ON events(user_id);", wait)
	app.Advance(time.Second)
	if raw() != before {
		t.Fatal("the index is made unasked")
	}
	app.Press("id:run")
	app.WaitFor("id:changed", wait)
}

// TestInsightsFail says beside the numbers what did not load, and loads it again.
func TestInsightsFail(t *testing.T) {
	s := cftest.Demo()
	const path = "GET /accounts/{account}/d1/insights/recommendations"
	s.Handle(path, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	s.HandleGraphQL("d1QueriesAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"unknown field \"rowsReturned\""}]}`))
	})
	app := start(t, s.Session(), 360, core.Environment{Locale: "zh-Hans"})
	open(t, app, "acme-prod", "")
	app.Press("id:tab-metrics")
	app.WaitFor("id:trouble", wait)
	app.WaitFor("id:failure >> text:/unknown field/", wait)
	app.WaitFor("id:chart", wait)
	s.Handle(path, func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"result":{"recommendations":{"items":[{"id":"a","summary":"Index t","suggestions":[{"sql":"CREATE INDEX a ON t(a);"}]}]}}}`))
	})
	app.Press("id:try-again")
	app.WaitFor("text:推荐的索引", wait)
	app.WaitForGone("id:trouble", wait)
}

// TestManyStatements says that the list ends where Cloudflare was asked to stop.
func TestManyStatements(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL("d1QueriesAdaptiveGroups", func(*cftest.Request) cftest.Response {
		var groups []map[string]any
		for i := range d1.InsightLimit {
			groups = append(groups, map[string]any{"count": 1, "dimensions": map[string]any{"query": fmt.Sprintf("SELECT %d", i)}})
		}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": groups}}}}})
		return cftest.Raw("application/json", body)
	})
	app := start(t, s.Session(), 900, core.Environment{})
	openMetrics(t, app)
	if app.Exists("text:The 50 highest.") {
		t.Error("ten statements show as fifty")
	}
	app.ScrollIntoView("id:more-statements")
	app.Press("id:more-statements")
	app.WaitFor("text:The 50 highest.", wait)
	app.WaitFor("text:SELECT 49", wait)
}
