package d1

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/datatable"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// pageSize is how many rows the browser reads at a time.
const pageSize = 100

// tableRows are the rows read so far of a table, whose columns are read with the first ones.
type tableRows struct {
	table Table
	rows  []Row
	// more reports that there are others after them.
	more bool
}

// tablePage is the page of one table's rows.
type tablePage struct {
	*databasePage
	cx     *core.Scope
	name   string
	sort   *core.Signal[datatable.Sort]
	filter *filtering
	rows   *core.Resource[tableRows]
	next   *kit.Task
	read   *kit.Task
	ask    *kit.Confirm
	open   *core.Signal[bool]
	shown  *core.Signal[Row]
	// adding is whether the dialog for another row shows, of the table blank. renaming is the same for the table's name.
	adding, renaming *core.Signal[bool]
	blank            *core.Signal[Table]
	// at is the place of shown among the rows.
	at int
}

func (d *databasePage) tablePage(cx *core.Scope, table Table) base.NavPage {
	p := &tablePage{databasePage: d, cx: cx, name: table.Name, sort: core.NewSignal(cx, datatable.Sort{}), filter: newFiltering(cx), next: kit.NewTask(cx), read: kit.NewTask(cx), ask: kit.NewConfirm(cx),
		adding: core.NewSignal(cx, false), renaming: core.NewSignal(cx, false), blank: core.NewSignalFunc(cx, Table{}, func(Table, Table) bool { return false }),
		open: core.NewSignal(cx, false), shown: core.NewSignalFunc(cx, Row{}, func(Row, Row) bool { return false })}
	type asked struct {
		by    datatable.Sort
		where []Condition
	}
	p.rows = core.NewResource(cx, func() (asked, bool) { return asked{p.sort.Get(), p.filter.where.Get()}, true }, func(ctx context.Context, a asked, _ core.ResourceInfo) (tableRows, error) {
		t, err := d.client.Describe(ctx, d.AccountID, d.db.ID, table)
		if err != nil {
			return tableRows{}, err
		}
		rows, err := d.client.Rows(ctx, d.AccountID, d.db.ID, t, options(t, a.by, a.where, 0))
		return tableRows{table: t, rows: rows, more: len(rows) == pageSize}, err
	})
	kit.Steady(cx, func() bool { held, _ := p.rows.Get(); return len(held.rows) > pageSize })
	definition := core.NewSignal(cx, false)
	body := kit.Async[tableRows]{Resource: p.rows, Then: func(cx *core.Scope, get func() tableRows) core.Node {
		// Other columns, as after an ALTER TABLE in the console, need another grid; other rows do not.
		columns := core.NewMemoFunc(cx, func() []Column { return get().table.Columns }, slices.Equal)
		return core.VStack(ui.FillRest, core.Dynamic(func(cx *core.Scope) core.Node { return p.grid(cx, columns.Get(), get) }), p.footer(cx, get))
	}}
	menu := core.NewSignal(cx, false)
	known := func() Table { held, _ := p.rows.Get(); return held.table }
	add := core.Node(core.Group{})
	if table.Kind == KindTable {
		add = ui.IconButton{Icon: lucide.Plus, Label: locales.AddRow(cx), Disabled: func() bool { return p.rows.Loading() || len(known().Columns) == 0 }, TestID: "add-row", OnPress: p.addRow}
	}
	return kit.Page{Title: table.Name, Back: d.pop, TestID: "rows", Body: core.Group{core.VStack(ui.FillRest, p.filter.chips(cx), body), p.rowDialog(cx), p.filter.dialog(cx, known), p.addDialog(cx), p.renameDialog(cx, table), p.definition(cx, definition, table), p.ask},
		Actions: []core.Node{ui.IconButton{Icon: lucide.ListFilter, Label: locales.FilterRows(cx), Disabled: func() bool { return len(known().Columns) == 0 }, TestID: "filter", OnPress: func() {
			p.filter.ask(-1, Condition{Column: core.Untracked(cx, known).Columns[0].Name, Op: OpEqual})
		}}, kit.Refresh(cx, p.rows.Loading, p.rows.Refetch), kit.More(menu, locales.More(cx), append([]core.Node{
			ui.MenuItem{Text: locales.OpenConsole(cx), Icon: lucide.SquareTerminal, TestID: "open-console", OnSelect: func() {
				d.query("SELECT * FROM " + QuoteIdent(table.Name) + " LIMIT 100;")
				d.pop()
			}},
			ui.MenuItem{Text: locales.Definition(cx), Icon: lucide.FileText, TestID: "definition", OnSelect: func() { definition.Set(true) }},
		}, p.changeItems(cx, table)...)...), add}}.Screen(cx)
}

