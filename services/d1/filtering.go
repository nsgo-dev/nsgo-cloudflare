package d1

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// filtering are the conditions that choose a table's rows, and the dialog that asks for one.
type filtering struct {
	cx *core.Scope
	// where never holds two conditions that are the same.
	where *core.Signal[[]Condition]
	open  *core.Signal[bool]
	// asked is what the dialog begins with, and at its place among where, -1 for a new one.
	asked *core.Signal[Condition]
	at    int
}

func newFiltering(cx *core.Scope) *filtering {
	return &filtering{cx: cx, where: core.NewSignalFunc[[]Condition](cx, nil, func(a, b []Condition) bool { return false }), open: core.NewSignal(cx, false),
		asked: core.NewSignalFunc(cx, Condition{}, func(Condition, Condition) bool { return false }), at: -1}
}

// takesValue reports whether o compares with a value.
func (o Op) takesValue() bool { return o != OpNull && o != OpNotNull }

// id tells the conditions of a table apart.
func (c Condition) id() string {
	id := string(c.Op) + QuoteIdent(c.Column)
	if c.Op.takesValue() {
		id += keyText([]Value{c.Value})
	}
	return id
}

// opName says o between a column and a value.
func opName(cx *core.Scope, o Op) string {
	switch o {
	case OpEqual:
		return locales.OpEqual(cx)
	case OpNot:
		return locales.OpNot(cx)
	case OpContains:
		return locales.OpContains(cx)
	case OpStarts:
		return locales.OpStarts(cx)
	case OpLess:
		return locales.OpLess(cx)
	case OpAtMost:
		return locales.OpAtMost(cx)
	case OpMore:
		return locales.OpMore(cx)
	case OpAtLeast:
		return locales.OpAtLeast(cx)
	case OpNull:
		return locales.OpNull(cx)
	}
	return locales.OpNotNull(cx)
}

// text is c as its chip says it.
func (c Condition) text(cx *core.Scope) string {
	s := c.Column + " " + opName(cx, c.Op)
	if !c.Op.takesValue() {
		return s
	}
	if c.Value.Text == "" {
		return s + " ''"
	}
	return s + " " + oneLine(c.Value.Text, 60)
}

// set puts c in the place at, or after the others with -1.
func (f *filtering) set(at int, c Condition) {
	where := slices.Clone(f.where.GetUntracked())
	if at >= 0 && at < len(where) {
		where[at] = c
	} else {
		where, at = append(where, c), len(where)
	}
	id, i := c.id(), 0
	f.where.Set(slices.DeleteFunc(where, func(o Condition) bool { i++; return i-1 != at && o.id() == id }))
}

func (f *filtering) remove(id string) {
	f.where.Set(slices.DeleteFunc(slices.Clone(f.where.GetUntracked()), func(c Condition) bool { return c.id() == id }))
}

// ask opens the dialog on the condition in place at, or on c for a new one with -1.
func (f *filtering) ask(at int, c Condition) {
	f.at = at
	f.asked.Set(c)
	f.open.Set(true)
}

// chips are the conditions that hold, each of which opens to be changed.
func (f *filtering) chips(cx *core.Scope) core.Node {
	chip := func(cx *core.Scope, item func() Condition, at func() int) core.Node {
		text := func() string { return item().text(cx) }
		return core.HStack(core.Style{Gap: 2, MaxWidth: core.Pct(100), Padding: core.Edges{Left: 8, Right: 2}, MinHeight: core.Pt(26), Background: ui.ColorField, CornerRadius: ui.RadiusSmall, BorderWidth: 1, BorderColor: ui.ColorLine},
			base.Button{LabelFunc: text, OnPress: func(core.PressEvent) { f.ask(core.Untracked(cx, at), core.Untracked(cx, item)) }, HitSlop: core.Edges{Top: 6, Bottom: 6, Left: 8}, TestID: "filter-chip",
				Style:    core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), CornerRadius: 3, FocusVisible: ui.FocusRing(2)},
				Children: []core.Node{core.Text{ContentFunc: text, MaxLines: 1, Style: ui.TypeBody}}},
			ui.IconButton{Icon: lucide.X, Size: 22, LabelFunc: func() string { return locales.RemoveFilter(cx, text()) }, OnPress: func() { f.remove(core.Untracked(cx, item).id()) }})
	}
	return core.Show{When: func() bool { return len(f.where.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.HStack(core.Style{Gap: 6, RowGap: 6, Wrap: core.Wrap, Padding: core.Edges{Top: 10, Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}, FlexShrink: core.NoShrink}, core.Each(f.where.Get, Condition.id, chip))
	}}
}

