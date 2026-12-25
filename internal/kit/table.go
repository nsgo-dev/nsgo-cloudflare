package kit

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// CompactWidth is the table width below which a row stacks its columns, as on a phone.
const CompactWidth core.Points = 560

// Column is a column of a Table.
type Column[T any] struct {
	Title string
	// Text gives the cell's text; Cell draws it instead when set. row follows the cell as the list scrolls it to another item, so read it inside ContentFunc and the like.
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
	// Name is what assistive technology calls a row, its first column's text when nil.
	Name func(T) string
	// Empty shows while there are no rows, as when a filter matches none.
	Empty core.Node
	// OnLoadMore runs as the end of the rows comes near, once per number of rows: rows that failed to come, or were dropped, are not asked for again until the number changes, not even by a refresh that brings the same ones. Offer to try again, as Trouble does.
	OnLoadMore func()
	Label      string
	// TestID names the table; its rows are TestID, "-" and their keys.
	TestID string
}

// Render implements core.Node.
func (t Table[T]) Render(cx *core.Scope) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	compact := core.NewMemo(cx, func() bool {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < CompactWidth
	})
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Show{When: func() bool { return !compact.Get() }, Then: func(*core.Scope) core.Node { return t.header() }},
		core.Dynamic(func(cx *core.Scope) core.Node { return t.list(compact.Get()) }),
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
	var cells []core.Node
	for _, c := range t.Columns {
		cells = append(cells, core.View{Style: c.box(), Children: []core.Node{
			core.Text{Content: c.Title, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
		}})
	}
	return core.HStack(core.Style{Gap: 16, Padding: core.Symmetric(8, Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, cells...)
}

func (t Table[T]) list(compact bool) core.Node {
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
			v.Role = core.RoleButton
			v.LabelFunc = func() string {
				if t.Name != nil {
					return t.Name(item())
				}
				if t.Columns[0].Text != nil {
					return t.Columns[0].Text(item())
				}
				return ""
			}
			v.OnPress = func(core.PressEvent) { t.OnOpen(item()) }
			v.Style.Active = &core.Style{Background: ui.Alpha(core.ColorText, 0.05)}
			v.Style.FocusVisible = &core.Style{OutlineWidth: 2, OutlineColor: core.ColorFocus, OutlineOffset: -2}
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
	var cells []core.Node
	for i, c := range t.Columns {
		style := ui.TypeBody
		if i == 0 {
			style = ui.TypeLabel
		} else {
			style = style.Merge(core.Style{Color: core.ColorTextMuted})
		}
		cells = append(cells, core.View{Style: c.box(), Children: []core.Node{c.cell(cx, item, style)}})
	}
	return cells
}

func (t Table[T]) stackedRow(cx *core.Scope, item func() T) []core.Node {
	muted := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
	lines := []core.Node{t.Columns[0].cell(cx, item, ui.TypeLabel)}
	var under, end []core.Node
	filled := func(row T) bool {
		return slices.ContainsFunc(t.Columns[1:], func(c Column[T]) bool {
			return !c.Wide && !c.Trailing && (c.Cell != nil || c.Text(row) != "")
		})
	}
	// The columns that share the width give way to those of a fixed one, whose text is short: shrinking alike would leave nothing of it beside a long one.
	yields := slices.ContainsFunc(t.Columns[1:], func(c Column[T]) bool { return !c.Wide && !c.Trailing && c.Width == 0 })
	for _, c := range t.Columns[1:] {
		switch {
		case c.Wide:
		case c.Trailing:
			// A badge aligns itself to its line's start; the box puts it in the row's middle.
			end = append(end, core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{c.cell(cx, item, muted)}})
		case yields && c.Width > 0 && c.Cell == nil:
			under = append(under, c.cell(cx, item, muted.Merge(core.Style{FlexShrink: core.NoShrink, MaxWidth: core.Pt(c.Width)})))
		default:
			under = append(under, c.cell(cx, item, muted))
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
