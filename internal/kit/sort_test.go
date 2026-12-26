package kit_test

import (
	"cmp"
	"fmt"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

type parcel struct {
	name string
	size int
}

// parcels shows a table of three in the order they come, of which the name and the size compare.
func parcels(t *testing.T, width core.Points) *nsgotest.App {
	t.Helper()
	rows := []parcel{{"beta", 20}, {"Alpha", 3}, {"gamma", 100}}
	return nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return kit.Root(cx, func(*core.Scope) core.Node {
			return core.View{Style: ui.FillRest, Children: []core.Node{kit.Table[parcel]{TestID: "parcel", Label: "Parcels", Rows: func() []parcel { return rows }, Key: func(p parcel) string { return p.name }, Columns: []kit.Column[parcel]{
				{Title: "Name", Flex: 1, Compare: kit.ByText(func(p parcel) string { return p.name }), Text: func(p parcel) string { return p.name }},
				{Title: "Size", Width: 90, End: true, Compare: kit.ByNumber(func(p parcel) int { return p.size }), Text: func(p parcel) string { return fmt.Sprint(p.size) }},
				{Title: "Place", Width: 90, Text: func(parcel) string { return "Shelf" }},
			}}}}
		})
	}, nsgotest.Size(width, 600), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// order is the names in the order they stand.
func order(app *nsgotest.App) []string {
	names := []string{"beta", "Alpha", "gamma"}
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Compare(app.Find("text:"+a).Bounds().Origin.Y, app.Find("text:"+b).Bounds().Origin.Y)
	})
	return names
}

// TestSortHeader sorts by a title, then the other way round, then not at all, and tells a screen reader each time.
func TestSortHeader(t *testing.T) {
	app := parcels(t, 700)
	app.WaitFor("text:gamma", wait)
	if n := len(app.Query("id:sort")); n != 2 || app.Exists("id:sort-menu") {
		t.Fatalf("%d titles sort, and the menu shows: %v", n, app.Exists("id:sort-menu"))
	}
	for _, step := range []struct {
		press, said string
		want        []string
	}{
		{"label:Sort by Name", "Sorted by Name, ascending", []string{"Alpha", "beta", "gamma"}},
		{"label:Sorted by Name, ascending", "Sorted by Name, descending", []string{"gamma", "beta", "Alpha"}},
		{"label:Sort by Size", "Sorted by Size, ascending", []string{"Alpha", "beta", "gamma"}},
		{"label:Sorted by Size, ascending", "Sorted by Size, descending", []string{"gamma", "beta", "Alpha"}},
		{"label:Sorted by Size, descending", "Default order", []string{"beta", "Alpha", "gamma"}},
	} {
		app.Press(step.press)
		app.WaitUntil(wait, func() bool { return slices.Equal(order(app), step.want) })
		if n := len(app.Announced); n == 0 || app.Announced[n-1] != step.said {
			t.Errorf("after %s a screen reader hears %q", step.press, app.Announced)
		}
	}
}

// TestSortMenu sorts stacked rows, which have no titles, by a menu.
func TestSortMenu(t *testing.T) {
	app := parcels(t, 360)
	app.WaitFor("id:sort-menu", wait)
	if app.Exists("id:sort") {
		t.Fatal("titles show over stacked rows")
	}
	choose := func(item string) {
		app.Press("id:sort-menu")
		app.WaitFor(item, wait)
		app.Press(item)
		app.WaitForGone("id:sort-none", wait)
	}
	choose("role:menuitem Size")
	app.WaitUntil(wait, func() bool { return slices.Equal(order(app), []string{"Alpha", "beta", "gamma"}) })
	if !app.Exists("text:Sorted by Size, ascending") {
		t.Error("the button does not say how the rows are sorted")
	}
	choose("role:menuitem Size")
	app.WaitUntil(wait, func() bool { return slices.Equal(order(app), []string{"gamma", "beta", "Alpha"}) })
	choose("id:sort-none")
	app.WaitUntil(wait, func() bool { return slices.Equal(order(app), []string{"beta", "Alpha", "gamma"}) })
}

// TestShared hands a link to other apps on a phone, and only copies it on a desktop.
func TestShared(t *testing.T) {
	const link = "https://example.com/report"
	for os, phone := range map[core.OS]bool{core.OSIOS: true, core.OSAndroid: true, core.OSMacOS: false} {
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			return kit.Root(cx, func(cx *core.Scope) core.Node { return kit.Shared(cx, "Link", func() string { return link }) })
		}, nsgotest.Size(360, 600), nsgotest.Environment(core.Environment{OS: os, Idiom: core.IdiomPhone, Locale: "en-US"}))
		app.WaitFor("label:Copy Link", wait)
		if app.Exists("label:Share Link") != phone {
			t.Errorf("on %s it can be shared: %v", os, !phone)
		}
		if phone {
			app.Press("label:Share Link")
			app.Settle()
			if len(app.Shares) != 1 || app.Shares[0].Text != link {
				t.Errorf("on %s the shares are %+v", os, app.Shares)
			}
		}
	}
}