// options asks for the page of t's rows after the first offset, of those that where leaves.
func options(t Table, by datatable.Sort, where []Condition, offset int) RowsOptions {
	o := RowsOptions{Limit: pageSize, Offset: offset, Descending: by.Descending, Where: where}
	if i := columnAt(by.Key); i >= 0 && i < len(t.Columns) {
		o.Sort = t.Columns[i].Name
	}
	return o
}

// gridColumns are a table's columns as a grid heads them.
func gridColumns(columns []Column) []gridColumn {
	out := make([]gridColumn, len(columns))
	for i, c := range columns {
		out[i] = gridColumn{name: c.Name, typ: strings.ToLower(c.Type), key: c.Key > 0}
	}
	return out
}

func (p *tablePage) grid(cx *core.Scope, columns []Column, get func() tableRows) core.Node {
	values := core.NewMemoFunc(cx, func() [][]Value {
		rows := get().rows
		out := make([][]Value, len(rows))
		for i, r := range rows {
			out[i] = r.Values
		}
		return out
	}, func(a, b [][]Value) bool { return false })
	return grid{label: p.name, testID: "grid", columns: gridColumns(columns), rows: values.Get, open: p.press, sort: p.sort.Get, onSort: p.sort.Set,
		hasMore: func() bool { return get().more }, onMore: p.loadMore, empty: func() string {
			if len(p.filter.where.Get()) > 0 {
				return locales.NoRowMatch(cx)
			}
			return locales.NoRows(cx)
		}}
}

// footer says how many rows show, and has the button that reads more where scrolling did not.
func (p *tablePage) footer(cx *core.Scope, get func() tableRows) core.Node {
	count := func() string {
		if held := get(); held.more {
			return locales.FirstRows(cx, len(held.rows))
		}
		return locales.RowCount(cx, len(get().rows))
	}
	return core.HStack(core.Style{Gap: 12, MinHeight: core.Pt(40), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine, FlexShrink: core.NoShrink},
		core.Text{ContentFunc: count, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "row-count"},
		core.Show{When: func() bool { return !get().table.Editable() }, Then: func(cx *core.Scope) core.Node {
			return ui.Badge{Text: locales.ReadOnly(cx)}
		}},
		core.Spacer(),
		core.Show{When: func() bool { return get().more }, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.LoadMore(cx), Variant: ui.ButtonGhost, Size: ui.SizeSmall, Busy: p.next.Busy, OnPress: p.loadMore, TestID: "load-more"}
		}})
}

