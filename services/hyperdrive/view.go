package hyperdrive

import (
	"context"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/hyperdrive/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's Hyperdrive configurations, and shows, creates, edits, restarts and deletes them. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the configuration with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the list with no configuration, else its own page, or the form of it, which has no ID for a new one. from is the page the form was opened on.
type route struct {
	config Config
	form   bool
	from   *detail
}

// page is the view's state.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	configs *core.Resource[[]Config]
	query   *core.Signal[string]
	confirm *kit.Confirm
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	p := &page{View: v, cx: cx, client: client, nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx)}
	p.configs = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Config, error) {
		return client.List(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.configs, func(c Config) route { return route{config: c} }), func(r route) kit.Item { return kit.Item{ID: r.config.ID, Name: r.config.Name} })
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			switch {
			case r.form:
				return newForm(p, cx, r).screen(cx)
			case r.config.ID != "":
				return newDetail(p, cx, r.config).screen(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.list(cx)
		}),
		p.confirm,
	}}
}

func (p *page) list(cx *core.Scope) base.NavPage {
	// Beside the whole words a phone cuts the page's own name.
	text := func() string {
		if cx.Env().Window().Width < kit.CompactWidth {
			return locales.Create(cx)
		}
		return locales.Add(cx)
	}
	add := kit.New(ui.Button{TextFunc: text, Label: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
		p.nav.Push(route{form: true, config: Config{Kind: Postgres, Origin: Origin{Port: Postgres.Port()}, Caching: Caching{MaxAge: DefaultMaxAge, Stale: DefaultStale}, TLS: TLS{Mode: TLSRequire}}})
	}})
	body := kit.Async[[]Config]{Resource: p.configs, IsEmpty: func(l []Config) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.DatabaseZap, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Config) core.Node {
			shown := func() []Config {
				return kit.Filter(get(), p.query.Get(), func(m kit.Matcher, c Config) bool {
					return m.Match(c.Name, c.ID, c.Kind.Name(), c.Origin.Address(), c.Database)
				})
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Config]{TestID: "config", Label: locales.Title(cx), Rows: shown, Key: func(c Config) string { return c.ID },
					OnOpen: func(c Config) { p.nav.Push(route{config: c}) },
					Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Config]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(c Config) string { return c.Name }), Text: func(c Config) string { return c.Name }},
						{Title: locales.Host(cx), Flex: 3, Mono: true, Compare: kit.ByText(func(c Config) string { return c.Origin.Address() }), Text: func(c Config) string { return c.Origin.Address() }},
						{Title: locales.Database(cx), Flex: 2, Wide: true, Text: func(c Config) string { return c.Database }},
						{Title: locales.Kind(cx), Width: 88, Trailing: true, Text: func(c Config) string { return c.Kind.Name() }, Cell: func(_ *core.Scope, row func() Config) core.Node {
							// It keeps its width beside a long host on a phone.
							return core.Text{ContentFunc: func() string { return row().Kind.Name() }, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink})}
						}},
					}})
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "configs", Body: body, Actions: []core.Node{kit.Refresh(cx, p.configs.Loading, p.configs.Refetch), kit.DashboardMenu(cx, kit.DashHyperdrive.In(p.AccountID)), add}}.Screen(cx)
}

func modeText(cx *core.Scope, m TLSMode) string {
	switch m {
	case TLSRequire:
		return locales.Require(cx)
	case VerifyCA:
		return locales.VerifyCa(cx)
	case VerifyFull:
		return locales.VerifyFull(cx)
	}
	return string(m)
}

// detail is a configuration's page.
type detail struct {
	*page
	cx     *core.Scope
	id     string
	config *core.Resource[Config]
	// certificates have the names of those the configuration uses. A token that may not list them leaves their IDs.
	certificates *core.Resource[[]Certificate]
	format       *core.Signal[string]
}

