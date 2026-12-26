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
	// Trailing keeps the column at the row's end when the row stacks, as for a status; the others go under the first one, on one line.
	Trailing bool
	// Wide leaves the column out when the row stacks.
	Wide bool
}

// Table is rows of a resource under their columns' titles, built as they scroll into view. It fills what holds it, and stacks each row's columns where it is narrow.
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
	Label      string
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
	t.Rows = core.NewMemoFunc(cx, t.Rows, nil).Get
	width := core.NewSignal(cx, core.Points(0))
	compact := core.NewMemo(cx, func() bool {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < CompactWidth
	})
	f := &focus[T]{cx: cx, table: t, cells: map[*core.Ref]func() T{}}
	cx.Effect(f.follow)
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Show{When: func() bool { return !compact.Get() }, Then: func(*core.Scope) core.Node { return t.header() }},
		core.Dynamic(func(cx *core.Scope) core.Node { return t.list(compact.Get(), f) }),
	}}
}

func (c Column[T]) box() core.Style {
	s := core.Style{MinWidth: core.Pt(0), JustifyContent: core.JustifyCenter}
	if c.Width > 0 {
		s.Width, s.FlexShrink = core.Pt(c.Width), core.NoShrink
	} else {
		s.FlexGrow, s.FlexShrink, s.FlexBasis = max(c.Flex, 1), core.Shrink(1), core.Pt(0)
		if c.Flex > 0 {
			s.FlexGrow = c.Flex
		}
	}
	if c.End {
		s.AlignItems = core.AlignEnd
	}
	return s
}

