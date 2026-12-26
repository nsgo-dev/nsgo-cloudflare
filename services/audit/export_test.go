package audit_test

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/audit"
)

func ids(entries []audit.Entry) []string {
	list := make([]string, len(entries))
	for i, e := range entries {
		list[i] = e.ID
	}
	return list
}

// TestNarrow finds by website, result, product and resource, alone and together.
func TestNarrow(t *testing.T) {
	c := audit.NewClient(cftest.Demo().Session())
	for f, want := range map[audit.Filter]int{
		{Zone: "Example.com "}:                            5,
		{Zone: "https://example.com/dns"}:                 5,
		{Zone: cftest.ZoneID}:                             5,
		{Zone: "example.net"}:                             0,
		{Result: audit.Failed}:                            1,
		{Product: "dns"}:                                  4,
		{Product: "dns", Action: audit.Deleted}:           1,
		{Product: "dns", Result: audit.Failed}:            0,
		{ResourceID: " 9e107d9d372bb6826bd81d3542a419d6"}: 2,
		{Zone: "example.com", Product: "ssl", Result: audit.Succeeded, Actor: ""}:                    1,
		{ResourceID: "acme-archive", Product: "r2", Result: audit.Failed, Actor: "dana@example.com"}: 1,
	} {
		p, err := c.List(t.Context(), cftest.AccountID, f, audit.Cursor{})
		if err != nil || len(p.Entries) != want {
			t.Errorf("%+v finds %d, not %d: %v", f, len(p.Entries), want, err)
		}
	}
	products, err := c.Products(t.Context(), cftest.AccountID)
	if err != nil || len(products) != 7 || !slices.Contains(products, audit.Product{Value: "dns", Label: "DNS", Group: "Domains"}) {
		t.Errorf("Products = %+v, %v", products, err)
	}
}

// TestLegacyNarrow has version 1 find by website, and say so where it cannot.
func TestLegacyNarrow(t *testing.T) {
	c := audit.NewClient(withoutV2().Session())
	if p, err := c.List(t.Context(), cftest.AccountID, audit.Filter{Zone: "example.com"}, audit.Cursor{}); err != nil || len(p.Entries) != 2 {
		t.Fatalf("%+v, %v", p, err)
	}
	for _, f := range []audit.Filter{{Result: audit.Failed}, {Product: "dns"}, {ResourceID: "r"}} {
		if p, err := c.List(t.Context(), cftest.AccountID, f, audit.Cursor{}); !errors.Is(err, audit.ErrOnlyV2) || len(p.Entries) != 0 {
			t.Errorf("%+v: %+v, %v", f, p, err)
		}
	}
}