// loadMore reads the page of rows after those that show.
func (p *tablePage) loadMore() {
	held, ok := p.held()
	if !ok || !held.more {
		return
	}
	by, where := p.sort.GetUntracked(), p.filter.where.GetUntracked()
	var rows []Row
	p.next.Run(func(ctx context.Context) (err error) {
		rows, err = p.client.Rows(ctx, p.AccountID, p.db.ID, held.table, options(held.table, by, where, len(held.rows)))
		return err
	}, func() {
		now, ok := p.held()
		// The rows may have been read again, or in another order, while these were on their way.
		if !ok || len(now.rows) != len(held.rows) || len(held.rows) > 0 && &now.rows[0] != &held.rows[0] {
			return
		}
		more := len(rows) == pageSize
		// A row added before them meanwhile pushes one that shows into this page.
		if held.table.Editable() {
			seen := map[string]bool{}
			for _, r := range held.rows {
				seen[keyText(r.Key)] = true
			}
			rows = slices.DeleteFunc(rows, func(r Row) bool { return seen[keyText(r.Key)] })
		}
		p.rows.Mutate(tableRows{table: held.table, rows: slices.Concat(held.rows, rows), more: more})
	})
}

// held is what shows now, false while other rows are on their way.
func (p *tablePage) held() (tableRows, bool) {
	var held tableRows
	ok := core.Untracked(p.cx, func() bool {
		var ok bool
		held, ok = p.rows.Get()
		return ok && !p.rows.Loading()
	})
	return held, ok
}

// keyText tells the rows of a table apart.
func keyText(key []Value) string {
	var b strings.Builder
	for _, v := range key {
		b.WriteByte('0' + byte(v.Kind))
		b.WriteString(QuoteIdent(v.String()))
	}
	return b.String()
}

// press opens the row at i, reading first what the grid left out of it.
func (p *tablePage) press(i int) {
	held, ok := p.held()
	if !ok || i < 0 || i >= len(held.rows) {
		return
	}
	row := held.rows[i]
	p.at = i
	if !slices.ContainsFunc(row.Values, func(v Value) bool { return v.Whole > 0 }) {
		p.show(row)
		return
	}
	p.read.Run(p.localized(func(ctx context.Context) (err error) {
		row, err = p.client.Row(ctx, p.AccountID, p.db.ID, held.table, row.Key)
		return err
	}), func() { p.show(row) })
}

func (p *tablePage) show(row Row) {
	p.shown.Set(row)
	p.open.Set(true)
}

// localized is work whose ErrRowGone reads in the user's language.
func (p *tablePage) localized(work func(ctx context.Context) error) func(ctx context.Context) error {
	gone := errors.New(locales.RowGone(p.cx))
	return func(ctx context.Context) error {
		err := work(ctx)
		if errors.Is(err, ErrRowGone) {
			return gone
		}
		return err
	}
}

// rowDialog shows the row that was pressed, with fields where the table's rows can be changed.
func (p *tablePage) rowDialog(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		row := p.shown.Get()
		held, _ := p.held()
		if len(row.Values) == 0 || len(row.Values) != len(held.table.Columns) {
			return nil
		}
		if !held.table.Editable() {
			return rowInfo(cx, p.open, p.at, gridColumns(held.table.Columns), row.Values, func(i int) core.Node { return p.byValue(cx, held.table.Columns[i].Name, row.Values[i], nil) })
		}
		return p.editRow(cx, held.table, row)
	})
}

// rowInfo is a dialog of the values of the row at a place among those that show, with what more has beside the value of a column.
func rowInfo(cx *core.Scope, open *core.Signal[bool], at int, columns []gridColumn, values []Value, more func(column int) core.Node) core.Node {
	var rows []core.Node
	for i, v := range values {
		w := valueView{column: columns[i], value: v}
		if more != nil {
			w.more = more(i)
		}
		rows = append(rows, w)
	}
	return kit.Info{Open: open, Title: locales.RowPosition(cx, strconv.Itoa(at+1)), TestID: "row-info", Children: []core.Node{scrolled(cx, rows...)}}
}

// rowName is what names row to a person: its primary key, or its rowid without one.
func rowName(t Table, row Row) string {
	var parts []string
	for i, c := range t.Columns {
		if c.Key > 0 {
			parts = append(parts, oneLine(row.Values[i].String(), 40))
		}
	}
	if len(parts) == 0 {
		for _, k := range row.Key {
			parts = append(parts, oneLine(k.String(), 40))
		}
	}
	return strings.Join(parts, ", ")
}

