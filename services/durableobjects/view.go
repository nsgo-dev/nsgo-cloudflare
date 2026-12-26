package durableobjects

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's Durable Object namespaces with what they do, the objects in each, and an object's SQLite database, which it queries and saves. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the namespace with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the namespaces, one of them when ns is set, and one of its objects when object is too.
type route struct {
	ns     *Namespace
	object *Target
	// stored is whether the object has data, where the list it was opened from said so.
	stored *bool
}

// page is what the view's pages share.
type page struct {
	View
	cx         *core.Scope
	client     *Client
	nav        *base.Nav[route]
	namespaces *core.Resource[[]Namespace]
	query      *core.Signal[string]
	// drafts are the SQL of each object's console by what draftKey says, for its page to have when it opens again.
	drafts map[string]draft
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), drafts: map[string]draft{}}
	p.namespaces = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Namespace, error) {
		return p.client.Namespaces(ctx, v.AccountID)
	})
	kit.Hold(cx, func() bool {
		for _, d := range p.drafts {
			if strings.TrimSpace(d.sql) != "" && d.sql != d.ran {
				return true
			}
		}
		return false
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.namespaces, func(n Namespace) route { return route{ns: &n} }), func(r route) kit.Item {
		if r.ns == nil {
			return kit.Item{}
		}
		return kit.Item{ID: r.ns.ID, Name: r.ns.Name}
	})
	return p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.object != nil:
			return p.object(cx, r)
		case r.ns != nil:
			return p.namespace(cx, *r.ns)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
}

func (p *page) back() { p.nav.Pop(1) }

// list is the first page, of the account's namespaces.
func (p *page) list(cx *core.Scope) base.NavPage {
	body := kit.Async[[]Namespace]{Resource: p.namespaces, IsEmpty: func(l []Namespace) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Boxes, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Namespace) core.Node {
			shown := func() []Namespace {
				return kit.Filter(get(), p.query.Get(), func(m kit.Matcher, n Namespace) bool { return m.Match(n.Name, n.Script, n.Class, n.ID) })
			}
			return core.VStack(ui.FillRest,
				kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Namespace]{TestID: "namespace", Label: locales.Title(cx), Rows: shown, Key: func(n Namespace) string { return n.ID },
					OnOpen: func(n Namespace) { p.nav.Push(route{ns: &n}) },
					Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Namespace]{
						{Title: locales.Name(cx), Flex: 3, Compare: kit.ByText(title), Text: title},
						{Title: locales.Class(cx), Flex: 2, Wide: true, Text: func(n Namespace) string { return n.Class }},
						{Title: locales.Worker(cx), Flex: 2, Compare: kit.ByText(func(n Namespace) string { return n.Script }), Text: func(n Namespace) string { return n.Script }},
						{Title: locales.Storage(cx), Width: 88, Trailing: true, Text: func(n Namespace) string { return backend(cx, n) }, Cell: func(cx *core.Scope, row func() Namespace) core.Node {
							return ui.Badge{TextFunc: func() string { return backend(cx, row()) }, VariantFunc: func() ui.BadgeVariant {
								if row().SQLite {
									return ui.BadgeAccent
								}
								return ui.BadgeNeutral
							}}
						}},
					}},
			)
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "durableobjects", Body: body, Actions: []core.Node{kit.Refresh(cx, p.namespaces.Loading, p.namespaces.Refetch), kit.DashboardMenu(cx, kit.DashDurableObjects.In(p.AccountID))}}.Screen(cx)
}

// title is what a namespace is called.
func title(n Namespace) string { return cmp.Or(n.Name, n.Class, n.ID) }

// backend is where a namespace's objects keep their data.
func backend(cx *core.Scope, n Namespace) string {
	if n.SQLite {
		return locales.Sqlite(cx)
	}
	return locales.KeyValue(cx)
}

// The parts of a namespace's and of an object's page.
const (
	tabOverview = "overview"
	tabObjects  = "objects"
	tabSQL      = "sql"
)

// tabs chooses the part of a page that shows.
func tabs(cx *core.Scope, label string, tab *core.Signal[string], options ...ui.Option[string]) core.Node {
	return core.View{Style: core.Style{FlexShrink: core.NoShrink, Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine, Padding: core.Symmetric(0, 2)}, Children: []core.Node{
		ui.Tabs[string]{Variant: ui.TabsUnderline, Label: label, TestID: "tabs", Value: tab.Get, OnChange: tab.Set, Options: options}}}
}

// namespacePage is the state of a namespace's page. Its data outlives a change of tab, and the objects first load when their tab opens.
type namespacePage struct {
	*page
	cx      *core.Scope
	ns      Namespace
	tab     *core.Signal[string]
	metrics *metrics
	first   *core.Resource[Page]
	more    *kit.Task
	// withData leaves out the loaded objects that have none.
	withData *core.Signal[bool]

	// The dialog opens an object by its ID or name.
	open         *core.Signal[bool]
	name         *core.Signal[string]
	jurisdiction *core.Signal[string]
}