// TestExport writes every page, whose names cannot run as formulas.
func TestExport(t *testing.T) {
	s := cftest.Demo()
	var many []map[string]any
	for i := range 2300 {
		many = append(many, map[string]any{"id": fmt.Sprint("e", i), "action": map[string]any{"type": "update", "result": "success", "time": "2026-01-02T03:04:05Z", "description": "Update"}, "actor": map[string]any{"email": "dana@example.com"}})
	}
	many[0]["action"].(map[string]any)["description"] = "=HYPERLINK(\"https://example.net\"), \"x\"\nsecond line"
	many[1]["resource"] = map[string]any{"id": " @SUM(1)", "product": "+1", "type": "-1"}
	many[2]["resource"] = map[string]any{"id": "＝1", "product": "\tx", "type": "a=1"}
	s.Handle("GET /accounts/{account}/logs/audit", func(r *cftest.Request) cftest.Response { return cftest.Page(r, many) })
	c := audit.NewClient(s.Session())
	var b strings.Builder
	var heard []int
	if err := c.Export(t.Context(), cftest.AccountID, audit.Filter{Product: "dns"}, audit.CSV, &b, func(n int) { heard = append(heard, n) }); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(heard, []int{1000, 2000, 2300}) {
		t.Errorf("progress is %v", heard)
	}
	for _, q := range asked(s, "/logs/audit") {
		if q.Get("resource_product") != "dns" || q.Get("before") == "" || q.Get("before") != asked(s, "/logs/audit")[0].Get("before") {
			t.Errorf("asked for %v", q)
		}
	}
	rows, err := csv.NewReader(strings.NewReader(b.String())).ReadAll()
	if err != nil || len(rows) != 2301 || rows[0][0] != "time" || rows[2300][len(rows[0])-1] != "e2299" {
		t.Fatalf("%d rows, %v", len(rows), err)
	}
	at := func(row int, column string) string { return rows[row][slices.Index(rows[0], column)] }
	for _, w := range []struct {
		row          int
		column, want string
	}{{1, "description", "'=HYPERLINK(\"https://example.net\"), \"x\"\nsecond line"}, {1, "time", "2026-01-02T03:04:05Z"}, {1, "result", "success"}, {1, "status", ""}, {1, "actor", "dana@example.com"},
		{2, "resource_id", "' @SUM(1)"}, {2, "product", "'+1"}, {2, "resource_type", "'-1"}, {3, "resource_id", "'＝1"}, {3, "product", "'\tx"}, {3, "resource_type", "a=1"}} {
		if got := at(w.row, w.column); got != w.want {
			t.Errorf("row %d has %s %q, not %q", w.row, w.column, got, w.want)
		}
	}

	b.Reset()
	if err := c.Export(t.Context(), cftest.AccountID, audit.Filter{}, audit.JSON, &b, nil); err != nil {
		t.Fatal(err)
	}
	var list []struct{ ID string }
	if err := json.Unmarshal([]byte(b.String()), &list); err != nil || len(list) != 2300 || list[2299].ID != "e2299" {
		t.Fatalf("%d entries, %v", len(list), err)
	}

	many = []map[string]any{{"id": "bare", "action": nil, "actor": nil, "resource": nil, "raw": nil, "zone": nil}}
	b.Reset()
	if err := c.Export(t.Context(), cftest.AccountID, audit.Filter{}, audit.CSV, &b, nil); err != nil || !strings.HasSuffix(b.String(), "\n,,,success"+strings.Repeat(",", 15)+"bare\n") {
		t.Errorf("an entry with nothing in it is %q, %v", b.String(), err)
	}

	many = nil
	for format, want := range map[audit.Format]string{audit.CSV: strings.Join(rows[0], ",") + "\n", audit.JSON: "[]\n"} {
		b.Reset()
		if err := c.Export(t.Context(), cftest.AccountID, audit.Filter{}, format, &b, nil); err != nil || b.String() != want {
			t.Errorf("nothing as %s is %q, %v", format, b.String(), err)
		}
	}
}

// TestExportLegacy writes version 1's entries, and TestExport's failures: a page that does not come, and a file that takes no more.
func TestExportLegacy(t *testing.T) {
	s := withoutV2()
	var b strings.Builder
	if err := audit.NewClient(s.Session()).Export(t.Context(), cftest.AccountID, audit.Filter{}, audit.CSV, &b, nil); err != nil || strings.Count(b.String(), "\n") != 4 || !strings.Contains(b.String(), "change_setting") {
		t.Fatalf("%q, %v", b.String(), err)
	}
	if err := audit.NewClient(s.Session()).Export(t.Context(), cftest.AccountID, audit.Filter{Before: time.Now().Add(20 * time.Hour)}, audit.CSV, io.Discard, nil); err != nil {
		t.Fatal(err)
	}
	pages := asked(s, "/audit_logs")
	if before, err := time.Parse(time.RFC3339, pages[len(pages)-1].Get("before")); err != nil || before.After(time.Now()) {
		t.Errorf("entries still to come are asked for: before %v, %v", before, err)
	}
	s = cftest.Demo()
	if err := audit.NewClient(s.Session()).Export(t.Context(), cftest.AccountID, audit.Filter{}, audit.CSV, full{}, nil); !errors.Is(err, io.ErrShortWrite) {
		t.Errorf("a full disk is %v", err)
	}
	s.Handle("GET /accounts/{account}/logs/audit", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1001, "Something is off")
	})
	if err := audit.NewClient(s.Session()).Export(t.Context(), cftest.AccountID, audit.Filter{}, audit.JSON, io.Discard, nil); err == nil {
		t.Error("an export without its entries succeeds")
	}
}

