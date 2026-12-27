package d1

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/datatable"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// changeItems are the menu's items that change the table itself.
func (p *tablePage) changeItems(cx *core.Scope, table Table) []core.Node {
	if table.Kind == KindShadow {
		return nil
	}
	var items []core.Node
	if table.Kind == KindTable {
		items = append(items, ui.MenuItem{Text: locales.Columns(cx), Icon: lucide.Columns3, TestID: "columns", OnSelect: func() { p.nav.Push(route{columns: p}) }})
	}
	if table.Kind != KindView {
		items = append(items, ui.MenuItem{Text: locales.RenameTable(cx), Icon: lucide.Pencil, TestID: "rename-table", OnSelect: func() { p.renaming.Set(true) }})
	}
	text := locales.DeleteTable(cx)
	if table.Kind == KindView {
		text = locales.DeleteView(cx)
	}
	return append(items, ui.MenuItem{Text: text, Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-table", OnSelect: func() { p.drop(table) }})
}

// drop asks before it deletes the table, whose rows go with it, or the view, whose rows stay where they are.
func (p *tablePage) drop(table Table) {
	name, text, done := table.Name, locales.DeleteTableText(p.cx), locales.TableDeleted(p.cx)
	if table.Kind == KindView {
		name, text, done = "", locales.DeleteViewText(p.cx), locales.ViewDeleted(p.cx)
	}
	p.ask.AskTyped(name, locales.DeleteTitle(p.cx, table.Name), text, kit.DeleteLabel(p.cx), func(ctx context.Context) error {
		err := p.client.DropTable(ctx, p.AccountID, p.db.ID, table)
		if err != nil {
			// The table may be gone all the same, when only the answer was lost.
			p.cx.Post(p.tables.Refetch)
		}
		return err
	}, func() {
		kit.Notify(p.cx, done)
		p.tables.Refetch()
		// The page of its columns may lie over the table's.
		p.nav.Remove(func(r route) bool {
			return r.columns == p || r.table != nil && r.table.from == p.databasePage && r.table.table.Name == table.Name
		})
	})
}

// renameDialog asks for the table's other name, and goes on under it.
func (p *tablePage) renameDialog(cx *core.Scope, table Table) core.Node {
	name := core.NewSignal(cx, table.Name)
	cx.Effect(func() {
		if p.renaming.Get() {
			name.Set(table.Name)
		}
	})
	renamed := table
	return kit.Form{Open: p.renaming, Title: locales.RenameTable(cx), Action: locales.Rename(cx), TestID: "rename-form",
		Valid: func() bool { n := strings.TrimSpace(name.Get()); return n != "" && n != table.Name },
		Submit: func() func(ctx context.Context) error {
			renamed.Name = strings.TrimSpace(name.GetUntracked())
			return func(ctx context.Context) error {
				return p.client.RenameTable(ctx, p.AccountID, p.db.ID, table.Name, renamed.Name)
			}
		},
		Reload: p.tables.Refetch,
		Done: func() {
			kit.Notify(p.cx, locales.TableRenamed(p.cx))
			p.tables.Refetch()
			p.nav.Replace(route{table: &tableRoute{table: renamed, from: p.databasePage}})
		},
		Fields: []core.Node{kit.TextField(locales.Name(cx), name, ui.Input{AutoFocus: true, TestID: "table-name"})}}
}

// altered reads the table again after its column from became to, or went away where to is empty. What orders and chooses the rows goes with it.
func (p *tablePage) altered(from, to string) {
	p.cx.Batch(func() {
		if from != "" {
			where := slices.Clone(p.filter.where.GetUntracked())
			if to == "" {
				// The order names a column by its place.
				p.sort.Set(datatable.Sort{})
				where = slices.DeleteFunc(where, func(c Condition) bool { return c.Column == from })
			}
			for i := range where {
				if where[i].Column == from {
					where[i].Column = to
				}
			}
			p.filter.where.Set(where)
		}
		p.rows.Refetch()
		p.tables.Refetch()
	})
}

// columnsPage lists the table's columns, each of which opens to be renamed or deleted.
func (p *tablePage) columnsPage(cx *core.Scope) base.NavPage {
	ask := kit.NewConfirm(cx)
	adding, editing := core.NewSignal(cx, false), core.NewSignal(cx, false)
	picked := core.NewSignalFunc(cx, Column{}, func(Column, Column) bool { return false })
	// SQL's own words say what a column takes.
	takes := func(c Column) string {
		var words []string
		if c.Key > 0 {
			words = append(words, "PRIMARY KEY")
		}
		if c.NotNull {
			words = append(words, "NOT NULL")
		}
		if c.Default != "" {
			words = append(words, "DEFAULT "+oneLine(c.Default, 40))
		}
		if c.Generated {
			words = append(words, "GENERATED")
		}
		return strings.Join(words, " ")
	}
	body := kit.Async[tableRows]{Resource: p.rows, Then: func(cx *core.Scope, get func() tableRows) core.Node {
		return kit.Table[Column]{TestID: "column", Label: locales.Columns(cx), Rows: func() []Column { return get().table.Columns }, Key: func(c Column) string { return c.Name },
			OnOpen: func(c Column) {
				picked.Set(c)
				editing.Set(true)
			},
			Columns: []kit.Column[Column]{
				{Title: locales.Name(cx), Flex: 1, Text: func(c Column) string { return c.Name }},
				{Title: locales.Type(cx), Width: 110, Mono: true, Text: func(c Column) string { return c.Type }},
				{Title: locales.Constraints(cx), Flex: 2, Mono: true, Text: takes},
			}}
	}}
	return kit.Page{Title: locales.Columns(cx), Back: func() { p.nav.Pop(1) }, TestID: "columns-page", Body: core.Group{body, p.columnDialog(cx, picked, editing, ask), p.newColumnDialog(cx, adding), ask},
		Actions: []core.Node{kit.Refresh(cx, p.rows.Loading, p.rows.Refetch), ui.Button{Text: locales.AddColumn(cx), Icon: lucide.Plus, TestID: "add-column", OnPress: func() { adding.Set(true) }}}}.Screen(cx)
}

// columnDialog renames or deletes the column that was picked.
func (p *tablePage) columnDialog(cx *core.Scope, picked *core.Signal[Column], open *core.Signal[bool], ask *kit.Confirm) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		c := picked.Get()
		if c.Name == "" {
			return nil
		}
		name, now := core.NewSignal(cx, c.Name), ""
		return kit.Form{Open: open, Title: c.Name, Action: locales.Rename(cx), TestID: "column-form",
			Valid: func() bool { n := strings.TrimSpace(name.Get()); return n != "" && n != c.Name },
			Submit: func() func(ctx context.Context) error {
				now = strings.TrimSpace(name.GetUntracked())
				return func(ctx context.Context) error {
					return p.client.RenameColumn(ctx, p.AccountID, p.db.ID, p.name, c.Name, now)
				}
			},
			Reload: p.rows.Refetch,
			Done: func() {
				kit.Notify(p.cx, locales.ColumnRenamed(p.cx))
				p.altered(c.Name, now)
			},
			Fields: []core.Node{kit.TextField(locales.Name(cx), name, ui.Input{AutoFocus: true, TestID: "edit-name"})},
			Danger: ui.Button{Text: kit.DeleteLabel(cx), Label: locales.DeleteColumn(cx), Variant: ui.ButtonDanger, TestID: "column-delete", OnPress: func() {
				open.Set(false)
				ask.AskTyped(c.Name, locales.DeleteTitle(p.cx, c.Name), locales.DeleteColumnText(p.cx, p.name), kit.DeleteLabel(p.cx), func(ctx context.Context) error {
					err := p.client.DropColumn(ctx, p.AccountID, p.db.ID, p.name, c.Name)
					if err != nil && unsure(err) {
						p.cx.Post(p.rows.Refetch)
					}
					return err
				}, func() {
					kit.Notify(p.cx, locales.ColumnDeleted(p.cx))
					p.altered(c.Name, "")
				})
			}}}
	})
}

