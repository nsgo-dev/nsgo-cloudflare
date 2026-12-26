package r2_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestBasinCatalog turns a bucket's catalog off and on, and reads what is in it.
func TestBasinCatalog(t *testing.T) {
	s := cftest.Demo()
	c, ctx := r2.NewClient(s.Session()), t.Context()
	got, err := c.Catalog(ctx, account, lake.Name)
	if err != nil || !got.On || got.URI != "https://catalog.cloudflarestorage.com/"+account+"/acme-lakehouse" || got.Warehouse != account+"_acme-lakehouse" {
		t.Fatalf("Catalog = %+v, %v", got, err)
	}
	if got, err := c.Catalog(ctx, account, "staging"); err != nil || got != (r2.Catalog{}) {
		t.Errorf("Catalog of a bucket without one = %+v, %v", got, err)
	}
	if list, err := c.Namespaces(ctx, account, lake.Name, nil); err != nil || !slices.EqualFunc(list, [][]string{{"sales"}, {"web"}}, slices.Equal) {
		t.Errorf("Namespaces = %v, %v", list, err)
	}
	if list, err := c.Namespaces(ctx, account, lake.Name, []string{"sales"}); err != nil || !slices.EqualFunc(list, [][]string{{"sales", "emea"}}, slices.Equal) {
		t.Errorf("Namespaces of sales = %v, %v", list, err)
	}
	if list, err := c.Tables(ctx, account, lake.Name, []string{"sales"}); err != nil || len(list) != 2 || list[1].Name != "orders" || !strings.HasPrefix(list[1].Location, "s3://acme-lakehouse/") || list[1].Updated.IsZero() {
		t.Errorf("Tables = %+v, %v", list, err)
	}
	if list, err := c.Tables(ctx, account, lake.Name, []string{"sales", "emea"}); err != nil || len(list) != 1 || !list[0].Updated.IsZero() {
		t.Errorf("Tables of a namespace in another = %+v, %v", list, err)
	}

	if err := c.SetCatalog(ctx, account, lake.Name, false); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Catalog(ctx, account, lake.Name); err != nil || got.On || got.Warehouse == "" {
		t.Errorf("once off, Catalog = %+v, %v", got, err)
	}
	if _, err := c.Tables(ctx, account, lake.Name, []string{"sales"}); session.KindOf(err) != session.KindNotFound {
		t.Errorf("once off, Tables = %v", err)
	}
	if err := c.SetCatalog(ctx, account, lake.Name, true); err != nil {
		t.Fatal(err)
	}
	if list, err := c.Tables(ctx, account, lake.Name, []string{"web"}); err != nil || len(list) != 1 {
		t.Errorf("back on, Tables = %+v, %v", list, err)
	}
}

// TestBasinCatalogPages reads every page of a long list.
func TestBasinCatalogPages(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/basin-catalog/{bucket}/namespaces", func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Get("page_token") == "" {
			return cftest.Result(map[string]any{"namespaces": []any{[]string{"a"}}, "next_page_token": "more"})
		}
		return cftest.Result(map[string]any{"namespaces": []any{[]string{"b"}}, "next_page_token": nil})
	})
	s.Handle("GET /accounts/{account}/basin-catalog/{bucket}/namespaces/{namespace}/tables", func(r *cftest.Request) cftest.Response {
		if r.URL.Query().Get("page_token") == "" {
			// Without details a table still has its name.
			return cftest.Result(map[string]any{"identifiers": []any{map[string]any{"name": "one"}}, "details": nil, "next_page_token": "more"})
		}
		return cftest.Result(map[string]any{"identifiers": []any{map[string]any{"name": "two"}}})
	})
	c := r2.NewClient(s.Session())
	if list, err := c.Namespaces(t.Context(), account, lake.Name, nil); err != nil || len(list) != 2 {
		t.Errorf("Namespaces = %v, %v", list, err)
	}
	if list, err := c.Tables(t.Context(), account, lake.Name, []string{"a"}); err != nil || len(list) != 2 || list[1].Name != "two" {
		t.Errorf("Tables = %+v, %v", list, err)
	}
}