type full struct{}

func (full) Write([]byte) (int, error) { return 0, io.ErrShortWrite }

// TestMoreFilters sets the filters behind the button, which then says how many there are.
func TestMoreFilters(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	app.WaitFor(newest, wait)
	if app.Exists("id:zone") || len(asked(s, "/product_categories")) != 0 {
		t.Fatal("the filters show, or were asked for, before the button is pressed")
	}
	app.Press("id:filters")
	app.WaitFor("id:zone", wait)
	last := func() string { l := asked(s, "/logs/audit"); return l[len(l)-1].Encode() }
	app.Press("id:result-filter")
	app.WaitFor("id:result-failure", wait)
	app.Press("id:result-failure")
	app.WaitForGone(newest, wait)
	app.WaitFor("text:Delete R2 bucket", wait)
	app.WaitFor("id:filters >> text:Filters · 1", wait)
	app.Press("id:result-filter")
	app.WaitFor("text:Any result >> nth=0", wait)
	app.Press("text:Any result >> nth=0")
	app.WaitFor(newest, wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:product") })
	app.Press("id:product")
	app.WaitFor("id:product-dns", wait)
	app.WaitFor("text:Developer platform", wait)
	app.Press("id:product-dns")
	app.WaitForGone("text:Upload Worker script", wait)
	app.Type("id:zone", "example.net")
	app.Submit("id:zone")
	app.WaitFor("id:empty", wait)
	app.Clear("id:zone")
	app.WaitFor(newest, wait)
	app.Type("id:resource", "1f3870be274f6c49b3e31a0c6728957f")
	app.Submit("id:resource")
	app.WaitForGone(newest, wait)
	app.WaitFor("text:Delete DNS record", wait)
	if q := last(); !strings.Contains(q, "resource_product=dns") || !strings.Contains(q, "resource_id=1f3870be274f6c49b3e31a0c6728957f") || strings.Contains(q, "zone") {
		t.Fatalf("asked for %s", q)
	}
	app.Press("id:filters")
	app.WaitForGone("id:zone", wait)
	app.WaitFor("id:filters >> text:Filters · 2", wait)
}

// TestUnnamedProducts has a field for the product where Cloudflare does not say which there are.
func TestUnnamedProducts(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/logs/audit/product_categories", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusNotFound, 7003, "No route for the URI")
	})
	app := start(t, s, look{})
	app.WaitFor(newest, wait)
	app.Press("id:filters")
	app.WaitFor("id:product-name", wait)
	app.Type("id:product-name", "r2")
	app.Submit("id:product-name")
	app.WaitForGone(newest, wait)
	app.WaitFor("text:Delete R2 bucket", wait)

	// Version 1 finds by website alone.
	app = start(t, withoutV2(), look{})
	app.WaitFor("id:action-type", wait)
	app.Press("id:filters")
	app.WaitFor("id:zone", wait)
	if got := app.Find("id:zone").Props.Label; got != "Zone" {
		t.Errorf("version 1, which knows no IDs of zones, asks for %q", got)
	}
	if app.Exists("id:result-filter") || app.Exists("id:resource") {
		t.Fatal("version 1 offers filters it does not have")
	}
}

func choose(app *nsgotest.App, format string) {
	app.Press("id:export")
	app.WaitFor("id:export-"+format, wait)
	app.Press("id:export-" + format)
}

