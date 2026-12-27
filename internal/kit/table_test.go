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

// TestBlankTrailing puts a badge at the end of a stacked row whose button has nothing to do, and in the row's own place beside one that has.
func TestBlankTrailing(t *testing.T) {
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		ended := func(s string) bool { return s == "a" }
		return kit.Table[string]{Rows: func() []string { return []string{"a", "b"} }, Key: func(s string) string { return s }, TestID: "row", Columns: []kit.Column[string]{
			{Title: "Name", Text: func(s string) string { return "name " + s }},
			{Title: "State", Trailing: true, Text: func(s string) string { return "state " + s }},
			{Trailing: true, Width: 28, Blank: ended, Cell: func(cx *core.Scope, row func() string) core.Node {
				return core.Show{When: func() bool { return !ended(row()) }, Then: func(*core.Scope) core.Node { return ui.Button{Text: "x", Label: "Close"} }}
			}},
		}}
	}, nsgotest.Size(360, 600))
	if b := app.Find("text:state a").Bounds(); b.Origin.X+b.Size.Width != 360-kit.Gutter {
		t.Errorf("the state that ends its row is at %+v", b)
	}
	if state, button := app.Find("text:state b").Bounds(), app.Find("label:Close").Bounds(); state.Origin.X+state.Size.Width > button.Origin.X {
		t.Errorf("the state at %+v is under the button at %+v", state, button)
	}
}

// TestBlankAction keeps the button of an empty page under its words, in the middle, also one that aligns itself.
func TestBlankAction(t *testing.T) {
	app := start(t, func(cx *core.Scope) core.Node {
		return kit.Blank{Title: "Not turned on", Action: kit.DashboardButton(cx, "https://dash.cloudflare.com/")}
	})
	middle := func(b core.Bounds) core.Points { return b.Origin.X + b.Size.Width/2 }
	if words, button := middle(app.Find("text:Not turned on").Bounds()), middle(app.Find("id:open-dashboard").Bounds()); max(words-button, button-words) > 1 {
		t.Errorf("the button's middle is at %v, that of the words at %v", button, words)
	}
}

// server is a row whose name changes while its ID stays.
type server struct{ id, name string }

// TestRowsStay keeps the row of a key through a reload that moves it, so that a menu open in it stays, and has it show, say and open what is new.
func TestRowsStay(t *testing.T) {
	for _, width := range []core.Points{700, 360} {
		var rows *core.Signal[[]server]
		var opened server
		built, gone := 0, 0
		app := start(t, func(cx *core.Scope) core.Node {
			rows = core.NewSignalFunc(cx, []server{{"1", "one"}, {"2", "two"}, {"3", "three"}}, nil)
			return kit.Table[server]{Rows: rows.Get, Key: func(s server) string { return s.id }, TestID: "row", OnOpen: func(s server) { opened = s }, Empty: kit.Blank{Title: "No servers"}, Columns: []kit.Column[server]{
				{Title: "Name", Text: func(s server) string { return s.name }},
				{Title: "State", Trailing: true, Text: func(s server) string { return "up " + s.id }, Cell: func(cx *core.Scope, row func() server) core.Node {
					built++
					cx.Cleanup(func() { gone++ })
					return core.Text{ContentFunc: func() string { return "cell " + row().name }}
				}},
			}}
		})
		app.Resize(width, 600)
		app.WaitFor("id:row-3", wait)
		set := func(now ...server) {
			app.Post(func() { rows.Set(now) })
			app.Settle()
		}
		built, gone = 0, 0
		set(server{"3", "tres"}, server{"1", "one"}, server{"2", "two"})
		if built != 0 || gone != 0 {
			t.Errorf("at %v points a reload built %d cells and dropped %d", width, built, gone)
		}
		first, second := app.Find("id:row-3"), app.Find("id:row-1")
		if first.Bounds().Origin.Y >= second.Bounds().Origin.Y {
			t.Errorf("at %v points the rows keep their old order", width)
		}
		if got := first.Props.Label; !strings.HasPrefix(got, "tres, ") || !strings.HasSuffix(got, "up 3") {
			t.Errorf("at %v points the row reads %q", width, got)
		}
		if !app.Exists("text:tres") || !app.Exists("text:cell tres") || app.Exists("text:three") {
			t.Errorf("at %v points the row shows its old name", width)
		}
		app.Press("id:row-3")
		if opened != (server{"3", "tres"}) {
			t.Errorf("at %v points the row opens %+v", width, opened)
		}
		set(server{"2", "two"})
		if app.Exists("id:row-1") || !app.Exists("text:cell two") {
			t.Errorf("at %v points a shorter reload leaves %q", width, app.Texts())
		}
		set()
		if !app.Exists("text:No servers") {
			t.Errorf("at %v points a table without rows shows %q", width, app.Texts())
		}
	}
}

