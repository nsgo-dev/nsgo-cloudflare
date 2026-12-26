package d1

import (
	"encoding/hex"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base/datatable"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// grid is rows of values under their columns, for a table's rows and a statement's alike. It fills what holds it.
type grid struct {
	columns []gridColumn
	rows    func() [][]Value
	// open receives a pressed row, or the selected one on Return.
	open func(row int)
	// sort and onSort, when set, let a column's title order the rows. sort's key is a column's place, as from columnKey.
	sort    func() datatable.Sort
	onSort  func(datatable.Sort)
	hasMore func() bool
	onMore  func()
	// empty is what stands in place of rows where there are none, NoRows when nil.
	empty  func() string
	label  string
	testID string
}

// gridColumn is a column's name, over its type and whether it is part of the primary key where those are known.
type gridColumn struct {
	name, typ string
	key       bool
}

// columnKey names a column by its place, since a statement may answer two of one name.
func columnKey(i int) string { return "c" + strconv.Itoa(i) }

// columnAt is the place columnKey made key of, -1 for no column.
func columnAt(key string) int {
	i, err := strconv.Atoi(strings.TrimPrefix(key, "c"))
	if key == "" || err != nil {
		return -1
	}
	return i
}

// lineLength is the longest text a cell draws, past what the widest column shows.
const lineLength = 300

// line is v on one line, as a cell shows it.
func line(cx *core.Scope, v Value) string {
	switch v.Kind {
	case Null:
		return "NULL"
	case Blob:
		return "BLOB " + kit.Bytes(cx, float64(max(v.Whole, len(v.Bytes))))
	}
	if v.Rounded {
		return "≈ " + v.Text
	}
	return oneLine(v.Text, lineLength)
}

// oneLine is s without its line breaks, cut to length characters.
func oneLine(s string, length int) string {
	s, cut := cutRunes(s, length)
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(s)
	if cut {
		s += "…"
	}
	return s
}

// cutRunes is the first length characters of s, and whether it had more.
func cutRunes(s string, length int) (string, bool) {
	if len(s) <= length {
		return s, false
	}
	n := 0
	for i := range s {
		if n == length {
			return s[:i], true
		}
		n++
	}
	return s, false
}

// valueStyle is how a cell of kind reads: what is no text stands apart from a text that spells the same.
func valueStyle(k Kind) core.Style {
	switch k {
	case Null:
		return core.Style{Color: ui.ColorFaint, FontStyle: core.FontStyleItalic}
	case Blob:
		return core.Style{Color: core.ColorTextMuted, FontStyle: core.FontStyleItalic}
	}
	return core.Style{Color: core.ColorText}
}

// Render implements core.Node.
func (g grid) Render(cx *core.Scope) core.Node {
	at := func(row, column int) Value {
		rows := g.rows()
		// A cell outlives, for a moment, the row that a shorter reload took away.
		if row < 0 || row >= len(rows) || column < 0 || column >= len(rows[row]) {
			return Value{}
		}
		return rows[row][column]
	}
	width := core.NewSignal(cx, core.Points(0))
	box, ref := new(core.Ref), &datatable.Ref{}
	// The columns share out the width there is, so the table waits until it is known.
	return core.View{Ref: box, Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Show{When: func() bool { return width.Get() > 0 }, Then: func(cx *core.Scope) core.Node { return g.table(cx, ref, at, width.GetUntracked()) }},
		returnKey{within: box, press: func() {
			if row := ref.Selection().Row; row >= 0 && row < len(g.rows()) {
				g.open(row)
			}
		}},
	}}
}

