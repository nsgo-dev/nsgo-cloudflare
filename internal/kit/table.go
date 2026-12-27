package kit

import (
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// CompactWidth is the table width below which a row stacks its columns, as on a phone.
const CompactWidth core.Points = 560

// Column is a column of a Table.
type Column[T any] struct {
	Title string
	// Text gives the cell's text; Cell draws it instead when set, and Text is then what assistive technology reads for it, as of a badge or a switch. row follows the cell as the list scrolls it to another item, so read it inside ContentFunc and the like.
	Text func(T) string
	Cell func(cx *core.Scope, row func() T) core.Node
	// Width is a fixed width; without it the column shares the rest by Flex, 1 when 0.
	Width core.Points
	Flex  float32
	// Mono sets IDs, addresses and code in the monospaced face, End lines numbers up at the column's end.
	Mono, End bool
	// Lines is how many lines its text may take, 1 when 0, for one that a single line cuts before it says anything.
	Lines int
	// Trailing keeps the column at the row's end when the row stacks, as for a status; the others go under the first one, on one line.
	Trailing bool
	// Blank says that Cell has nothing for an item, so that a Trailing column takes no room at the end of its stacked row.
	Blank func(T) bool
	// Wide leaves the column out when the row stacks.
	Wide bool
	// Compare, when set, lets the user sort the rows by the column, and is negative where a comes before b: ByText, ByNumber and ByTime make one. It is for a table whose rows are all there, and whose own order means nothing.
	Compare func(a, b T) int
}

// Table is rows of a resource under their columns' titles, built as they scroll into view. It fills what holds it, and stacks each row's columns where it is narrow. A finger that pulls it down loads the page's data again.
type Table[T any] struct {
	Columns []Column[T]
	Rows    func() []T
	Key     func(T) string
	// OnOpen receives a pressed row.
	OnOpen func(T)
	// Name is what assistive technology calls a row, its first column's text when nil. The other columns' texts follow it.
	Name func(T) string
	// Acts are what the controls inside a row do. VoiceOver on a phone takes a pressable row as one element and does not reach them, so it offers these on the row.
	Acts func(T) []Act
	// Empty shows while there are no rows, as when a filter matches none.
	Empty core.Node
	// OnLoadMore runs as the end of the rows comes near, once per number of rows: rows that failed to come, or were dropped, are not asked for again until the number changes, not even by a refresh that brings the same ones. Offer to try again, as Trouble does.
	OnLoadMore func()
	// Paged says that a button under the table adds rows, as OnLoadMore does by itself. Loading the page's data again starts such a table over, so it does not happen by itself while the user is further down.
	Paged bool
	Label string
	// TestID names the table; its rows are TestID, "-" and their keys.
	TestID string
}

// Act is something to do with a row besides opening it.
type Act struct {
	Label string
	Do    func()
}

// Acts are items' as a row's, without those disabled now: a row's menu gives its own to Table.Acts.
func Acts(items ...core.Node) []Act {
	var acts []Act
	for _, n := range items {
		if i, ok := n.(ui.MenuItem); ok && (i.Disabled == nil || !i.Disabled()) {
			acts = append(acts, Act{Label: i.Text, Do: i.OnSelect})
		}
	}
	return acts
}

// Switching is what a row's switch does, which is on now.
func Switching(cx *core.Scope, on bool, change func(on bool)) Act {
	label := locales.TurnOn(cx)
	if on {
		label = locales.TurnOff(cx)
	}
	return Act{Label: label, Do: func() { change(!on) }}
}

// Picking is what a row's checkbox does, which has the row selected now or not.
func Picking(cx *core.Scope, selected bool, change func(on bool)) Act {
	label := locales.Select(cx)
	if selected {
		label = locales.Deselect(cx)
	}
	return Act{Label: label, Do: func() { change(!selected) }}
}

// Copying is what a row's CopyCell does.
func Copying(cx *core.Scope, name, text string) Act {
	return Act{Label: locales.Copy(cx, name), Do: func() { copyText(cx, text) }}
}

// OnOff is the text of a column of switches.
func OnOff(cx *core.Scope, on bool) string {
	if on {
		return locales.On(cx)
	}
	return locales.Off(cx)
}

// Render implements core.Node.
func (t Table[T]) Render(cx *core.Scope) core.Node {
	// The list asks for the key of every row, and each cell for its own row: a filter that ran each time would go over all rows as often as there are rows.
	// It holds them as any, since a memo is generic too and would be compiled for each type of row.
	order := core.NewSignal(cx, 0)
	memo := core.NewMemoFunc(cx, func() any {
		all, by := t.Rows(), order.Get()
		if by == 0 {
			return all
		}
		all, compare := slices.Clone(all), t.Columns[max(by, -by)-1].Compare
		slices.SortStableFunc(all, func(a, b T) int {
			if by < 0 {
				a, b = b, a
			}
			return compare(a, b)
		})
		return all
	}, nil)
	// The memo gives nil, which has no type, when the table is gone before anything read it.
	rows := func() []T { all, _ := memo.Get().([]T); return all }
	// The list may ask for a row that a shorter reload just took away, before it drops the cell.
	at := func(i int) T {
		if all := rows(); i < len(all) {
			return all[i]
		}
		var zero T
		return zero
	}
	out := table{count: func() int { return len(rows()) }, key: func(i int) string { return t.Key(at(i)) }, empty: t.Empty, onLoadMore: t.OnLoadMore, paged: t.Paged || t.OnLoadMore != nil, label: t.Label, testID: t.TestID, order: order}
	if t.OnOpen != nil {
		out.open = func(i int) { t.OnOpen(at(i)) }
	}
	if t.Name != nil {
		out.name = func(i int) string { return t.Name(at(i)) }
	}
	if t.Acts != nil {
		out.acts = func(i int) []Act { return t.Acts(at(i)) }
	}
	for _, c := range t.Columns {
		to := column{title: c.Title, lines: max(c.Lines, 1), width: c.Width, flex: c.Flex, mono: c.Mono, end: c.End, trailing: c.Trailing, wide: c.Wide, sorts: c.Compare != nil}
		if c.Blank != nil {
			to.blank = func(i int) bool { return c.Blank(at(i)) }
		}
		if c.Text != nil {
			to.text = func(i int) string { return c.Text(at(i)) }
		}
		if c.Cell != nil {
			to.draw = func(cx *core.Scope, index func() int) core.Node { return c.Cell(cx, func() T { return at(index()) }) }
		}
		out.columns = append(out.columns, to)
	}
	return out.render(cx)
}

// table is a Table that knows its rows by their index alone. What is generic is compiled for each type of row, of which there are more than fifty, so only what needs the type is in Render, and all else is here, in a program once.
type table struct {
	columns []column
	count   func() int
	// key, open, name, acts and a column's text, draw and blank are for the row at an index, and read the rows; they are nil where the Table has none.
	key           func(i int) string
	open          func(i int)
	name          func(i int) string
	acts          func(i int) []Act
	empty         core.Node
	onLoadMore    func()
	paged         bool
	label, testID string
	// order is the column the user sorts by, counted from 1, negative for the last first, and 0 for the order the rows come in.
	order *core.Signal[int]
}

type column struct {
	title                     string
	text                      func(i int) string
	draw                      func(cx *core.Scope, index func() int) core.Node
	blank                     func(i int) bool
	width                     core.Points
	flex                      float32
	lines                     int
	mono, end, trailing, wide bool
	sorts                     bool
}

func (t table) render(cx *core.Scope) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	compact := core.NewMemo(cx, func() bool {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < CompactWidth
	})
	f := &focus{cx: cx, table: t, cells: map[*core.Ref]func() int{}}
	cx.Effect(f.follow)
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Show{When: func() bool { return !compact.Get() }, Then: func(cx *core.Scope) core.Node { return t.header(cx) }},
		core.Show{When: func() bool {
			return compact.Get() && t.count() > 1 && slices.ContainsFunc(t.columns, func(c column) bool { return c.sorts })
		}, Then: t.sortMenu},
		core.Dynamic(func(cx *core.Scope) core.Node { return t.list(cx, compact.Get(), f) }),
	}}
}

