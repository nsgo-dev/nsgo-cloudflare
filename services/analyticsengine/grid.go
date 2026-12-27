package analyticsengine

import (
	"math"
	"strconv"

	"github.com/nsgo-dev/nsgo/base/datatable"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/analyticsengine/locales"
)

// grid is a result's rows under their columns, as many as there are. It fills what holds it.
type grid struct {
	Result
	// open receives a pressed row, or the selected one on Return.
	open func(row int)
}

// cellPadding is the room at a cell's sides, both together.
const cellPadding core.Points = 24

// slack is what a column gets over the estimate of its text, which would lose its end for a fraction of a point.
const slack core.Points = 4

// Render implements core.Node.
func (g grid) Render(cx *core.Scope) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	box, ref := new(core.Ref), &datatable.Ref{}
	// The columns share out the width there is, so the table waits until it is known.
	return core.View{Ref: box, Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Show{When: func() bool { return width.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
			cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyNotEditing, FocusWithin: box}, func() {
				if row := ref.Selection().Row; row >= 0 && row < len(g.Rows) {
					g.open(row)
				}
			})
			return g.table(cx, ref, width.GetUntracked())
		}},
	}}
}

func (g grid) table(cx *core.Scope, ref *datatable.Ref, width core.Points) core.Node {
	columns := g.layout(width)
	at := func(row, column int) any {
		if row < 0 || row >= len(g.Rows) || column < 0 || column >= len(g.Columns) {
			return ""
		}
		return g.Rows[row][column]
	}
	return datatable.DataTable{Ref: ref, TestID: "result-grid", Label: locales.Result(cx), Columns: func() []datatable.Column { return columns },
		RowCount: func() int { return len(g.Rows) }, Text: func(row, column int) string { return Text(at(row, column)) },
		RowHeight: 30, HeaderHeight: 32, FontFamily: ui.Mono, FontSize: 12, NoRowHeader: true, NoColumnSelect: true,
		StylesFunc: ui.Themed(cx, func() datatable.Styles { return gridStyles(cx) }), Style: ui.FillRest.Merge(core.Style{Color: core.ColorText}),
		OnRowPress: func(p datatable.Press) { g.open(p.Row) },
		RenderCell: func(cx *core.Scope, cell func() datatable.Cell) core.Node {
			value := func() any { c := cell(); return at(c.Row, c.Column) }
			return core.Text{MaxLines: 1, ContentFunc: func() string { return line(value()) }, Style: core.Style{FontFamily: ui.Mono, FontSize: 12, LineHeight: 18, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
				s := core.Style{Color: core.ColorText}
				if value() == nil {
					// NULL stands apart from a text that spells the same.
					s = core.Style{Color: ui.ColorFaint, FontStyle: core.FontStyleItalic}
				}
				if c := cell().Column; c >= 0 && c < len(columns) && columns[c].Align == datatable.AlignEndColumn {
					s.TextAlign = core.TextAlignEnd
				}
				return s
			}}
		},
		Empty: core.VStack(core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, core.Text{Content: locales.NoRows(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "no-rows"}),
	}
}

// line is a cell on one line, no longer than the widest column shows.
func line(cell any) string {
	if cell == nil {
		return "NULL"
	}
	return oneLine(Text(cell), 300)
}

// layout gives each column the room its name and first rows take, within bounds, and a share of what is left of total.
func (g grid) layout(total core.Points) []datatable.Column {
	columns, used := make([]datatable.Column, len(g.Columns)), core.Points(0)
	for i, column := range g.Columns {
		width := textWidth(column.Name)
		for _, row := range g.Rows[:min(len(g.Rows), 50)] {
			width = max(width, textWidth(line(row[i])))
		}
		// A query may answer two columns of one name.
		columns[i] = datatable.Column{Key: strconv.Itoa(i), Title: column.Name, Width: min(max(width+cellPadding+slack, 72), 300), FitPadding: cellPadding}
		if column.Numeric() {
			columns[i].Align = datatable.AlignEndColumn
		}
		used += columns[i].Width
	}
	if used < total {
		// A little room looks better in the columns than after them; a lone number does not in the middle of a window.
		by := min(total/used, 1.6)
		for i := range columns {
			columns[i].Width = core.Points(math.Floor(float64(columns[i].Width * by)))
		}
	}
	return columns
}

// textWidth is about how wide s is in a cell's font.
func textWidth(s string) core.Points {
	n := 0
	for _, r := range s {
		n++
		// The scripts of East Asia are set two columns wide.
		if r >= 0x1100 {
			n++
		}
	}
	return core.Points(n) * 7.3
}

// gridStyles is the look of a grid's parts, which base leaves to the app, in the colours of the kit's tables.
func gridStyles(cx *core.Scope) datatable.Styles {
	colors := ui.ColorsOf(cx).Now()
	return datatable.Styles{
		Header:       core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: colors.Line},
		HeaderCell:   core.Style{Padding: core.Symmetric(0, kit.Gutter)},
		ResizeHandle: core.Style{Background: colors.Line},
		Row:          core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: colors.Line},
		RowHover:     core.Style{Background: colors.Hover},
		RowSelected:  core.Style{Background: colors.Selection},
		RowActive:    core.Style{Background: colors.Hover},
		Cell:         core.Style{Padding: core.Symmetric(0, kit.Gutter)},
	}
}