func (g grid) table(cx *core.Scope, ref *datatable.Ref, at func(row, column int) Value, width core.Points) core.Node {
	columns := core.Untracked(cx, func() []datatable.Column { return g.layout(cx, at, width) })
	header := core.Points(32)
	for _, c := range g.columns {
		if c.typ != "" || c.key {
			header = 44
		}
	}
	empty := g.empty
	if empty == nil {
		empty = func() string { return locales.NoRows(cx) }
	}
	numbers := func(column int) bool {
		return column >= 0 && column < len(columns) && columns[column].Align == datatable.AlignEndColumn
	}
	return datatable.DataTable{Ref: ref, TestID: g.testID, Label: g.label, Columns: func() []datatable.Column { return columns },
		RowCount: func() int { return len(g.rows()) },
		// The text is the value itself, which copying a row takes; the cell draws it on one line.
		Text:      func(row, column int) string { return at(row, column).String() },
		RowHeight: 30, HeaderHeight: header, FontFamily: ui.Mono, FontSize: 12, NoRowHeader: true, NoColumnSelect: true,
		HasMore: g.hasMore, OnLoadMore: g.onMore, Sort: g.sort, OnSortChange: g.onSort,
		StylesFunc: ui.Themed(cx, func() datatable.Styles { return gridStyles(cx) }),
		Style:      ui.FillRest.Merge(core.Style{Color: core.ColorText}),
		OnRowPress: func(p datatable.Press) { g.open(p.Row) },
		RenderCell: func(cx *core.Scope, cell func() datatable.Cell) core.Node {
			value := func() Value { c := cell(); return at(c.Row, c.Column) }
			return core.Text{MaxLines: 1, ContentFunc: func() string {
				if c := cell(); c.Row >= len(g.rows()) {
					return ""
				}
				return line(cx, value())
			}, Style: core.Style{FontFamily: ui.Mono, FontSize: 12, LineHeight: 18, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, StyleFunc: func() core.Style {
				s := valueStyle(value().Kind)
				if numbers(cell().Column) {
					s.TextAlign = core.TextAlignEnd
				}
				return s
			}}
		},
		RenderHeaderCell: func(cx *core.Scope, cell func() datatable.HeaderCell) core.Node {
			column := func() gridColumn {
				if i := cell().Column; i >= 0 && i < len(g.columns) {
					return g.columns[i]
				}
				return gridColumn{}
			}
			name := core.HStack(core.Style{Gap: 4},
				core.Show{When: func() bool { return column().key }, Then: func(*core.Scope) core.Node {
					return core.Icon{SVGFunc: lucide.KeyRound, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), Color: core.ColorTextMuted, FlexShrink: core.NoShrink}}
				}},
				core.Text{MaxLines: 1, ContentFunc: func() string { return column().name }, Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium, Color: core.ColorText, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})})
			align := func() core.Style {
				if numbers(cell().Column) {
					return core.Style{AlignItems: core.AlignEnd}
				}
				return core.Style{AlignItems: core.AlignStart}
			}
			return core.View{Style: core.Style{MinWidth: core.Pt(0)}, StyleFunc: align, Children: []core.Node{name,
				core.Show{When: func() bool { return column().typ != "" }, Then: func(*core.Scope) core.Node {
					return core.Text{MaxLines: 1, ContentFunc: func() string { return column().typ }, Style: core.Style{FontFamily: ui.Mono, FontSize: 10, LineHeight: 14, Color: core.ColorTextMuted}}
				}}}}
		},
		CellTooltip: func(row, column int) string {
			v := at(row, column)
			if v.Kind != Text || column >= len(columns) || textWidth(v.Text) < columns[column].Width-cellPadding {
				return ""
			}
			s, cut := cutRunes(v.Text, 400)
			if cut {
				s += "…"
			}
			return s
		},
		Empty: core.VStack(core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, core.Text{ContentFunc: empty, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "no-rows"}),
	}
}

// returnKey opens the selected row while the table has the keyboard. It is a node of its own so that the key belongs to the table's page.
type returnKey struct {
	within *core.Ref
	press  func()
}

// Render implements core.Node.
func (r returnKey) Render(cx *core.Scope) core.Node {
	cx.OnKeyWith("enter", core.KeyOptions{When: core.KeyNotEditing, FocusWithin: r.within}, r.press)
	return core.View{Style: core.Style{Width: core.Pt(0), Height: core.Pt(0), Position: core.Absolute}}
}

// cellPadding is the room at a cell's sides, both together.
const cellPadding core.Points = 24

// textWidth is about how wide s is in a cell's font, by its first characters.
func textWidth(s string) core.Points {
	n := 0
	for i, r := range s {
		if i >= lineLength {
			break
		}
		n++
		// The scripts of East Asia are set two columns wide.
		if r >= 0x1100 {
			n++
		}
	}
	return core.Points(n) * 7.3
}

