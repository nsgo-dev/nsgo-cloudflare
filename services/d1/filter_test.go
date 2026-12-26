package d1_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
)

func text(s string) d1.Value    { return d1.Value{Kind: d1.Text, Text: s} }
func integer(s string) d1.Value { return d1.Value{Kind: d1.Integer, Text: s} }

// TestFilterRows compares what D1 leaves with what each condition says of all the rows.
func TestFilterRows(t *testing.T) {
	c := d1.NewClient(cftest.Demo().Session())
	users := table(t, c, prod, "users")
	read := func(where ...d1.Condition) []d1.Row {
		t.Helper()
		rows, err := c.Rows(t.Context(), account, prod, users, d1.RowsOptions{Limit: 500, Where: where})
		if err != nil {
			t.Fatalf("%+v: %v", where, err)
		}
		return rows
	}
	all := read()
	const id, email, name, plan, credits = 0, 1, 2, 3, 4
	number := func(v d1.Value) float64 { f, _ := strconv.ParseFloat(v.Text, 64); return f }
	for _, x := range []struct {
		where []d1.Condition
		holds func(r []d1.Value) bool
	}{
		{[]d1.Condition{{Column: "plan", Op: d1.OpEqual, Value: text("pro")}}, func(r []d1.Value) bool { return r[plan].Text == "pro" }},
		{[]d1.Condition{{Column: "id", Op: d1.OpEqual, Value: text("7")}}, func(r []d1.Value) bool { return r[id].Text == "7" }},
		{[]d1.Condition{{Column: "id", Op: d1.OpEqual, Value: integer("7")}}, func(r []d1.Value) bool { return r[id].Text == "7" }},
		{[]d1.Condition{{Column: "name", Op: d1.OpNot, Value: text("Ada Park")}}, func(r []d1.Value) bool { return r[name].Text != "Ada Park" }},
		{[]d1.Condition{{Column: "name", Op: d1.OpNull}}, func(r []d1.Value) bool { return r[name].IsNull() }},
		{[]d1.Condition{{Column: "name", Op: d1.OpEqual}}, func(r []d1.Value) bool { return r[name].IsNull() }},
		{[]d1.Condition{{Column: "avatar", Op: d1.OpNotNull}}, func(r []d1.Value) bool { return !r[5].IsNull() }},
		{[]d1.Condition{{Column: "credits", Op: d1.OpLess, Value: text("12.5")}}, func(r []d1.Value) bool { return number(r[credits]) < 12.5 }},
		{[]d1.Condition{{Column: "credits", Op: d1.OpAtMost, Value: text("9.25")}}, func(r []d1.Value) bool { return number(r[credits]) <= 9.25 }},
		{[]d1.Condition{{Column: "credits", Op: d1.OpMore, Value: text("100")}}, func(r []d1.Value) bool { return number(r[credits]) > 100 }},
		{[]d1.Condition{{Column: "id", Op: d1.OpAtLeast, Value: text("238")}}, func(r []d1.Value) bool { return number(r[id]) >= 238 }},
		{[]d1.Condition{{Column: "email", Op: d1.OpContains, Value: text("NO2")}}, func(r []d1.Value) bool { return strings.Contains(r[email].Text, "no2") }},
		{[]d1.Condition{{Column: "email", Op: d1.OpStarts, Value: text("ada")}, {Column: "plan", Op: d1.OpEqual, Value: text("free")}, {Column: "id", Op: d1.OpMore, Value: text("100")}},
			func(r []d1.Value) bool {
				return strings.HasPrefix(r[email].Text, "ada") && r[plan].Text == "free" && number(r[id]) > 100
			}},
		{[]d1.Condition{{Column: "email", Op: d1.OpContains, Value: text("'; DROP TABLE users; --%")}}, func([]d1.Value) bool { return false }},
	} {
		want := []string{}
		for _, r := range all {
			if x.holds(r.Values) {
				want = append(want, r.Values[id].Text)
			}
		}
		got := []string{}
		for _, r := range read(x.where...) {
			got = append(got, r.Values[id].Text)
		}
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("%+v leaves %v, want %v", x.where, got, want)
		}
	}

	for _, bad := range []d1.Condition{
		{Column: "no such", Op: d1.OpNull}, {Column: "plan", Op: "LIKE", Value: text("x")}, {Column: "plan", Op: d1.OpContains}, {Column: "plan", Op: d1.OpEqual, Value: d1.Value{Kind: d1.Text, Text: "x", Whole: 5000}},
	} {
		if _, err := c.Rows(t.Context(), account, prod, users, d1.RowsOptions{Where: []d1.Condition{bad}}); err == nil {
			t.Errorf("%+v chooses rows", bad)
		}
	}
}

