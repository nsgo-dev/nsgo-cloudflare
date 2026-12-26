package d1

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// databasePage is the page of one database. What its parts hold lasts as long as the page, so going to a table or another tab and back loses nothing.
type databasePage struct {
	*page
	cx      *core.Scope
	db      Database
	info    *core.Resource[Database]
	tables  *core.Resource[[]Table]
	tab     *core.Signal[string]
	confirm *kit.Confirm
	console *console
	// undo leads back to before the last change of the whole database made here.
	undo     *core.Signal[undo]
	bookmark *core.Resource[string]
	// migrations are those applied.
	migrations *core.Resource[[]Migration]
	importing  *importing
	creating   *creating
	metrics    *metrics
	// exporting writes what exportWhat says to a file, and progress is how far Cloudflare says it is.
	exporting            *kit.Task
	exportWhat, progress *core.Signal[string]
}

// undo is the bookmark of what a change of the whole database replaced, and which change that was.
type undo struct{ bookmark, change string }

const (
	undoRestore    = "restore"
	undoImport     = "import"
	undoMigrations = "migrations"
)

const (
	tabTables   = "tables"
	tabConsole  = "console"
	tabMetrics  = "metrics"
	tabSettings = "settings"
)

func (p *page) databasePage(cx *core.Scope, db Database) base.NavPage {
	d := &databasePage{page: p, cx: cx, db: db, tab: core.NewSignal(cx, tabTables), confirm: kit.NewConfirm(cx), undo: core.NewSignal(cx, undo{}),
		exporting: kit.NewTask(cx), exportWhat: core.NewSignal(cx, exportAll), progress: core.NewSignal(cx, "")}
	d.info = kit.NewResource(cx, p.Session, p.AccountID+"/"+db.ID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Database, error) {
		return p.client.Get(ctx, p.AccountID, db.ID)
	})
	d.tables = kit.NewResource(cx, p.Session, p.AccountID+"/"+db.ID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Table, error) {
		return p.client.Tables(ctx, p.AccountID, db.ID)
	})
	d.bookmark = core.NewResource(cx, d.on(tabSettings), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (string, error) {
		return p.client.Bookmark(ctx, p.AccountID, db.ID, time.Time{})
	})
	d.migrations = core.NewResource(cx, d.on(tabSettings), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Migration, error) {
		return p.client.Migrations(ctx, p.AccountID, db.ID)
	})
	d.console = newConsole(cx, d)
	d.importing = newImporting(cx, d)
	d.creating = newCreating(cx, d)
	d.metrics = newMetrics(cx, d)

	query := core.NewSignal(cx, "")
	tabs := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: d.tab.Get, OnChange: d.tab.Set, Label: locales.Section(cx), TestID: "tabs", Options: []ui.Option[string]{
		{Value: tabTables, Label: locales.Tables(cx), TestID: "tab-tables"},
		{Value: tabConsole, Label: locales.Console(cx), TestID: "tab-console"},
		{Value: tabMetrics, Label: locales.Metrics(cx), TestID: "tab-metrics"},
		{Value: tabSettings, Label: locales.Settings(cx), TestID: "tab-settings"},
	}}
	shows := func(tab string) func() bool { return func() bool { return d.tab.Get() == tab } }
	body := core.VStack(ui.FillRest,
		kit.Strip(cx, tabs),
		core.Show{When: shows(tabTables), Then: func(cx *core.Scope) core.Node {
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, query, locales.FilterTables(cx))), d.tableList(cx, query))
		}},
		core.Show{When: shows(tabConsole), Then: d.console.render},
		core.Show{When: shows(tabMetrics), Then: d.metrics.view},
		core.Show{When: shows(tabSettings), Then: d.settings},
	)
	return kit.Page{Title: db.Name, Back: p.pop, TestID: "database", Body: core.Group{body, d.importing.dialog(cx), d.creating.dialog(cx), d.confirm},
		Actions: []core.Node{kit.Refresh(cx, func() bool { return d.tables.Loading() || d.info.Loading() || d.metrics.loading() }, d.reload),
			core.Show{When: shows(tabTables), Then: func(cx *core.Scope) core.Node {
				return ui.Button{Text: locales.CreateTable(cx), Icon: lucide.Plus, OnPress: d.creating.start, TestID: "create-table"}
			}}, kit.DashboardMenu(cx, kit.DashDatabase.In(p.AccountID, db.ID))}}.Screen(cx)
}

// on is a resource's source that has something to load once tab shows, and from then on.
func (d *databasePage) on(tab string) func() (struct{}, bool) {
	shown := false
	return func() (struct{}, bool) {
		shown = shown || d.tab.Get() == tab
		return struct{}{}, shown
	}
}

// reload reads what the page shows again.
func (d *databasePage) reload() {
	d.tables.Refetch()
	d.info.Refetch()
	d.bookmark.Refetch()
	d.migrations.Refetch()
	d.metrics.refetch()
}

// changed reads the page again after a change of the whole database, which the bookmark before it undoes.
func (d *databasePage) changed(before, change string) {
	if before != "" {
		d.undo.Set(undo{before, change})
	}
	d.reload()
}

func (d *databasePage) tableList(cx *core.Scope, query *core.Signal[string]) core.Node {
	return kit.Async[[]Table]{Resource: d.tables, IsEmpty: func(l []Table) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Table2, Title: locales.NoTables(cx), TestID: "no-tables"},
		Then: func(cx *core.Scope, get func() []Table) core.Node {
			shown := func() []Table {
				return kit.Filter(get(), query.Get(), func(m kit.Matcher, t Table) bool { return m.MatchOne(t.Name) })
			}
			return kit.Table[Table]{TestID: "table", Label: locales.Tables(cx), Rows: shown, Key: func(t Table) string { return t.Name },
				OnOpen: func(t Table) { d.nav.Push(route{table: &tableRoute{table: t, from: d}}) },
				Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoTableMatch(cx), TestID: "no-table-match"},
				Columns: []kit.Column[Table]{
					{Title: locales.Name(cx), Flex: 1, Compare: kit.ByText(func(t Table) string { return t.Name }), Text: func(t Table) string { return t.Name }},
					{Title: locales.Type(cx), Width: 120, Text: func(t Table) string { return kindName(cx, t.Kind) }},
					{Title: locales.Columns(cx), Width: 80, End: true, Wide: true, Text: func(t Table) string { return kit.Count(cx, float64(t.ColumnCount)) }},
				}}
		}}
}

func kindName(cx *core.Scope, k TableKind) string {
	switch k {
	case KindTable:
		return locales.KindTable(cx)
	case KindView:
		return locales.KindView(cx)
	case KindVirtual:
		return locales.KindVirtual(cx)
	case KindShadow:
		return locales.KindShadow(cx)
	}
	return string(k)
}

// query puts sql in the console and goes there.
func (d *databasePage) query(sql string) {
	d.console.put(sql)
	d.tab.Set(tabConsole)
}