func (p *page) namespace(cx *core.Scope, ns Namespace) base.NavPage {
	n := &namespacePage{page: p, cx: cx, ns: ns, tab: core.NewSignal(cx, tabOverview), metrics: newMetrics(cx, p, ns, Target{}), more: kit.NewTask(cx), withData: core.NewSignal(cx, false),
		open: core.NewSignal(cx, false), name: core.NewSignal(cx, ""), jurisdiction: core.NewSignal(cx, Jurisdictions[0])}
	opened := false
	n.first = core.NewResource(cx, func() (struct{}, bool) {
		opened = opened || n.tab.Get() == tabObjects
		return struct{}{}, opened
	}, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Page, error) {
		return p.client.Objects(ctx, p.AccountID, ns.ID, "", 0)
	})
	body := core.Group{
		tabs(cx, title(ns), n.tab, ui.Option[string]{Value: tabOverview, Label: locales.Overview(cx), TestID: "tab-overview"}, ui.Option[string]{Value: tabObjects, Label: locales.Objects(cx), TestID: "tab-objects"}),
		core.Dynamic(func(cx *core.Scope) core.Node {
			if n.tab.Get() == tabObjects {
				return n.objects(cx)
			}
			return n.overview(cx)
		}),
		n.openForm(cx),
	}
	return kit.Page{Title: title(ns), Back: p.back, TestID: "namespace-page", Body: body, Actions: []core.Node{
		kit.Refresh(cx, func() bool {
			if n.tab.Get() == tabObjects {
				return n.first.Loading()
			}
			return n.metrics.loading()
		}, func() {
			if n.tab.GetUntracked() == tabObjects {
				n.first.Refetch()
				return
			}
			n.metrics.refetch()
		}),
		kit.DashboardMenu(cx, kit.DashNamespace.In(p.AccountID, ns.ID)),
		ui.Button{Text: locales.OpenObject(cx), Variant: ui.ButtonSecondary, TestID: "open-object", OnPress: func() {
			n.name.Set("")
			n.open.Set(true)
		}},
	}}.Screen(cx)
}

func (n *namespacePage) overview(cx *core.Scope) core.Node {
	rows := []core.Node{kit.Value(cx, locales.Id(cx), func() string { return n.ns.ID })}
	if n.ns.Script != "" {
		rows = append(rows, ui.FormRow{Title: locales.Worker(cx), Value: func() string { return n.ns.Script }})
	}
	if n.ns.Class != "" {
		rows = append(rows, ui.FormRow{Title: locales.Class(cx), Value: func() string { return n.ns.Class }})
	}
	rows = append(rows, ui.FormRow{Title: locales.Storage(cx), Value: func() string { return backend(cx, n.ns) }})
	return kit.Scroll(n.metrics, ui.FormSection{Title: locales.Details(cx), TestID: "details", Children: rows})
}