func (c column) box() core.Style {
	s := core.Style{MinWidth: core.Pt(0), JustifyContent: core.JustifyCenter}
	if c.width > 0 {
		s.Width, s.FlexShrink = core.Pt(c.width), core.NoShrink
	} else {
		s.FlexGrow, s.FlexShrink, s.FlexBasis = max(c.flex, 1), core.Shrink(1), core.Pt(0)
		if c.flex > 0 {
			s.FlexGrow = c.flex
		}
	}
	if c.end {
		s.AlignItems = core.AlignEnd
	}
	return s
}

func (t table) header(cx *core.Scope) core.Node {
	cells := make([]core.Node, len(t.columns))
	for i, c := range t.columns {
		title := core.Text{Content: c.title, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}
		if c.sorts {
			cells[i] = t.sortHeader(cx, i+1, title)
			continue
		}
		cells[i] = core.View{Style: c.box(), Children: []core.Node{title}}
	}
	return core.HStack(core.Style{Gap: 16, Padding: core.Symmetric(8, Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, cells...)
}

// spoken is what assistive technology reads for a row, which hears nothing of its cells: what they show, after their columns' titles where those show too.
func (t table) spoken(i int, compact bool) string {
	var b strings.Builder
	wrote := false
	add := func(s string) {
		if wrote {
			b.WriteString(", ")
		}
		b.WriteString(s)
		wrote = true
	}
	if t.name != nil {
		add(t.name(i))
	}
	named := false
	for _, c := range t.columns {
		text := ""
		if c.text != nil {
			text = c.text(i)
		}
		switch {
		case !named && (c.title != "" || c.text != nil):
			// The first column names the row unless Name does; one before it without a title holds a checkbox.
			named = true
			if t.name == nil {
				add(text)
			}
		case text == "" || compact && c.wide:
		case compact:
			add(text)
		default:
			if strings.TrimSpace(c.title) == "" {
				add(strings.TrimSpace(text))
			} else if strings.TrimSpace(text) == "" {
				add(strings.TrimSpace(c.title))
			} else {
				if wrote {
					b.WriteString(", ")
				}
				b.WriteString(strings.TrimLeft(c.title, " \t\n\r"))
				b.WriteByte(' ')
				b.WriteString(strings.TrimRight(text, " \t\n\r"))
				wrote = true
			}
		}
	}
	return b.String()
}

// focus keeps the keyboard's place in a table: when the row that had it goes, as one just deleted, the one that takes its place has it next. Without that the user would start over from the window's first control.
type focus struct {
	cx    *core.Scope
	table table
	cells map[*core.Ref]func() int
	// last is the row that had the focus, or whose menu or dialog has it now, and index where it stands.
	last  string
	index int
}

// cell registers a row, for as long as cx.
func (f *focus) cell(cx *core.Scope, index func() int) *core.Ref {
	ref := new(core.Ref)
	f.cells[ref] = index
	cx.Cleanup(func() { delete(f.cells, ref) })
	return ref
}

// left runs as a row loses the focus. A menu or a dialog of the row takes it at once; when nothing does, the user went away, and a row that goes later is no reason to bring the focus back.
func (f *focus) left() {
	last := f.last
	f.cx.AfterFunc(300*time.Millisecond, func() {
		if f.last == last && core.FocusedRef(f.cx) == nil {
			f.last = ""
		}
	})
}

// follow runs as the rows change.
func (f *focus) follow() {
	count := f.table.count()
	if f.last == "" {
		return
	}
	for i := range count {
		if f.table.key(i) == f.last {
			f.index = i
			return
		}
	}
	f.last = ""
	if count == 0 {
		return
	}
	next, tries, held := f.table.key(min(f.index, count-1)), 0, 0
	// The dialog that asked lets nothing behind it have the focus until its motion ends, which takes a second and more, and may take back what it let go.
	var move func()
	move = func() {
		if held++; core.FocusedRef(f.cx) == nil {
			held = 0
			// The list keeps the deleted row's cell, hidden, for another row, and until then the cell has the place of the one that comes next. It is refused the focus, so every cell with that place is asked.
			for ref, index := range f.cells {
				if core.Untracked(f.cx, func() bool { return f.table.key(index()) == next }) {
					ref.Focus()
				}
			}
		}
		if tries++; tries < 100 && held < 10 {
			f.cx.AfterFunc(50*time.Millisecond, move)
		}
	}
	f.cx.Run(func() { f.cx.AfterFunc(50*time.Millisecond, move) })
}

func (t table) list(cx *core.Scope, compact bool, f *focus) core.Node {
	row := func(cx *core.Scope, r core.ListRow) core.Node {
		index := r.Index
		content := t.wideRow
		if compact {
			content = t.stackedRow
		}
		v := core.View{TestIDFunc: func() string { return t.testID + "-" + t.key(index()) },
			Style:    core.Style{Color: core.ColorText, Direction: core.Row, AlignItems: core.AlignCenter, Gap: 16, MinHeight: core.Pt(40), Padding: core.Symmetric(8, Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine},
			Children: content(cx, index)}
		if t.open != nil {
			v.Ref = f.cell(cx, index)
			v.OnFocusIn = func() { f.last, f.index = t.key(index()), index() }
			v.OnFocusOut = f.left
			v.Role = core.RoleButton
			v.LabelFunc = func() string { return t.spoken(index(), compact) }
			v.OnPress = func(core.PressEvent) { t.open(index()) }
			v.Style.Active = &core.Style{Background: ui.Alpha(core.ColorText, 0.05)}
			v.Style.FocusVisible = &core.Style{OutlineWidth: 2, OutlineColor: core.ColorFocus, OutlineOffset: -2}
			if t.acts != nil {
				v.AccessibilityActionsFunc = func() []core.AccessibilityAction {
					var actions []core.AccessibilityAction
					for _, a := range t.acts(index()) {
						actions = append(actions, core.AccessibilityAction{Name: a.Label, Label: a.Label})
					}
					return actions
				}
				v.OnAccessibilityAction = func(name string) {
					for _, a := range core.Untracked(cx, func() []Act { return t.acts(index()) }) {
						if a.Label == name {
							a.Do()
							return
						}
					}
				}
			}
		}
		return v
	}
	refresh, refreshing := pull(cx)
	rows := core.List{Style: ui.FillRest, EstimatedSize: 40, Count: t.count, Key: func(i int) any { return t.key(i) },
		Empty: t.empty, OnLoadMore: t.onLoadMore, OnRefresh: refresh, Refreshing: refreshing, Row: row}
	if t.paged {
		down := core.NewSignal(cx, false)
		Steady(cx, down.Get)
		rows.OnScrollEnd = func(e core.ScrollEvent) { down.Set(e.Offset.Y > 0) }
	}
	return core.View{TestID: t.testID, Label: t.label, Style: ui.FillRest, Children: []core.Node{rows}}
}

func (c column) cell(cx *core.Scope, index func() int, style core.Style) core.Node {
	if c.draw != nil {
		return c.draw(cx, index)
	}
	if c.mono {
		style = style.Merge(core.Style{FontFamily: ui.Mono, FontSize: 12})
	}
	return core.Text{ContentFunc: func() string { return c.text(index()) }, MaxLines: c.lines, Style: style}
}

func (t table) wideRow(cx *core.Scope, index func() int) []core.Node {
	cells := make([]core.Node, len(t.columns))
	named := false
	for i, c := range t.columns {
		style := ui.TypeBody
		// The row's name is the first column's text; one before it without either holds a checkbox.
		if !named && (c.title != "" || c.text != nil) {
			named = true
			style = ui.TypeLabel
		} else {
			style = style.Merge(core.Style{Color: core.ColorTextMuted})
		}
		cells[i] = core.View{Style: c.box(), Children: []core.Node{c.cell(cx, index, style)}}
	}
	return cells
}

func (t table) stackedRow(cx *core.Scope, index func() int) []core.Node {
	muted := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
	// What has no room is cut where that says the most: shrunk alike, a record's type would be gone beside its long content, and a number without its end reads as another.
	kept := func(c column) core.Style {
		shrink := float32(100)
		switch {
		case c.end:
			shrink = 1
		case c.width == 0:
			shrink = 10000
		}
		return muted.Merge(core.Style{FlexShrink: core.Shrink(shrink)})
	}
	lines := []core.Node{t.columns[0].cell(cx, index, ui.TypeLabel)}
	var under, end []core.Node
	filled := func(i int) bool {
		return slices.ContainsFunc(t.columns[1:], func(c column) bool {
			return !c.wide && !c.trailing && (c.draw != nil || c.text(i) != "")
		})
	}
	for _, c := range t.columns[1:] {
		switch {
		case c.wide:
		case c.trailing:
			// A badge aligns itself to its line's start; the box puts it in the row's middle.
			end = append(end, core.Show{When: func() bool { return c.blank == nil || !c.blank(index()) }, Then: func(cx *core.Scope) core.Node {
				return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{c.cell(cx, index, muted)}}
			}})
		case c.draw != nil:
			under = append(under, c.draw(cx, index))
		default:
			// An empty text would still take the line's gap.
			under = append(under, core.Show{When: func() bool { return c.text(index()) != "" }, Then: func(cx *core.Scope) core.Node { return c.cell(cx, index, kept(c)) }})
		}
	}
	if len(under) > 0 {
		// A second line with nothing on it would keep the first off the row's middle.
		lines = append(lines, core.Show{When: func() bool { return filled(index()) }, Then: func(*core.Scope) core.Node {
			return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)}, under...)
		}})
	}
	out := []core.Node{core.VStack(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2}, lines...)}
	return append(out, end...)
}