// cellField is a column of a row being edited.
type cellField struct {
	column Column
	was    Value
	text   *core.Signal[string]
	null   *core.Signal[bool]
}

// changed reports whether the field holds another value than the row.
func (f cellField) changed() bool {
	if f.null.Get() || f.was.IsNull() {
		return f.null.Get() != f.was.IsNull()
	}
	return f.text.Get() != kit.Lines(f.was.String())
}

// value is what the field holds now.
func (f cellField) value(t Table) Value {
	if f.null.GetUntracked() {
		return Value{}
	}
	return t.Parse(f.column, f.was, kit.Breaks(f.was.String(), f.text.GetUntracked()))
}

func (p *tablePage) editRow(cx *core.Scope, t Table, row Row) core.Node {
	var fields []cellField
	var rows []core.Node
	columns := gridColumns(t.Columns)
	changed := func() bool { return slices.ContainsFunc(fields, cellField.changed) }
	for i, c := range t.Columns {
		v := row.Values[i]
		// What a text box holds is a text, which a column of blobs would keep as one.
		if c.Generated || v.Kind == Blob || strings.Contains(strings.ToUpper(c.Type), "BLOB") || len(v.Text) > longText {
			note := ""
			switch {
			case c.Generated:
				note = locales.Generated(cx)
			case v.Kind != Blob && len(v.Text) > longText:
				note = locales.Long(cx)
			}
			rows = append(rows, valueView{column: columns[i], value: v, note: note, more: p.byValue(cx, c.Name, v, changed)})
			continue
		}
		f := cellField{column: c, was: v, text: core.NewSignal(cx, kit.Lines(v.String())), null: core.NewSignal(cx, v.IsNull())}
		fields = append(fields, f)
		rows = append(rows, f.render(cx, columns[i], p.byValue(cx, c.Name, v, changed)))
	}
	name := rowName(t, row)
	var fresh Row
	reload := false
	changes := func() map[string]Value {
		out := map[string]Value{}
		for _, f := range fields {
			if core.Untracked(cx, f.changed) {
				out[f.column.Name] = f.value(t)
			}
		}
		return out
	}
	return kit.Form{Open: p.open, Title: locales.Row(cx, name), TestID: "row-form", Fields: rows,
		Valid:   changed,
		Unsaved: changed,
		Submit: func() func(ctx context.Context) error {
			set := changes()
			// Another key names another row, the column that orders the rows puts this one elsewhere, and one that chooses them may leave it out.
			sorted := columnAt(p.sort.GetUntracked().Key)
			reload = slices.ContainsFunc(t.Columns, func(c Column) bool { _, ok := set[c.Name]; return ok && c.Key > 0 })
			if sorted >= 0 && sorted < len(t.Columns) {
				_, moved := set[t.Columns[sorted].Name]
				reload = reload || moved
			}
			reload = reload || slices.ContainsFunc(p.filter.where.GetUntracked(), func(c Condition) bool { _, ok := set[c.Column]; return ok })
			return p.localized(func(ctx context.Context) error {
				if err := p.client.UpdateRow(ctx, p.AccountID, p.db.ID, t, row, set); err != nil {
					return err
				}
				if reload {
					return nil
				}
				// Triggers and computed columns may have changed others. The row is saved whether or not it can be read again.
				var err error
				if fresh, err = p.client.Row(ctx, p.AccountID, p.db.ID, t, row.Key); err != nil {
					reload = true
				}
				return nil
			})
		},
		Done: func() {
			kit.Notify(p.cx, locales.RowSaved(p.cx))
			p.replace(row, &fresh, reload)
		},
		Danger: ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "row-delete", OnPress: func() {
			p.open.Set(false)
			p.ask.Ask(locales.DeleteRowTitle(p.cx), locales.DeleteRowText(p.cx, name, p.name), kit.DeleteLabel(p.cx),
				p.localized(func(ctx context.Context) error { return p.client.DeleteRow(ctx, p.AccountID, p.db.ID, t, row.Key) }),
				func() {
					kit.Notify(p.cx, locales.RowDeleted(p.cx))
					p.replace(row, nil, false)
				})
		}}}
}