func newDetail(p *page, cx *core.Scope, c Config) *detail {
	d := &detail{page: p, cx: cx, id: c.ID, format: core.NewSignal(cx, "json")}
	d.config = core.NewResourceWithValue(cx, c, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Config, error) {
		return p.client.Get(ctx, p.AccountID, d.id)
	})
	used := core.NewMemo(cx, func() string { return d.now().TLS.CA + d.now().TLS.Client })
	d.certificates = kit.NewResource(cx, p.Session, p.AccountID, func() (string, bool) { return used.Get(), used.Get() != "" }, func(ctx context.Context, _ string, _ core.ResourceInfo) ([]Certificate, error) {
		return p.client.Certificates(ctx, p.AccountID)
	})
	return d
}

func (d *detail) now() Config {
	c, _ := d.config.Get()
	return c
}

// certificate is the name of an uploaded certificate, or its ID while the name is not known.
func (d *detail) certificate(id string) string {
	list, _ := d.certificates.Get()
	if i := slices.IndexFunc(list, func(c Certificate) bool { return c.ID == id && c.Name != "" }); i >= 0 {
		return list[i].Name
	}
	return id
}

// set shows c, which Cloudflare just answered, and reads it again: a load asked before would put back what it was.
func (d *detail) set(c Config) {
	d.config.Mutate(c)
	d.config.Refetch()
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	edit := ui.Button{Text: locales.EditShort(cx), Variant: ui.ButtonSecondary, TestID: "edit",
		// The list may say less than the configuration, and what the form does not know it would show as Cloudflare's own setting.
		Disabled: func() bool { return d.config.State() != core.ResourceReady }, OnPress: func() {
			d.nav.Push(route{form: true, config: core.Untracked(cx, d.now), from: d})
		}}
	body := kit.Async[Config]{Resource: d.config, Then: func(cx *core.Scope, get func() Config) core.Node {
		return kit.Scroll(core.Dynamic(func(cx *core.Scope) core.Node {
			return core.VStack(core.Style{Gap: 20}, sections(cx, get(), d.certificate)...)
		}), d.binding(cx))
	}}
	return kit.Page{TitleFunc: func() string { return d.now().Name }, Body: body, Back: func() { d.nav.Pop(1) }, TestID: "config-page",
		Actions: []core.Node{kit.Refresh(cx, func() bool { return d.config.Loading() || d.certificates.Loading() }, func() {
			d.config.Refetch()
			d.certificates.Refetch()
		}), d.menu(cx), edit}}.Screen(cx)
}

func (d *detail) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	name := func() string { return core.Untracked(cx, d.now).Name }
	return kit.More(open, locales.More(cx),
		ui.MenuItem{Text: locales.Restart(cx), Icon: lucide.RotateCw, TestID: "restart", OnSelect: func() {
			var now Config
			d.confirm.Ask(locales.RestartTitle(d.cx, name()), locales.RestartText(d.cx), locales.Restart(d.cx), func(ctx context.Context) (err error) {
				now, err = d.client.Restart(ctx, d.AccountID, d.id)
				return err
			}, func() {
				kit.Notify(d.page.cx, locales.RestartDone(d.page.cx))
				d.set(now)
			})
		}},
		kit.InDashboard(cx, kit.DashConfig.In(d.AccountID, d.id)),
		ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
			d.confirm.AskTyped(name(), locales.DeleteTitle(d.cx, name()), locales.DeleteText(d.cx), kit.DeleteLabel(d.cx),
				func(ctx context.Context) error { return d.client.Delete(ctx, d.AccountID, d.id) }, func() {
					kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
					d.configs.Refetch()
					d.nav.Remove(func(r route) bool { return r.config.ID == d.id })
				})
		}},
	)
}

