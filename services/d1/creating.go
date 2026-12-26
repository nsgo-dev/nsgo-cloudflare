package d1

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// columnTypes are the types a new column can have, SQLite's own names for the ways it keeps values.
var columnTypes = []string{"INTEGER", "TEXT", "REAL", "NUMERIC", "BLOB"}

func typeOptions() []ui.Option[string] {
	options := make([]ui.Option[string], len(columnTypes))
	for i, t := range columnTypes {
		options[i] = ui.Option[string]{Value: t, Label: t}
	}
	return options
}

// draftColumn is a column of the table being made.
type draftColumn struct {
	id                   int
	name, typ, otherwise string
	key, notNull         bool
}

// creating asks for a table to make.
type creating struct {
	d    *databasePage
	open *core.Signal[bool]
	name *core.Signal[string]
	// columns are never empty while the dialog is open.
	columns *core.Signal[[]draftColumn]
	next    int
}

func newCreating(cx *core.Scope, d *databasePage) *creating {
	return &creating{d: d, open: core.NewSignal(cx, false), name: core.NewSignal(cx, ""), columns: core.NewSignalFunc[[]draftColumn](cx, nil, slices.Equal[[]draftColumn])}
}

func (c *creating) start() {
	c.name.Set("")
	c.next = 1
	c.columns.Set(firstColumns())
	c.open.Set(true)
}

// firstColumns are what the dialog opens with.
func firstColumns() []draftColumn { return []draftColumn{{name: "id", typ: "INTEGER", key: true}} }

func (c *creating) add() {
	c.columns.Set(append(slices.Clone(c.columns.GetUntracked()), draftColumn{id: c.next, typ: "TEXT"}))
	c.next++
}

func (c *creating) change(id int, how func(*draftColumn)) {
	columns := slices.Clone(c.columns.GetUntracked())
	if at := slices.IndexFunc(columns, func(d draftColumn) bool { return d.id == id }); at >= 0 {
		how(&columns[at])
		c.columns.Set(columns)
	}
}

// twice is a name that two columns have, empty without one: SQLite takes names for the same in either case.
func (c *creating) twice() string {
	seen := map[string]bool{}
	for _, d := range c.columns.Get() {
		name := strings.ToLower(strings.TrimSpace(d.name))
		if name != "" && seen[name] {
			return strings.TrimSpace(d.name)
		}
		seen[name] = true
	}
	return ""
}

// table is what the dialog describes.
func (c *creating) table() Table {
	t := Table{Name: strings.TrimSpace(c.name.GetUntracked()), Kind: KindTable}
	columns := c.columns.GetUntracked()
	keys := 0
	for _, d := range columns {
		col := Column{Name: strings.TrimSpace(d.name), Type: d.typ, NotNull: d.notNull}
		if d.key {
			keys++
			col.Key, col.NotNull = keys, true
		} else {
			col.Default = defaultFor(d.typ, d.otherwise)
		}
		t.Columns = append(t.Columns, col)
	}
	// The rowid by another name, which is never NULL.
	if at := t.rowid(); at >= 0 {
		t.Columns[at].NotNull = false
	}
	return t
}

// defaultFor is the SQL of a default typed for a column of type typ: a number, a value's own word, and what stands in quotes or parentheses as they are, and anything else as a text.
func defaultFor(typ, typed string) string {
	typed = strings.TrimSpace(typed)
	upper := strings.ToUpper(typed)
	text := Table{}.affinity(Column{Type: typ}) == affinityText
	switch {
	case typed == "":
		return ""
	case slices.Contains(literalWords, upper) && !(text && (upper == "TRUE" || upper == "FALSE")):
		return upper
	case !text && isNumber(typed):
		return typed
	case enclosedIn(typed, "'", "'"), enclosedIn(typed, "(", ")"):
		if _, err := defaultSQL(typed); err == nil {
			return typed
		}
	}
	return "'" + strings.ReplaceAll(typed, "'", "''") + "'"
}

func enclosedIn(s, first, last string) bool {
	return len(s) > 1 && strings.HasPrefix(s, first) && strings.HasSuffix(s, last)
}