func (t Table[T]) header() core.Node {
	cells := make([]core.Node, len(t.Columns))
	for i, c := range t.Columns {
		cells[i] = core.View{Style: c.box(), Children: []core.Node{
			core.Text{Content: c.Title, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
		}}
	}
	return core.HStack(core.Style{Gap: 16, Padding: core.Symmetric(8, Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, cells...)
}

// spoken is what assistive technology reads for a row, which hears nothing of its cells: what they show, after their columns' titles where those show too.
func (t Table[T]) spoken(item T, compact bool) string {
	var b strings.Builder
	wrote := false
	add := func(s string) {
		if wrote {
			b.WriteString(", ")
		}
		b.WriteString(s)
		wrote = true
	}
	if t.Name != nil {
		add(t.Name(item))
	}
	named := false
	for _, c := range t.Columns {
		text := ""
		if c.Text != nil {
			text = c.Text(item)
		}
		switch {
		case !named && (c.Title != "" || c.Text != nil):
			// The first column names the row unless Name does; one before it without a title holds a checkbox.
			named = true
			if t.Name == nil {
				add(text)
			}
		case text == "" || compact && c.Wide:
		case compact:
			add(text)
		default:
			if strings.TrimSpace(c.Title) == "" {
				add(strings.TrimSpace(text))
			} else if strings.TrimSpace(text) == "" {
				add(strings.TrimSpace(c.Title))
			} else {
				if wrote {
					b.WriteString(", ")
				}
				b.WriteString(strings.TrimLeft(c.Title, " \t\n\r"))
				b.WriteByte(' ')
				b.WriteString(strings.TrimRight(text, " \t\n\r"))
				wrote = true
			}
		}
	}
	return b.String()
}

// focus keeps the keyboard's place in a table: when the row that had it goes, as one just deleted, the one that takes its place has it next. Without that the user would start over from the window's first control.
type focus[T any] struct {
	cx    *core.Scope
	table Table[T]
	cells map[*core.Ref]func() T
	// last is the row that had the focus, or whose menu or dialog has it now, and index where it stands.
	last  string
	index int
}

// cell registers a row, for as long as cx.
func (f *focus[T]) cell(cx *core.Scope, item func() T) *core.Ref {
	ref := new(core.Ref)
	f.cells[ref] = item
	cx.Cleanup(func() { delete(f.cells, ref) })
	return ref
}

// left runs as a row loses the focus. A menu or a dialog of the row takes it at once; when nothing does, the user went away, and a row that goes later is no reason to bring the focus back.
func (f *focus[T]) left() {
	last := f.last
	f.cx.AfterFunc(300*time.Millisecond, func() {
		if f.last == last && core.FocusedRef(f.cx) == nil {
			f.last = ""
		}
	})
}

// follow runs as the rows change.
func (f *focus[T]) follow() {
	rows := f.table.Rows()
	if f.last == "" {
		return
	}
	if i := slices.IndexFunc(rows, func(row T) bool { return f.table.Key(row) == f.last }); i >= 0 {
		f.index = i
		return
	}
	f.last = ""
	if len(rows) == 0 {
		return
	}
	next, tries, held := f.table.Key(rows[min(f.index, len(rows)-1)]), 0, 0
	// The dialog that asked lets nothing behind it have the focus until its motion ends, which takes a second and more, and may take back what it let go.
	var move func()
	move = func() {
		if held++; core.FocusedRef(f.cx) == nil {
			held = 0
			// The list keeps the deleted row's cell, hidden, for another row, and until then the cell has the place of the one that comes next. It is refused the focus, so every cell with that place is asked.
			for ref, item := range f.cells {
				if core.Untracked(f.cx, func() bool { return f.table.Key(item()) == next }) {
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

func (t Table[T]) list(compact bool, f *focus[T]) core.Node {
	row := func(cx *core.Scope, r core.ListRow) core.Node {
		// The list may ask for a row that a shorter reload just took away, before it drops the cell.
		item := func() T {
			rows := t.Rows()
			if i := r.Index(); i < len(rows) {
				return rows[i]
			}
			var zero T
			return zero
		}
		content := t.wideRow
		if compact {
			content = t.stackedRow
		}
		v := core.View{TestIDFunc: func() string { return t.TestID + "-" + t.Key(item()) },
			Style:    core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 16, FlexGrow: 1, MinHeight: core.Pt(40), Padding: core.Symmetric(8, Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine},
			Children: content(cx, item)}
		if t.OnOpen != nil {
			v.Ref = f.cell(cx, item)
			v.OnFocusIn = func() { f.last, f.index = t.Key(item()), r.Index() }
			v.OnFocusOut = f.left
			v.Role = core.RoleButton
			v.LabelFunc = func() string { return t.spoken(item(), compact) }
			v.OnPress = func(core.PressEvent) { t.OnOpen(item()) }
			v.Style.Active = &core.Style{Background: ui.Alpha(core.ColorText, 0.05)}
			v.Style.FocusVisible = &core.Style{OutlineWidth: 2, OutlineColor: core.ColorFocus, OutlineOffset: -2}
			if t.Acts != nil {
				v.AccessibilityActionsFunc = func() []core.AccessibilityAction {
					var actions []core.AccessibilityAction
					for _, a := range t.Acts(item()) {
						actions = append(actions, core.AccessibilityAction{Name: a.Label, Label: a.Label})
					}
					return actions
				}
				v.OnAccessibilityAction = func(name string) {
					for _, a := range core.Untracked(cx, func() []Act { return t.Acts(item()) }) {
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
	return ui.List{TestID: t.TestID, Label: t.Label, Style: ui.FillRest, ListStyle: core.Style{Padding: core.All(core.Zero)},
		RowStyle:      core.Style{Padding: core.All(core.Zero), CornerRadius: core.Zero},
		EstimatedSize: 40, Count: func() int { return len(t.Rows()) }, Key: func(i int) any { return t.Key(t.Rows()[i]) },
		Empty: t.Empty, OnLoadMore: t.OnLoadMore, Row: row}
}

func (c Column[T]) cell(cx *core.Scope, item func() T, style core.Style) core.Node {
	if c.Cell != nil {
		return c.Cell(cx, item)
	}
	if c.Mono {
		style = style.Merge(core.Style{FontFamily: ui.Mono, FontSize: 12})
	}
	return core.Text{ContentFunc: func() string { return c.Text(item()) }, MaxLines: 1, Style: style}
}

func (t Table[T]) wideRow(cx *core.Scope, item func() T) []core.Node {
	cells := make([]core.Node, len(t.Columns))
	for i, c := range t.Columns {
		style := ui.TypeBody
		if i == 0 {
			style = ui.TypeLabel
		} else {
			style = style.Merge(core.Style{Color: core.ColorTextMuted})
		}
		cells[i] = core.View{Style: c.box(), Children: []core.Node{c.cell(cx, item, style)}}
	}
	return cells
}

func (t Table[T]) stackedRow(cx *core.Scope, item func() T) []core.Node {
	muted := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
	// What has no room is cut where that says the most: shrunk alike, a record's type would be gone beside its long content, and a number without its end reads as another.
	kept := func(c Column[T]) core.Style {
		shrink := float32(100)
		switch {
		case c.End:
			shrink = 1
		case c.Width == 0:
			shrink = 10000
		}
		return muted.Merge(core.Style{FlexShrink: core.Shrink(shrink)})
	}
	lines := []core.Node{t.Columns[0].cell(cx, item, ui.TypeLabel)}
	var under, end []core.Node
	filled := func(row T) bool {
		return slices.ContainsFunc(t.Columns[1:], func(c Column[T]) bool {
			return !c.Wide && !c.Trailing && (c.Cell != nil || c.Text(row) != "")
		})
	}
	for _, c := range t.Columns[1:] {
		switch {
		case c.Wide:
		case c.Trailing:
			// A badge aligns itself to its line's start; the box puts it in the row's middle.
			end = append(end, core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{c.cell(cx, item, muted)}})
		case c.Cell != nil:
			under = append(under, c.Cell(cx, item))
		default:
			// An empty text would still take the line's gap.
			under = append(under, core.Show{When: func() bool { return c.Text(item()) != "" }, Then: func(cx *core.Scope) core.Node { return c.cell(cx, item, kept(c)) }})
		}
	}
	if len(under) > 0 {
		// A second line with nothing on it would keep the first off the row's middle.
		lines = append(lines, core.Show{When: func() bool { return filled(item()) }, Then: func(*core.Scope) core.Node {
			return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)}, under...)
		}})
	}
	out := []core.Node{core.VStack(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2}, lines...)}
	return append(out, end...)
}