// replace puts now, nothing for a deleted one, in the place of the row was without reading the others again, or reads them all with reload.
func (p *tablePage) replace(was Row, now *Row, reload bool) {
	held, ok := p.held()
	at := slices.IndexFunc(held.rows, func(r Row) bool { return keyText(r.Key) == keyText(was.Key) })
	if reload || !ok || at < 0 {
		p.rows.Refetch()
		return
	}
	rows := slices.Clone(held.rows)
	if now == nil {
		rows = slices.Delete(rows, at, at+1)
	} else {
		rows[at] = *now
	}
	p.rows.Mutate(tableRows{table: held.table, rows: rows, more: held.more})
}

// render is the field: its column over it, a text box, and a check for NULL where the column takes it, before more.
func (f cellField) render(cx *core.Scope, column gridColumn, more core.Node) core.Node {
	head := []core.Node{columnLabel(column, ""), core.Spacer()}
	if !f.column.NotNull && f.column.Key == 0 || f.was.IsNull() {
		head = append(head, ui.Checkbox{Text: "NULL", Label: locales.IsNull(cx, f.column.Name), Checked: f.null.Get, OnChange: f.null.Set, TestID: "null-" + f.column.Name})
	}
	if more != nil {
		head = append(head, more)
	}
	return core.VStack(core.Style{Gap: 4}, core.HStack(core.Style{Gap: 8, MinHeight: core.Pt(24)}, head...),
		kit.Entry{Input: ui.Input{Label: f.column.Name, TestID: "field-" + f.column.Name, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone,
			Multiline: strings.ContainsAny(f.was.Text, "\n\r") || len(f.was.Text) > 80, Style: core.Style{FontFamily: ui.Mono, FontSize: 12},
			PlaceholderFunc: func() string {
				if f.null.Get() {
					return "NULL"
				}
				return ""
			},
			Value: func() string {
				if f.null.Get() {
					return ""
				}
				return f.text.Get()
			},
			// Typing says that the column holds something.
			OnChange: func(s string) {
				f.text.Set(s)
				f.null.Set(false)
			}}})
}

// definition shows the statement that made the table, as the last list of the tables has it: a change of its columns changes it.
func (p *tablePage) definition(cx *core.Scope, open *core.Signal[bool], t Table) core.Node {
	sql := core.NewMemo(cx, func() string {
		tables, _ := p.tables.Get()
		if at := slices.IndexFunc(tables, func(o Table) bool { return o.Name == t.Name }); at >= 0 {
			return tables[at].SQL
		}
		return t.SQL
	})
	return core.Dynamic(func(cx *core.Scope) core.Node { return statement(cx, open, sql.Get()) })
}

func statement(cx *core.Scope, open *core.Signal[bool], sql string) core.Node {
	return kit.Info{Open: open, Title: locales.Definition(cx), TestID: "definition-info", Children: []core.Node{
		core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: 8, Padding: core.Edges{Top: 8, Left: 8, Bottom: 8, Right: 36}}, Children: []core.Node{
			editor.Editor{DefaultValue: sql, ReadOnly: true, Language: "sql", SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, MinRows: 3, MaxRows: 16, ScrollBeyondLastLine: -1,
				Label: locales.Definition(cx)},
			core.View{Style: core.Style{Position: core.Absolute, Top: core.Pt(4), Right: core.Pt(4)}, Children: []core.Node{kit.CopyButton(cx, locales.Definition(cx), func() string { return sql })}},
		}},
	}}
}

// localTime is the moment that a date picker's value names: it holds the user's clock as if it were UTC's.
func localTime(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local)
}