// TestFilterPages keeps the order and the pages of the rows a condition leaves, in a table whose names need quotes too.
func TestFilterPages(t *testing.T) {
	c := d1.NewClient(cftest.Demo().Session())
	users := table(t, c, prod, "users")
	var got []string
	for offset := 0; offset < 60; offset += 20 {
		rows, err := c.Rows(t.Context(), account, prod, users, d1.RowsOptions{Sort: "id", Descending: true, Limit: 20, Offset: offset, Where: []d1.Condition{{Column: "plan", Op: d1.OpEqual, Value: text("team")}}})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			got = append(got, r.Values[0].Text)
		}
	}
	if len(got) != 48 || got[0] != "239" || got[47] != "4" {
		t.Fatalf("the pages hold %v", got)
	}

	odd := table(t, c, cftest.D1LegacyID, `Q4 "final"; DROP TABLE users; --`)
	rows, err := c.Rows(t.Context(), account, cftest.D1LegacyID, odd, d1.RowsOptions{Where: []d1.Condition{{Column: `amount (" $)`, Op: d1.OpAtLeast, Value: text("830.25")}, {Column: "select", Op: d1.OpEqual, Value: text("south")}}})
	if err != nil || len(rows) != 1 {
		t.Fatalf("%v, %v", rows, err)
	}
}

// pick chooses the option at a place in a Select.
func pick(app *nsgotest.App, field string, option int) {
	app.Press("id:" + field)
	row := fmt.Sprintf("id:%s-%d", field, option)
	app.WaitFor(row, wait)
	app.Press(row)
	app.WaitForGone("role:option", wait)
}

// TestFilter narrows a table's rows by a dialog and by a row's value, and takes the conditions away again.
func TestFilter(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "users")
	app.Press("label:Filter")
	app.WaitFor("id:filter-form", wait)
	pick(app, "filter-column", 3)
	pick(app, "filter-op", slices.Index(d1.Ops, d1.OpStarts))
	if app.Enabled("id:filter-form-submit") {
		t.Fatal("every text starts with nothing")
	}
	app.Type("id:filter-value", "TE")
	app.Press("id:filter-form-submit")
	app.WaitFor("text:48 rows", wait)
	app.WaitFor("label:plan starts with TE", wait)

	// A second one, from a row.
	app.Press("id:grid >> text:dev4@example.com")
	app.WaitFor("id:row-form", wait)
	fill(app, "id:field-email", "dev@example.com")
	if app.Enabled("id:filter-by-name") {
		t.Fatal("a filter loses what was typed")
	}
	fill(app, "id:field-email", "dev4@example.com")
	app.Press("label:Filter by this name")
	app.WaitForGone("id:row-form", wait)
	app.WaitFor("label:name is NULL", wait)
	app.WaitFor("text:7 rows", wait)

	// Changing the first leaves the second.
	app.Press("label:plan starts with TE")
	app.WaitFor("id:filter-form", wait)
	if got := app.Find("id:filter-value").Text; got != "TE" {
		t.Fatalf("the dialog begins with %q", got)
	}
	fill(app, "id:filter-value", "nothing")
	app.Press("id:filter-form-submit")
	app.WaitFor("text:No rows match", wait)
	app.Press("label:Remove plan starts with nothing")
	app.WaitFor("label:name is NULL", wait)
	app.WaitUntil(wait, func() bool { return app.Exists("id:grid >> text:dev4@example.com") })
	app.Press("label:Remove name is NULL")
	app.WaitFor("text:First 100 rows", wait)
	if app.Exists("id:filter-chip") {
		t.Fatal("a condition is left")
	}
}

// TestFilterMore reads on among the rows that are left, and takes a row that no longer belongs to them away.
func TestFilterMore(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "users")
	app.Press("id:grid >> text:ada1@example.com")
	app.WaitFor("id:row-form", wait)
	app.Press("id:filter-by-plan")
	app.WaitFor("label:plan is free", wait)
	// Until the rows that are left come, as many of the others show.
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:load-more")
	app.WaitFor("text:144 rows", wait)
	app.Press("id:grid >> text:ada1@example.com")
	app.WaitFor("id:row-form", wait)
	fill(app, "id:field-plan", "team")
	app.Press("id:row-form-submit")
	app.WaitForGone("id:grid >> text:ada1@example.com", wait)
}

// TestFilterReadOnly filters a view by the value of a row that cannot be changed.
func TestFilterReadOnly(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "paying_users")
	app.Press("id:grid >> text:bruno2@example.com")
	app.WaitFor("id:row-info", wait)
	app.Press("label:Filter by this plan")
	app.WaitFor("label:plan is pro", wait)
	app.WaitFor("text:48 rows", wait)
}

// TestFilterFails keeps a condition in reach, in a phone's width, when the table no longer has its column.
func TestFilterFails(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 360, core.Environment{Locale: "zh-Hans"})
	open(t, app, "acme-prod", "events")
	// The column goes away in another program.
	if _, err := d1.NewClient(s.Session()).Script(t.Context(), account, prod, "DROP TABLE events; CREATE TABLE events (id INTEGER PRIMARY KEY, kind TEXT)"); err != nil {
		t.Fatal(err)
	}
	app.Press("id:filter")
	pick(app, "filter-column", 3)
	pick(app, "filter-op", slices.Index(d1.Ops, d1.OpContains))
	app.Type("id:filter-value", "203.0.113.")
	app.Press("id:filter-form-submit")
	app.WaitFor("id:failure", wait)
	if got := app.Find("id:failure-text").Text; !strings.Contains(got, "no such column: payload") {
		t.Fatalf("the page says %q", got)
	}
	chip := app.Find("id:filter-chip").Bounds()
	if chip.Origin.X < 0 || chip.Origin.X+chip.Size.Width > 360 {
		t.Fatalf("the condition stands at %v in 360 points", chip)
	}
	app.Press("label:移除 payload 包含 203.0.113.")
	app.WaitFor("id:grid", wait)
}