// openLake shows the settings of acme-lakehouse, with all in them loaded.
func openLake(t *testing.T, s *cftest.Server, width core.Points, env ...func(*core.Environment)) *nsgotest.App {
	t.Helper()
	const wait = 5 * time.Second
	app := start(t, s, width, env...)
	app.WaitFor("id:bucket-acme-lakehouse", wait)
	app.Press("id:bucket-acme-lakehouse")
	app.WaitFor("id:object-exports/", wait)
	app.Press("id:settings")
	app.WaitUntil(wait, func() bool { return app.Exists("id:settings-page") && app.Enabled("id:settings-page >> id:refresh") })
	return app
}

// TestCatalogSettings turns a catalog off after asking and on again, and opens its tables.
func TestCatalogSettings(t *testing.T) {
	const wait = 5 * time.Second
	for _, width := range []core.Points{900, 360} {
		s := cftest.Demo()
		app := openLake(t, s, width)
		app.ScrollIntoView("id:catalog-switch")
		if !app.Exists("label:Copy Catalog URI") || !app.Exists("label:Copy Warehouse") {
			t.Fatalf("no way to copy what an engine needs: %q", app.Texts())
		}
		app.Press("id:catalog-switch")
		app.WaitFor("id:confirm-action", wait)
		app.Press("id:confirm-action")
		app.WaitForGone("id:catalog-uri", wait)
		app.ScrollIntoView("id:catalog-switch")
		app.Press("id:catalog-switch")
		app.WaitFor("id:catalog-uri", wait)

		app.ScrollIntoView("id:catalog-tables")
		app.Press("id:catalog-tables")
		app.WaitFor("id:entry-sales/", wait)
		app.Press("id:entry-sales/")
		app.WaitFor("id:entry-orders", wait)
		app.Press("id:entry-emea/")
		app.WaitFor("id:entry-returns", wait)
		// The page below is out of the way once this one has come in.
		app.Advance(time.Second)
		app.Press("label:Back")
		app.WaitForGone("id:entry-returns", wait)
		app.Press("id:entry-orders")
		app.WaitFor("id:table-location", wait)
		if !app.Exists("id:table-location >> text:/^s3:/") {
			t.Fatalf("the table says %q", app.Texts())
		}
		app.Press("id:table-info-close")
		app.WaitForGone("id:table-info", wait)
		app.Type("id:search", "zzz")
		app.WaitFor("id:no-match", wait)
	}
}

// TestCatalogRefused says what Cloudflare says where the catalog does not load, and leaves it out where there can be none.
func TestCatalogRefused(t *testing.T) {
	const wait = 5 * time.Second
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/basin-catalog/{bucket}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := openLake(t, s, 900)
	app.WaitFor("id:catalog >> id:row-failure", wait)
	app = start(t, s, 900)
	app.WaitFor("id:bucket-eu/acme-customer-records", wait)
	app.Press("id:bucket-eu/acme-customer-records")
	app.WaitFor("id:object-2026/", wait)
	app.Press("id:settings")
	app.WaitUntil(wait, func() bool { return app.Exists("id:settings-page") && app.Enabled("id:settings-page >> id:refresh") })
	if app.Exists("id:catalog") {
		t.Error("a bucket held to a jurisdiction offers a catalog")
	}
}

// TestLookCatalog saves how a bucket's catalog looks.
func TestLookCatalog(t *testing.T) {
	const wait = 5 * time.Second
	for _, l := range []struct {
		prefix, locale string
		width          core.Points
	}{{"", "en-US", 900}, {"phone-", "en-US", 360}, {"chinese-", "zh-Hans-CN", 900}} {
		app := openLake(t, cftest.Demo(), l.width, func(e *core.Environment) { e.Locale = l.locale })
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(l.prefix + name)
		}
		app.ScrollIntoView("id:catalog-tables")
		shot("catalog")
		app.Press("id:catalog-tables")
		app.WaitFor("id:entry-sales/", wait)
		app.Press("id:entry-sales/")
		app.WaitFor("id:entry-orders", wait)
		shot("catalog-tables")
		app.Press("id:entry-orders")
		app.WaitFor("id:table-location", wait)
		shot("catalog-table")
	}
}