// sections are what the configuration says, with the names of its certificates.
func sections(cx *core.Scope, c Config, certificate func(id string) string) []core.Node {
	row := func(title, value, testID string) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return value }, TestID: testID}
	}
	copied := func(title, value string) core.Node { return kit.Value(cx, title, func() string { return value }) }
	connection := []core.Node{row(locales.Kind(cx), c.Kind.Name(), "kind")}
	switch {
	case c.Managed():
		connection = append(connection, row(locales.Managed(cx), c.PlanetScale.Organization+" / "+c.PlanetScale.Database+" / "+c.PlanetScale.Branch, "planetscale"))
	case c.Origin.Service != "":
		connection = append(connection, row(locales.Reach(cx), locales.Vpc(cx), "reach"))
	case c.Origin.AccessClientID != "":
		connection = append(connection, row(locales.Reach(cx), locales.Access(cx), "reach"))
	default:
		connection = append(connection, row(locales.Reach(cx), locales.Public(cx), "reach"))
	}
	if c.Origin.Service != "" {
		connection = append(connection, copied(locales.Service(cx), c.Origin.Service))
	} else {
		connection = append(connection, copied(locales.Host(cx), c.Origin.Address()))
	}
	if c.Origin.AccessClientID != "" {
		connection = append(connection, copied(locales.AccessId(cx), c.Origin.AccessClientID))
	}
	connection = append(connection, copied(locales.Database(cx), c.Database), copied(locales.User(cx), c.User))

	caching := []core.Node{row(locales.CacheQueries(cx), locales.NotCached(cx), "caching")}
	if !c.Caching.Off {
		caching = []core.Node{row(locales.CacheQueries(cx), locales.Cached(cx), "caching"), row(locales.MaxAge(cx), kit.Length(cx, c.Caching.MaxAge), "max-age"), row(locales.Stale(cx), kit.Length(cx, c.Caching.Stale), "stale")}
	}

	limit := locales.PlanDefault(cx)
	if c.ConnectionLimit > 0 {
		limit = kit.Count(cx, float64(c.ConnectionLimit))
	}
	pool := []core.Node{row(locales.Limit(cx), limit, "limit")}
	if !c.Restarted.IsZero() {
		pool = append(pool, row(locales.Restarted(cx), kit.Time(cx, c.Restarted), "restarted"))
	}

	list := []core.Node{ui.FormSection{Title: locales.Connection(cx), Children: connection}, ui.FormSection{Title: locales.Caching(cx), Children: caching}, ui.FormSection{Title: locales.Pool(cx), Children: pool}}
	if c.Origin.Service == "" {
		security := []core.Node{row(locales.Mode(cx), modeText(cx, c.TLS.Mode), "tls-mode")}
		if c.TLS.CA != "" {
			security = append(security, kit.Value(cx, locales.Ca(cx), func() string { return certificate(c.TLS.CA) }))
		}
		if c.TLS.Client != "" {
			security = append(security, kit.Value(cx, locales.ClientCertificate(cx), func() string { return certificate(c.TLS.Client) }))
		}
		list = append(list, ui.FormSection{Title: locales.Security(cx), Children: security})
	}
	return append(list, ui.FormSection{Title: locales.About(cx), Children: []core.Node{copied(locales.Id(cx), c.ID), row(locales.Created(cx), kit.Time(cx, c.Created), "created"), row(locales.Modified(cx), kit.Time(cx, c.Modified), "modified")}})
}

// binding is what a Worker's configuration file needs, to copy.
func (d *detail) binding(cx *core.Scope) core.Node {
	code := func() string {
		if d.format.Get() == "toml" {
			return d.now().WranglerTOML()
		}
		return d.now().WranglerJSON()
	}
	return core.View{TestID: "binding", Style: core.Style{Gap: 6}, Children: []core.Node{
		core.HStack(core.Style{Gap: 8, Padding: core.Edges{Left: 12}},
			core.Text{Content: locales.Binding(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}, core.Spacer(),
			ui.Tabs[string]{Options: []ui.Option[string]{{Value: "json", Label: "JSON"}, {Value: "toml", Label: "TOML"}}, Value: d.format.Get, OnChange: d.format.Set, Label: locales.Format(cx), Size: ui.SizeSmall, TestID: "format"},
			kit.CopyButton(cx, locales.Binding(cx), code)),
		core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusCard, Padding: core.Symmetric(10, 8)}, Children: []core.Node{
			editor.Editor{Value: code, LanguageFunc: d.format.Get, ReadOnly: true, SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, NoIndentGuides: true, MinRows: 1, MaxRows: 12, ScrollBeyondLastLine: -1, Label: locales.Binding(cx), TestID: "binding-code"},
		}},
	}}
}