// newColumnDialog adds a column, which the rows there are take the default of.
func (p *tablePage) newColumnDialog(cx *core.Scope, open *core.Signal[bool]) core.Node {
	name, typ, otherwise, notNull := core.NewSignal(cx, ""), core.NewSignal(cx, "TEXT"), core.NewSignal(cx, ""), core.NewSignal(cx, false)
	cx.Effect(func() {
		if open.Get() {
			name.Set("")
			typ.Set("TEXT")
			otherwise.Set("")
			notNull.Set(false)
		}
	})
	return kit.Form{Open: open, Title: locales.AddColumn(cx), Action: locales.Add(cx), TestID: "new-column-form",
		Valid: func() bool { return strings.TrimSpace(name.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			c := Column{Name: strings.TrimSpace(name.GetUntracked()), Type: typ.GetUntracked(), NotNull: notNull.GetUntracked(), Default: defaultFor(typ.GetUntracked(), otherwise.GetUntracked())}
			return func(ctx context.Context) error {
				return p.client.AddColumn(ctx, p.AccountID, p.db.ID, p.name, c)
			}
		},
		Reload: p.rows.Refetch,
		Done: func() {
			kit.Notify(p.cx, locales.ColumnAdded(p.cx))
			p.altered("", "")
		},
		Fields: []core.Node{
			kit.TextField(locales.Name(cx), name, ui.Input{AutoFocus: true, TestID: "edit-name"}),
			kit.Field{Label: locales.Type(cx), Control: ui.Select[string]{Options: typeOptions(), Value: typ.Get, OnChange: typ.Set, Label: locales.Type(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "edit-type"}},
			kit.TextField(locales.DefaultValue(cx), otherwise, ui.Input{TestID: "edit-default"}),
			ui.Checkbox{Text: "NOT NULL", Checked: notNull.Get, OnChange: notNull.Set, TestID: "edit-not-null"},
		}}
}