// objects is the tab of the namespace's objects.
func (n *namespacePage) objects(cx *core.Scope) core.Node {
	return kit.Async[Page]{Resource: n.first, IsEmpty: func(p Page) bool { return len(p.Objects) == 0 }, Empty: kit.Blank{Icon: lucide.Box, Title: locales.NoObjects(cx), TestID: "no-objects"},
		Then: func(cx *core.Scope, get func() Page) core.Node {
			shown := core.NewMemoFunc(cx, func() []Object {
				all := get().Objects
				if !n.withData.Get() {
					return all
				}
				return slices.DeleteFunc(slices.Clone(all), func(o Object) bool { return !o.Stored })
			}, nil)
			mono := core.Style{FontFamily: ui.Mono, FontSize: 12, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
			return core.VStack(ui.FillRest,
				kit.Bar(ui.Checkbox{Label: locales.WithData(cx), Text: locales.WithData(cx), Checked: n.withData.Get, OnChange: n.withData.Set, TestID: "with-data"}),
				kit.Table[Object]{TestID: "object", Label: locales.Objects(cx), Paged: true, Rows: shown.Get, Key: func(o Object) string { return o.ID }, Name: func(o Object) string { return o.ID },
					Acts:   func(o Object) []kit.Act { return []kit.Act{kit.Copying(cx, locales.Id(cx), o.ID)} },
					OnOpen: func(o Object) { n.nav.Push(route{ns: &n.ns, object: &Target{ID: o.ID}, stored: &o.Stored}) },
					Empty:  kit.Blank{Icon: lucide.Box, Title: locales.NoneWithData(cx), TestID: "none-with-data"},
					Columns: []kit.Column[Object]{
						{Title: locales.Id(cx), Cell: func(_ *core.Scope, row func() Object) core.Node {
							// The end tells IDs apart as well as the start does.
							return core.Text{ContentFunc: func() string { return row().ID }, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeLabel.Merge(mono)}
						}},
						{Title: locales.Data(cx), Width: 88, Trailing: true, Text: func(o Object) string { return storedText(cx, o.Stored) }, Cell: func(cx *core.Scope, row func() Object) core.Node {
							return ui.Badge{TextFunc: func() string { return storedText(cx, row().Stored) }, VariantFunc: func() ui.BadgeVariant {
								if row().Stored {
									return ui.BadgeAccent
								}
								return ui.BadgeNeutral
							}}
						}},
						{Width: 32, Trailing: true, Cell: func(cx *core.Scope, row func() Object) core.Node {
							return kit.CopyCell(cx, func() string { return row().ID }, func() string { return row().ID })
						}},
					}},
				n.foot(cx, get, shown.Get))
		}}
}

func storedText(cx *core.Scope, stored bool) string {
	if stored {
		return locales.Stored(cx)
	}
	return locales.Empty(cx)
}

// foot counts the loaded objects and asks for the next ones.
func (n *namespacePage) foot(cx *core.Scope, get func() Page, shown func() []Object) core.Node {
	return core.HStack(core.Style{Gap: 12, MinHeight: core.Pt(40), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine, FlexShrink: core.NoShrink},
		core.Text{TestID: "count", MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), ContentFunc: func() string {
			loaded, more := len(get().Objects), get().Cursor != ""
			switch {
			case n.withData.Get():
				return locales.CountWithData(cx, kit.Count(cx, float64(len(shown()))), kit.Count(cx, float64(loaded)))
			case more:
				return locales.CountMore(cx, loaded)
			}
			return locales.Count(cx, loaded)
		}},
		core.Show{When: func() bool { return get().Cursor != "" }, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.LoadMore(cx), Variant: ui.ButtonSecondary, Busy: n.more.Busy, OnPress: n.loadMore, TestID: "load-more"}
		}},
	)
}

// loaded is what the list shows, read without following it, and whether it is there and not on its way again.
func (n *namespacePage) loaded() (now Page, ok bool) {
	n.cx.Untrack(func() {
		now, ok = n.first.Get()
		ok = ok && !n.first.Loading()
	})
	return now, ok
}

func (n *namespacePage) loadMore() {
	last, ok := n.loaded()
	if !ok || last.Cursor == "" {
		return
	}
	var next Page
	n.more.Run(func(ctx context.Context) (err error) {
		next, err = n.client.Objects(ctx, n.AccountID, n.ns.ID, last.Cursor, 0)
		return err
	}, func() {
		// A refresh may have started the list over, and these follow what it no longer holds.
		if now, ok := n.loaded(); ok && now.Cursor == last.Cursor && len(now.Objects) == len(last.Objects) {
			n.first.Mutate(Page{Objects: slices.Concat(now.Objects, next.Objects), Cursor: next.Cursor})
		}
	})
}

// openForm asks which object to open: the list has only IDs, and maybe too many of them.
func (n *namespacePage) openForm(cx *core.Scope) core.Node {
	typed := func() string { return strings.TrimSpace(n.name.Get()) }
	places := make([]ui.Option[string], len(Jurisdictions))
	for i, j := range Jurisdictions {
		places[i] = ui.Option[string]{Value: j, Label: jurisdiction(cx, j)}
	}
	return kit.Form{Open: n.open, Title: locales.OpenObject(cx), Action: locales.Open(cx), TestID: "object-form", Reads: true, Valid: func() bool { return typed() != "" },
		Fields: []core.Node{
			kit.TextField(locales.IdOrName(cx), n.name, ui.Input{AutoFocus: true, TestID: "object-name"}),
			// An ID says its jurisdiction itself.
			core.Show{When: func() bool { return !IsID(typed()) }, Then: func(cx *core.Scope) core.Node {
				return kit.Field{Label: locales.Jurisdiction(cx), Control: ui.Select[string]{Options: places, Value: n.jurisdiction.Get, OnChange: n.jurisdiction.Set, Label: locales.Jurisdiction(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "object-jurisdiction"}}
			}},
		},
		Submit: func() func(ctx context.Context) error { return func(context.Context) error { return nil } },
		Done: func() {
			// A name counts as it is written, but for an ID the case does not.
			object := Target{Name: core.Untracked(n.cx, typed), Jurisdiction: n.jurisdiction.GetUntracked()}
			if IsID(object.Name) {
				object = Target{ID: strings.ToLower(object.Name)}
			}
			n.nav.Push(route{ns: &n.ns, object: &object})
		}}
}

// jurisdiction is a jurisdiction in words.
func jurisdiction(cx *core.Scope, j string) string {
	switch j {
	case "none", "":
		return locales.Anywhere(cx)
	case "eu":
		return locales.Eu(cx)
	case "us":
		return locales.Us(cx)
	}
	return "FedRAMP"
}