// dialog asks for a condition on a row of the table that table returns.
func (f *filtering) dialog(cx *core.Scope, table func() Table) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		asked := f.asked.Get()
		t := core.Untracked(cx, table)
		if len(t.Columns) == 0 {
			return nil
		}
		return f.form(cx, t, asked)
	})
}

func (f *filtering) form(cx *core.Scope, t Table, asked Condition) core.Node {
	was := asked.Value
	column, op, text := core.NewSignal(cx, asked.Column), core.NewSignal(cx, asked.Op), core.NewSignal(cx, kit.Lines(was.Text))
	columns := make([]ui.Option[string], len(t.Columns))
	for i, c := range t.Columns {
		columns[i] = ui.Option[string]{Value: c.Name, Label: c.Name}
	}
	ops := make([]ui.Option[Op], len(Ops))
	for i, o := range Ops {
		ops[i] = ui.Option[Op]{Value: o, Label: opName(cx, o)}
	}
	at := f.at
	full := core.Style{Width: core.Pct(100)}
	var set Condition
	return kit.Form{Open: f.open, Title: locales.FilterRows(cx), Action: locales.FilterRows(cx), TestID: "filter-form", Reads: true,
		// An empty text is a value to be equal to, and in every text there is.
		Valid: func() bool { o := op.Get(); return text.Get() != "" || !o.takesValue() || o == OpEqual || o == OpNot },
		Submit: func() func(ctx context.Context) error {
			set = Condition{Column: column.GetUntracked(), Op: op.GetUntracked()}
			switch typed := text.GetUntracked(); {
			case !set.Op.takesValue():
			case set.Op == OpContains || set.Op == OpStarts:
				set.Value = Value{Kind: Text, Text: kit.Breaks(was.Text, typed)}
			case set.Column == asked.Column && typed == kit.Lines(was.Text) && !was.IsNull():
				set.Value = was
			default:
				c := t.Columns[slices.IndexFunc(t.Columns, func(c Column) bool { return c.Name == set.Column })]
				// Where nothing converts a text, digits stand for the number.
				set.Value = t.Parse(c, Value{Kind: Integer}, kit.Breaks(was.Text, typed))
			}
			return func(context.Context) error { return nil }
		},
		Done: func() { f.set(at, set) },
		Fields: []core.Node{
			kit.Field{Label: locales.Column(cx), Control: ui.Select[string]{Options: columns, Value: column.Get, OnChange: column.Set, Label: locales.Column(cx), Searchable: len(columns) > 12, SearchPlaceholder: locales.Column(cx), Style: full, TestID: "filter-column"}},
			kit.Field{Label: locales.Comparison(cx), Control: ui.Select[Op]{Options: ops, Value: op.Get, OnChange: op.Set, Label: locales.Comparison(cx), Style: full, TestID: "filter-op"}},
			core.Show{When: func() bool { return op.Get().takesValue() }, Then: func(cx *core.Scope) core.Node {
				return kit.TextField(locales.Value(cx), text, ui.Input{AutoFocus: true, Multiline: strings.ContainsAny(was.Text, "\n\r"), Style: core.Style{FontFamily: ui.Mono, FontSize: 12}, TestID: "filter-value"})
			}},
		}}
}

// byValue is the button beside a value of a row that leaves only the rows with the same one.
func (p *tablePage) byValue(cx *core.Scope, column string, v Value, disabled func() bool) core.Node {
	if v.Kind == Blob || v.Whole > 0 || len(v.Text) > longText {
		return nil
	}
	return ui.IconButton{Icon: lucide.ListFilter, Label: locales.FilterBy(cx, column), Disabled: disabled, TestID: "filter-by-" + column, OnPress: func() {
		p.open.Set(false)
		c := Condition{Column: column, Op: OpEqual, Value: v}
		if v.IsNull() {
			c = Condition{Column: column, Op: OpNull}
		}
		p.filter.set(-1, c)
	}}
}