// TestCellAlone works out again only what reads the signal that changed: a row's own texts, not the rows and not the other rows.
func TestCellAlone(t *testing.T) {
	for _, width := range []core.Points{700, 360} {
		states := map[string]*core.Signal[string]{}
		asked, read := 0, map[string]int{}
		app := start(t, func(cx *core.Scope) core.Node {
			for _, id := range []string{"a", "b"} {
				states[id] = core.NewSignal(cx, "off")
			}
			return kit.Table[string]{Rows: func() []string { asked++; return []string{"a", "b"} }, Key: func(s string) string { return s }, TestID: "row", OnOpen: func(string) {}, Columns: []kit.Column[string]{
				{Title: "Name", Text: func(s string) string { return "name " + s }},
				{Title: "State", Text: func(s string) string { read[s]++; return s + " is " + states[s].Get() }},
			}}
		})
		app.Resize(width, 600)
		app.WaitFor("text:a is off", wait)
		asked = 0
		clear(read)
		app.Post(func() { states["a"].Set("on") })
		app.Settle()
		if !app.Exists("text:a is on") || !strings.HasSuffix(app.Find("id:row-a").Props.Label, "a is on") {
			t.Errorf("at %v points the row shows %q and reads %q", width, app.Texts(), app.Find("id:row-a").Props.Label)
		}
		if asked != 0 || read["b"] != 0 {
			t.Errorf("at %v points it asked for the rows %d times and read the other row %d times", width, asked, read["b"])
		}
		// The text and the label, and stacked also whether there is a text, for it and for its line.
		if most := map[core.Points]int{700: 2, 360: 4}[width]; read["a"] > most {
			t.Errorf("at %v points it read the row %d times, not %d", width, read["a"], most)
		}
	}
}

// TestRowActs offers on a row what its controls do now, for the item that the row has now.
func TestRowActs(t *testing.T) {
	var on *core.Signal[bool]
	var rows *core.Signal[[]string]
	var done []string
	app := start(t, func(cx *core.Scope) core.Node {
		on, rows = core.NewSignal(cx, false), core.NewSignalFunc(cx, []string{"a", "b"}, nil)
		return kit.Table[string]{Rows: rows.Get, Key: func(s string) string { return s }, TestID: "row", OnOpen: func(string) {}, Columns: []kit.Column[string]{{Title: "Name", Text: func(s string) string { return s }}},
			Acts: func(s string) []kit.Act {
				return []kit.Act{kit.Switching(cx, on.Get(), func(now bool) { done = append(done, s+strconv.FormatBool(now)); on.Set(now) }), {Label: "Delete", Do: func() { done = append(done, "delete "+s) }}}
			}}
	})
	app.WaitFor("id:row-b", wait)
	app.AccessibilityAction("id:row-b", "Turn on")
	app.AccessibilityAction("id:row-b", "Turn off")
	app.Post(func() { rows.Set([]string{"b", "a"}) })
	app.Settle()
	app.AccessibilityAction("id:row-b", "Delete")
	if got := strings.Join(done, ", "); got != "btrue, bfalse, delete b" {
		t.Errorf("the row's actions did %s", got)
	}
}

// TestTableLoadsMore asks for the next rows once for each number of them, however often the same ones come.
func TestTableLoadsMore(t *testing.T) {
	var rows *core.Signal[[]string]
	asked := 0
	app := start(t, func(cx *core.Scope) core.Node {
		rows = core.NewSignalFunc(cx, []string{"a", "b"}, nil)
		return kit.Table[string]{Rows: rows.Get, Key: func(s string) string { return s }, TestID: "row", OnLoadMore: func() { asked++ }, Columns: []kit.Column[string]{{Title: "Name", Text: func(s string) string { return s }}}}
	})
	for _, step := range []struct {
		rows []string
		want int
	}{{[]string{"a", "b"}, 1}, {[]string{"a", "b", "c"}, 2}} {
		app.Post(func() { rows.Set(step.rows) })
		app.Settle()
		if asked != step.want {
			t.Errorf("with %d rows the table asked for more %d times, not %d", len(step.rows), asked, step.want)
		}
	}
}

// TestTableColumns lines the cells up under their titles, and drops the titles and the wide columns where the rows stack.
func TestTableColumns(t *testing.T) {
	app := start(t, func(*core.Scope) core.Node {
		text := func(s string) func(string) string { return func(string) string { return s } }
		return kit.Table[string]{Rows: func() []string { return []string{"a"} }, Key: func(s string) string { return s }, TestID: "row", Columns: []kit.Column[string]{
			{Title: "Name", Flex: 2, Text: text("acme")}, {Title: "Size", Width: 100, End: true, Text: text("1,024 MB")}, {Title: "Note", Text: text("fine")}, {Title: "ID", Width: 60, Mono: true, Wide: true, Text: text("0123")},
		}}
	})
	app.WaitFor("text:acme", wait)
	left := func(text string) core.Points { return app.Find("text:" + text).Bounds().Origin.X }
	right := func(text string) core.Points { return left(text) + app.Find("text:"+text).Bounds().Size.Width }
	near := func(what string, got, want core.Points) {
		t.Helper()
		if got < want-1 || got > want+1 {
			t.Errorf("%s is at %v, not %v", what, got, want)
		}
	}
	near("the name", left("acme"), left("Name"))
	near("the size's end", right("1,024 MB"), right("Size"))
	near("the note", left("fine"), left("Note"))
	near("the ID", left("0123"), 700-kit.Gutter-60)
	// The name shares what the fixed widths and the gaps leave with the note, two to one.
	near("the note", left("Note"), kit.Gutter+(700-2*kit.Gutter-160-3*16)*2/3+16+100+16)
	app.Resize(360, 600)
	for _, gone := range []string{"text:Name", "text:Note", "text:0123"} {
		if app.Exists(gone) {
			t.Errorf("a phone shows %s", gone)
		}
	}
	near("the size below the name", left("1,024 MB"), left("acme"))
	app.Resize(700, 600)
	if !app.Exists("text:Name") || !app.Exists("text:0123") {
		t.Errorf("the columns do not come back: %q", app.Texts())
	}
}
