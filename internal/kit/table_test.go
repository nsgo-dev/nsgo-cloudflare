package kit_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// TestShortBesideLong keeps a short column whole on a phone when a long one stands beside it.
func TestShortBesideLong(t *testing.T) {
	long := strings.Repeat("v=DKIM1; h=sha256; ", 20)
	column := func(width core.Points, title, text string) kit.Column[string] {
		return kit.Column[string]{Title: title, Width: width, Text: func(string) string { return text }}
	}
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return kit.Table[string]{Rows: func() []string { return []string{"a"} }, Key: func(s string) string { return s }, TestID: "row",
			Columns: []kit.Column[string]{column(0, "Name", "a"), column(64, "Type", "TXT"), column(0, "Content", long)}}
	}, nsgotest.Size(360, 600))
	short, rest := app.Find("text:TXT").Bounds(), app.Find("text:"+strings.TrimSpace(long)).Bounds()
	if short.Size.Width < 18 {
		t.Errorf("the type is %v wide", short.Size.Width)
	}
	if end := rest.Origin.X + rest.Size.Width; end > 360 || rest.Origin.X < short.Origin.X+short.Size.Width {
		t.Errorf("the content is at %+v beside the type at %+v", rest, short)
	}
}

// TestRowsOnce asks for the rows, which a filter has to work out, a few times for each change and not again for each row.
func TestRowsOnce(t *testing.T) {
	all := make([]string, 1000)
	for i := range all {
		all[i] = "row " + strconv.Itoa(i)
	}
	asked := 0
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		query := core.NewSignal(cx, "")
		return core.VStack(core.Style{FlexGrow: 1},
			kit.Search(cx, query, "Filter"),
			kit.Table[string]{TestID: "row", Key: func(s string) string { return s }, Columns: []kit.Column[string]{{Title: "Name", Text: func(s string) string { return s }}},
				Rows: func() (shown []string) {
					asked++
					for _, s := range all {
						if kit.Matches(query.Get(), s) {
							shown = append(shown, s)
						}
					}
					return shown
				}})
	}, nsgotest.Size(900, 600))
	if asked > 10 {
		t.Errorf("the table asked for its rows %d times to open", asked)
	}
	asked = 0
	app.Type("id:search", "9")
	if asked > 10 {
		t.Errorf("the table asked for its rows %d times for a letter", asked)
	}
	if app.Exists("text:row 0") || !app.Exists("text:row 9") {
		t.Error("the table shows other rows than the filter leaves")
	}
}

// TestTableNumber keeps a number whole on a phone, where the texts beside it are cut.
func TestTableNumber(t *testing.T) {
	type entry struct{ name, provider, time, cost string }
	rows := []entry{{"short", "OpenAI", "Dec 1", "$0.000921"}, {"long", "Google AI Studio on Vertex", "December 1, 9:10:38 AM", "$0.000922"}}
	column := func(width core.Points, end bool, text func(entry) string) kit.Column[entry] {
		return kit.Column[entry]{Title: "Title", Width: width, End: end, Text: text}
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		return kit.Root(cx, func(*core.Scope) core.Node {
			return core.View{Style: ui.FillRest, Children: []core.Node{kit.Table[entry]{TestID: "entry", Label: "Entries", Rows: func() []entry { return rows }, Key: func(e entry) string { return e.name }, Columns: []kit.Column[entry]{
				{Title: "Name", Flex: 1, Text: func(e entry) string { return e.name }},
				column(124, false, func(e entry) string { return e.provider }), column(132, false, func(e entry) string { return e.time }), column(76, true, func(e entry) string { return e.cost })}}}}
		})
	}, nsgotest.Size(300, 600), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("text:"+rows[1].cost, wait)
	whole, beside := app.Find("text:"+rows[0].cost).Frame.Size.Width, app.Find("text:"+rows[1].cost).Frame.Size.Width
	if beside < whole-1 {
		t.Fatalf("the cost has %v points beside long texts, and needs %v", beside, whole)
	}
}

// TestEmptyBesideFull leaves no room on a phone for a column with nothing to say, before those that say something.
func TestEmptyBesideFull(t *testing.T) {
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return kit.Table[string]{Rows: func() []string { return []string{"a", "b"} }, Key: func(s string) string { return s }, TestID: "row", Columns: []kit.Column[string]{
			{Title: "Name", Text: func(s string) string { return "name " + s }},
			{Title: "Email", Text: func(s string) string {
				if s == "a" {
					return ""
				}
				return "b@example.com"
			}},
			{Title: "Role", Text: func(s string) string { return "role " + s }},
		}}
	}, nsgotest.Size(360, 600))
	name, role := app.Find("text:name a").Bounds(), app.Find("text:role a").Bounds()
	if name.Origin.X != role.Origin.X {
		t.Errorf("the role starts at %v below a name at %v", role.Origin.X, name.Origin.X)
	}
	if email, role := app.Find("text:b@example.com").Bounds(), app.Find("text:role b").Bounds(); role.Origin.X < email.Origin.X+email.Size.Width {
		t.Errorf("the role at %+v covers the address at %+v", role, email)
	}
}