func (c *creating) dialog(cx *core.Scope) core.Node {
	d := c.d
	var made Table
	return kit.Form{Open: c.open, Title: locales.CreateTable(cx), Action: locales.CreateAction(cx), TestID: "create-form",
		Valid: func() bool {
			return strings.TrimSpace(c.name.Get()) != "" && c.twice() == "" && !slices.ContainsFunc(c.columns.Get(), func(d draftColumn) bool { return strings.TrimSpace(d.name) == "" })
		},
		Unsaved: func() bool { return c.name.Get() != "" || !slices.Equal(c.columns.Get(), firstColumns()) },
		Submit: func() func(ctx context.Context) error {
			t := c.table()
			return func(ctx context.Context) (err error) {
				made, err = d.client.CreateTable(ctx, d.AccountID, d.db.ID, t)
				return err
			}
		},
		Reload: d.tables.Refetch,
		Done: func() {
			kit.Notify(d.cx, locales.TableCreated(d.cx))
			d.tables.Refetch()
			d.nav.Push(route{table: &tableRoute{table: made, from: d}})
		},
		Fields: []core.Node{
			kit.TextField(locales.Name(cx), c.name, ui.Input{AutoFocus: true, TestID: "new-table-name"}),
			core.VStack(core.Style{Gap: 8},
				core.Text{Content: locales.Columns(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
				core.Each(c.columns.Get, func(d draftColumn) int { return d.id }, c.column),
				core.Show{When: func() bool { return c.twice() != "" }, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string { return locales.SameName(cx, c.twice()) }, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: "same-name"}
				}},
				core.HStack(core.Style{}, ui.Button{Text: locales.AddColumn(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, OnPress: c.add, TestID: "new-column"}),
			),
		}}
}

// column are the fields of one column: its name and type, and under them what it takes.
func (c *creating) column(cx *core.Scope, item func() draftColumn, index func() int) core.Node {
	first := core.Untracked(cx, item)
	id := first.id
	// said is a field's label, which tells it from those of the other columns.
	said := func(what string) func() string {
		return func() string { return locales.OfColumn(cx, what, strconv.Itoa(index()+1)) }
	}
	in := func(what string, value func(draftColumn) string, set func(d *draftColumn, s string)) ui.Input {
		return ui.Input{LabelFunc: said(what), Placeholder: what, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Value: func() string { return value(item()) },
			OnChange: func(s string) { c.change(id, func(d *draftColumn) { set(d, s) }) }}
	}
	name := in(locales.Name(cx), func(d draftColumn) string { return d.name }, func(d *draftColumn, s string) { d.name = s })
	name.TestID, name.AutoFocus = numbered("column-name", id), first.name == ""
	name.Style = core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
	otherwise := in(locales.DefaultValue(cx), func(d draftColumn) string { return d.otherwise }, func(d *draftColumn, s string) { d.otherwise = s })
	otherwise.TestID = numbered("column-default", id)
	otherwise.Style = core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(120)}
	return core.VStack(core.Style{Gap: 8, Padding: core.All(10), CornerRadius: ui.RadiusCard, BorderWidth: 1, BorderColor: ui.ColorLine},
		core.HStack(core.Style{Gap: 6}, kit.Entry{Input: name},
			ui.Select[string]{Options: typeOptions(), Value: func() string { return item().typ }, OnChange: func(t string) { c.change(id, func(d *draftColumn) { d.typ = t }) }, LabelFunc: said(locales.Type(cx)), Style: core.Style{Width: core.Pt(112), FlexShrink: core.NoShrink}, TestID: numbered("column-type", id)},
			core.Show{When: func() bool { return len(c.columns.Get()) > 1 }, Then: func(cx *core.Scope) core.Node {
				return ui.IconButton{Icon: lucide.X, LabelFunc: said(locales.RemoveColumn(cx)), TestID: numbered("column-remove", id), OnPress: func() {
					c.columns.Set(slices.DeleteFunc(slices.Clone(c.columns.GetUntracked()), func(d draftColumn) bool { return d.id == id }))
				}}
			}}),
		core.HStack(core.Style{Gap: 12, RowGap: 8, Wrap: core.Wrap, MinHeight: core.Pt(28)},
			ui.Checkbox{Text: locales.PrimaryKey(cx), LabelFunc: said(locales.PrimaryKey(cx)), Checked: func() bool { return item().key }, OnChange: func(on bool) { c.change(id, func(d *draftColumn) { d.key = on }) }, TestID: numbered("column-key", id)},
			// A key is never NULL.
			ui.Checkbox{Text: "NOT NULL", LabelFunc: said("NOT NULL"), Checked: func() bool { return item().notNull || item().key }, Disabled: func() bool { return item().key }, OnChange: func(on bool) { c.change(id, func(d *draftColumn) { d.notNull = on }) }, TestID: numbered("column-not-null", id)},
			core.Show{When: func() bool { return !item().key }, Then: func(*core.Scope) core.Node { return kit.Entry{Input: otherwise} }}),
	)
}

func numbered(id string, n int) string { return id + "-" + strconv.Itoa(n) }