// layout gives each column the room its name and first rows take, within bounds, and a share of what is left of total.
func (g grid) layout(cx *core.Scope, at func(row, column int) Value, total core.Points) []datatable.Column {
	columns := make([]datatable.Column, len(g.columns))
	rows, used := min(len(g.rows()), 50), core.Points(0)
	for i, c := range g.columns {
		title := textWidth(c.name)
		if c.key {
			title += 16
		}
		// A type is set smaller than a name.
		title = max(title, textWidth(c.typ)*0.85) + cellPadding
		if g.onSort != nil {
			title += 30
		}
		width, numbers := title, rows > 0
		for row := range rows {
			v := at(row, i)
			width = max(width, textWidth(line(cx, v))+cellPadding)
			numbers = numbers && (v.Kind == Integer || v.Kind == Real || v.Kind == Null)
		}
		columns[i] = datatable.Column{Key: columnKey(i), Title: c.name, Width: min(max(width, 72), 300), FitPadding: cellPadding, Sortable: g.onSort != nil}
		if numbers {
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

// gridStyles is the look of a grid's parts, which base leaves to the app, in the colours of the kit's tables.
func gridStyles(cx *core.Scope) datatable.Styles {
	colors := ui.ColorsOf(cx).Now()
	chevron := core.Style{Color: colors.Faint, Selected: &core.Style{Color: colors.Text}}
	return datatable.Styles{
		Header:             core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: colors.Line},
		HeaderCell:         core.Style{Padding: core.Symmetric(0, kit.Gutter)},
		HeaderContent:      core.Style{Gap: 4},
		HeaderCellDragging: core.Style{Opacity: core.Alpha(0.5)},
		SortIndicator:      core.Style{CornerRadius: 4, Hover: &core.Style{Background: colors.Hover}},
		SortAscending:      chevron,
		SortDescending:     chevron,
		ResizeHandle:       core.Style{Background: colors.Line},
		MoveIndicator:      core.Style{Background: colors.Accent},
		Row:                core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: colors.Line},
		RowHover:           core.Style{Background: colors.Hover},
		RowSelected:        core.Style{Background: colors.Selection},
		RowActive:          core.Style{Background: colors.Hover},
		Cell:               core.Style{Padding: core.Symmetric(0, kit.Gutter)},
		CellTooltip:        core.Style{Background: colors.Raised, Color: colors.Text, BorderWidth: 1, BorderColor: colors.Border, CornerRadius: 6, Padding: core.Symmetric(6, 10), MaxWidth: core.Pt(420), FontSize: 12, LineHeight: 16},
	}
}

// longText is the longest text a dialog shows or edits, in bytes: far past what anyone reads there, and short of what stalls a text field.
const longText = 64 << 10

// blobPreview is how many bytes of a blob a dialog shows.
const blobPreview = 256

// valueView is one value of a row in a dialog, whole: its column over it, and buttons that take it elsewhere.
type valueView struct {
	column gridColumn
	value  Value
	// note says why it cannot be edited, where others can.
	note string
	// more is a button before the others, if any.
	more core.Node
}

// Render implements core.Node.
func (w valueView) Render(cx *core.Scope) core.Node {
	v := w.value
	text, note := v.Text, w.note
	var actions []core.Node
	if w.more != nil {
		actions = append(actions, w.more)
	}
	switch v.Kind {
	case Null:
		text = "NULL"
	case Blob:
		if note == "" {
			note = locales.Bytes(cx, kit.Bytes(cx, float64(len(v.Bytes))))
		}
		text = spaced(v.Bytes[:min(len(v.Bytes), blobPreview)])
		if len(v.Bytes) > blobPreview {
			text += " …"
		}
		actions = append(actions, ui.IconButton{Icon: lucide.Download, Label: locales.SaveFile(cx), TestID: "save-blob", OnPress: func() {
			cx.SaveFile(core.SaveOptions{Name: kit.FileName(w.column.name, "value"), MIME: "application/octet-stream", Data: v.Bytes}, func(_ bool, _ string, err error) { kit.Fail(cx, err) })
		}})
	case Text:
		if len(text) > longText {
			end := longText
			for !utf8.RuneStart(text[end]) {
				end--
			}
			text = text[:end] + "…"
		}
		actions = append(actions, kit.CopyButton(cx, w.column.name, func() string { return v.Text }))
	default:
		if v.Rounded {
			note = locales.Rounded(cx)
		}
		actions = append(actions, kit.CopyButton(cx, w.column.name, func() string { return v.Text }))
	}
	head := append([]core.Node{columnLabel(w.column, note), core.Spacer()}, actions...)
	return core.VStack(core.Style{},
		core.HStack(core.Style{Gap: 4, MinHeight: core.Pt(28)}, head...),
		core.Text{Content: text, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(valueStyle(v.Kind)), TestID: "value-" + w.column.name})
}

// spaced writes b in hexadecimal, four bytes at a time.
func spaced(b []byte) string {
	var words []string
	for len(b) > 0 {
		n := min(len(b), 4)
		words = append(words, hex.EncodeToString(b[:n]))
		b = b[n:]
	}
	return strings.Join(words, " ")
}

// columnLabel is a column's name with its type and what else is known of it.
func columnLabel(c gridColumn, note string) core.Node {
	parts := []core.Node{}
	if c.key {
		parts = append(parts, core.Icon{SVGFunc: lucide.KeyRound, Style: core.Style{Width: core.Pt(12), Height: core.Pt(12), Color: core.ColorTextMuted, FlexShrink: core.NoShrink}})
	}
	parts = append(parts, core.Text{Content: c.name, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FontWeight: ui.Medium, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})})
	if c.typ != "" {
		parts = append(parts, core.Text{Content: c.typ, MaxLines: 1, Style: core.Style{FontFamily: ui.Mono, FontSize: 10, LineHeight: 14, Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}})
	}
	if note != "" {
		parts = append(parts, core.Text{Content: note, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink})})
	}
	return core.HStack(core.Style{Gap: 6, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, parts...)
}

// scrolled holds a dialog's rows, which scroll past the window's height: a table may have a hundred columns.
func scrolled(cx *core.Scope, children ...core.Node) core.Node {
	return core.Scroll{TestID: "values", StyleFunc: func() core.Style {
		return core.Style{MaxHeight: core.Pt(max(160, cx.Env().Window().Height-180)), FlexShrink: core.Shrink(1)}
	}, Children: []core.Node{core.VStack(core.Style{Gap: 14}, children...)}}
}
