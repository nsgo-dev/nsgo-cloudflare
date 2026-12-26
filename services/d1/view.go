package d1

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's databases, with a page for each: its tables and their rows, a console for SQL, imports, exports, migrations and time travel. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the database with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the view: the list of databases, or with db a database's, or with table one of its tables', or with columns that of the columns of the table whose page it is, or with migrations that of the migrations of the database whose page it is, which stay under it.
type route struct {
	db         Database
	table      *tableRoute
	columns    *tablePage
	migrations *databasePage
}

type tableRoute struct {
	table Table
	// from is the page of the database, which stays under the table's.
	from *databasePage
}

// page is what the view's pages share.
type page struct {
	View
	client    *Client
	nav       *base.Nav[route]
	databases *core.Resource[[]Database]
	undelete  *undeleting
	// kept is what the console of each database holds, by the database's ID, for its page to have when it opens again.
	kept map[string]draft
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), kept: map[string]draft{}}
	p.databases = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Database, error) {
		return p.client.List(ctx, v.AccountID)
	})
	p.undelete = newUndeleting(cx, p)
	// What ran is written once and can be written again; what was not run yet is the work.
	kit.Hold(cx, func() bool {
		for _, d := range p.kept {
			if strings.TrimSpace(d.sql) != "" && !slices.Contains(d.history, d.sql) {
				return true
			}
		}
		return false
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.databases, func(d Database) route { return route{db: d} }), func(r route) kit.Item { return kit.Item{ID: r.db.ID, Name: r.db.Name} })
	return p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.table != nil:
			return r.table.from.tablePage(cx, r.table.table)
		case r.columns != nil:
			return r.columns.columnsPage(cx)
		case r.migrations != nil:
			return r.migrations.migrationsPage(cx)
		case r.db.ID != "":
			return p.databasePage(cx, r.db)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
}

func (p *page) pop() { p.nav.Pop(1) }

// list is the first page: the account's databases.
func (p *page) list(cx *core.Scope) base.NavPage {
	query := core.NewSignal(cx, "")
	creating := core.NewSignal(cx, false)
	open := func(d Database) { p.nav.Push(route{db: d}) }
	create := func() { creating.Set(true) }
	body := kit.Async[[]Database]{Resource: p.databases, IsEmpty: func(l []Database) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Database, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Database) core.Node {
			shown := func() []Database {
				return kit.Filter(get(), query.Get(), func(m kit.Matcher, d Database) bool { return m.Match(d.Name, d.ID) })
			}
			return core.VStack(ui.FillRest,
				kit.Bar(kit.Search(cx, query, locales.Filter(cx))),
				kit.Table[Database]{TestID: "database", Label: locales.Title(cx), Rows: shown, Key: func(d Database) string { return d.ID }, OnOpen: open,
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Database]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(d Database) string { return d.Name }), Text: func(d Database) string { return d.Name }},
						{Title: locales.Id(cx), Flex: 2, Mono: true, Wide: true, Text: func(d Database) string { return d.ID }},
						{Title: locales.Version(cx), Width: 96, Wide: true, Text: func(d Database) string { return versionName(cx, d.Version) }},
						{Title: locales.Created(cx), Width: 104, Compare: kit.ByTime(func(d Database) time.Time { return d.Created }), Text: func(d Database) string { return kit.Ago(cx, d.Created) }},
						{Title: locales.Size(cx), Width: 80, End: true, Trailing: true, Compare: kit.ByNumber(func(d Database) int { return int(d.Size) }), Text: func(d Database) string { return kit.Bytes(cx, float64(d.Size)) }},
					}},
			)
		}}
	menu := kit.More(core.NewSignal(cx, false), locales.More(cx), ui.MenuItem{Text: locales.UndeleteChoose(cx), Icon: lucide.Undo2, TestID: "undelete", OnSelect: func() { p.undelete.open.Set(true) }}, kit.InDashboard(cx, kit.DashD1.In(p.AccountID)))
	// The page of a table has a menu too, over this one.
	menu.TestID = "menu"
	return kit.Page{Title: locales.Title(cx), TestID: "d1", Body: core.Group{body, p.createForm(cx, creating, open), p.undelete.form(cx)},
		Actions: []core.Node{kit.Refresh(cx, p.databases.Loading, p.databases.Refetch), menu,
			kit.New(ui.Button{Text: locales.Create(cx), Icon: lucide.Plus, OnPress: create, TestID: "create"})}}.Screen(cx)
}

// createForm asks for a new database's name and place, and opens it once made.
func (p *page) createForm(cx *core.Scope, open *core.Signal[bool], opened func(Database)) core.Node {
	name, at := core.NewSignal(cx, ""), core.NewSignal(cx, Location{})
	cx.Effect(func() {
		if open.Get() {
			name.Set("")
			at.Set(Location{})
		}
	})
	places := []ui.Option[Location]{{Label: locales.Automatic(cx)}}
	for i, label := range []string{locales.Wnam(cx), locales.Enam(cx), locales.Weur(cx), locales.Eeur(cx), locales.Apac(cx), locales.Oc(cx)} {
		places = append(places, ui.Option[Location]{Value: Location{Hint: Hints[i]}, Label: label, Group: locales.Near(cx)})
	}
	for _, j := range Jurisdictions {
		places = append(places, ui.Option[Location]{Value: Location{Jurisdiction: j}, Label: jurisdictionName(cx, j), Group: locales.Stays(cx)})
	}
	var made Database
	return kit.Form{Open: open, Title: locales.Create(cx), Action: locales.Create(cx), TestID: "database-form",
		Valid: func() bool { return strings.TrimSpace(name.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			name, at := strings.TrimSpace(name.GetUntracked()), at.GetUntracked()
			return func(ctx context.Context) (err error) {
				if made, err = p.client.Create(ctx, p.AccountID, name, at); err != nil {
					// The database may be there all the same, when only the answer was lost.
					cx.Post(p.databases.Refetch)
				}
				return err
			}
		},
		Done: func() {
			kit.Notify(cx, locales.CreatedNotice(cx))
			p.databases.Refetch()
			opened(made)
		},
		Fields: []core.Node{
			kit.TextField(locales.Name(cx), name, ui.Input{AutoFocus: true, TestID: "database-name"}),
			kit.Field{Label: locales.Location(cx), Control: ui.Select[Location]{Options: places, Value: at.Get, OnChange: at.Set, Label: locales.Location(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "database-location"}},
		}}
}

// jurisdictionName is jurisdiction's name, or as the API has it when newer than this package.
func jurisdictionName(cx *core.Scope, jurisdiction string) string {
	switch jurisdiction {
	case "eu":
		return locales.Eu(cx)
	case "us":
		return locales.Us(cx)
	case "fedramp":
		return locales.Fedramp(cx)
	}
	return jurisdiction
}