// TestExportView saves all that the filter finds, also what the list has not come to.
func TestExportView(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, look{})
	path := filepath.Join(t.TempDir(), "log")
	app.SaveFile = func(nsgotest.FileSave) string { return path }
	app.WaitFor(newest, wait)
	app.Type("id:actor", "CI deploys")
	app.Submit("id:actor")
	app.WaitForGone(newest, wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	want, err := audit.NewClient(s.Session()).List(t.Context(), cftest.AccountID, audit.Filter{Actor: "CI deploys", Since: time.Now().AddDate(0, 0, -7)}, audit.Cursor{})
	if err != nil || len(want.Entries) < 20 {
		t.Fatalf("%d entries, %v", len(want.Entries), err)
	}
	choose(app, "json")
	app.WaitUntil(wait, func() bool { return len(app.Saves) == 1 && !app.Exists("id:exporting") })
	name := app.Saves[0].Name
	if !strings.HasPrefix(name, "audit-") || !strings.HasSuffix(name, time.Now().Add(-time.Second).Format(time.DateOnly)+".json") {
		t.Errorf("the file is called %s", name)
	}
	var got []audit.Entry
	app.WaitUntil(wait, func() bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		var list []struct{ ID string }
		if json.Unmarshal(data, &list) != nil {
			return false
		}
		for _, e := range list {
			got = append(got, audit.Entry{ID: e.ID})
		}
		return true
	})
	if !slices.Equal(ids(got), ids(want.Entries)) {
		t.Errorf("the file has %d entries, not %d", len(got), len(want.Entries))
	}
}

// TestExportStop stops an export, which leaves no file and does not ask where to put one; one that fails says why.
func TestExportStop(t *testing.T) {
	s := cftest.Demo()
	var dir string
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		dir = cx.CacheDir()
		return audit.View{Session: s.Session(), AccountID: cftest.AccountID}
	}, nsgotest.Size(360, 760), nsgotest.Clock(core.NewManualClock(time.Now())), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	parts := func() []string { found, _ := filepath.Glob(filepath.Join(dir, "audit-export-*")); return found }
	app.WaitFor(newest, wait)
	page := make([]map[string]any, 0, 1500)
	for i := range cap(page) {
		page = append(page, map[string]any{"id": fmt.Sprint("e", i)})
	}
	release, waiting := make(chan struct{}), make(chan struct{}, 1)
	s.Handle("GET /accounts/{account}/logs/audit", func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Get("cursor") != "" {
			waiting <- struct{}{}
			<-release
		}
		return cftest.Page(r, page)
	})
	choose(app, "csv")
	<-waiting
	app.WaitFor("id:exporting >> text:Exporting: 1,000 entries", wait)
	if b := app.Find("id:export-stop").Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360 {
		t.Errorf("the button to stop is at %+v", b)
	}
	if len(parts()) != 1 {
		t.Errorf("the file is %v", parts())
	}
	app.Press("id:export-stop")
	app.WaitForGone("id:exporting", wait)
	close(release)
	app.WaitUntil(wait, func() bool { return len(parts()) == 0 })
	s.Handle("GET /accounts/{account}/logs/audit", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1001, "Something is off")
	})
	choose(app, "csv")
	app.WaitFor("text:/Something is off/", wait)
	if len(app.Saves) != 0 || len(parts()) != 0 {
		t.Fatalf("asked to save %v, and left %v", app.Saves, parts())
	}
}

// TestFiltersPhone has every filter within a phone's width and named for a screen reader.
func TestFiltersPhone(t *testing.T) {
	app := start(t, cftest.Demo(), look{width: 360})
	app.WaitFor(newest, wait)
	app.Press("id:filters")
	app.WaitUntil(wait, func() bool { return app.Exists("id:product") && app.Enabled("id:product") })
	for id, label := range map[string]string{"period": "Period", "action": "Action", "actor": "Email, token name or IP", "filters": "", "zone": "Website or zone ID", "result-filter": "Result", "product": "Product", "resource": "Resource ID", "export": "Export"} {
		v := app.Find("id:" + id)
		if b := v.Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360 {
			t.Errorf("%s is at %+v", id, b)
		}
		if label != "" && v.Props.Label != label {
			t.Errorf("%s is read as %q", id, v.Props.Label)
		}
	}
	if a, b := app.Find("id:actor").Bounds().Origin.Y, app.Find("id:filters").Bounds().Origin.Y; a-b > 8 || b-a > 8 {
		t.Errorf("the button for more filters is not beside the field: %v and %v", b, a)
	}
}
