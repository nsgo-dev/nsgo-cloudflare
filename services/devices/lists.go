package devices

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/devices/locales"
)

// splitPage is the split tunnels of a profile.
type splitPage struct {
	*page
	cx      *core.Scope
	key     int
	profile Profile
	split   *core.Resource[Split]
	filter  *core.Signal[string]
	confirm *kit.Confirm

	// open is the form's: turning has what is typed replace the routes there are, the other way round. Setting it builds the form anew, since what it says of them may be old.
	open, turning *core.Signal[bool]
	text          *core.Signal[string]
}

func newSplitPage(p *page, cx *core.Scope, r route) *splitPage {
	return &splitPage{page: p, cx: cx, key: r.key, profile: *r.profile, split: r.split, filter: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx), open: core.NewSignal(cx, false), turning: core.NewSignalFunc(cx, false, nil), text: core.NewSignal(cx, "")}
}

func (d *splitPage) now() Split {
	s, _ := d.split.Get()
	return s
}

func (d *splitPage) add(turning bool) {
	d.text.Set("")
	d.turning.Set(turning)
	d.open.Set(true)
}

// turnText is what turning the split tunnels round does.
func (d *splitPage) turnText(cx *core.Scope) string {
	if d.now().Only {
		return locales.SendAllBut(cx)
	}
	return locales.SendOnly(cx)
}

func (d *splitPage) screen(cx *core.Scope) base.NavPage {
	menu := core.NewSignal(cx, false)
	loaded := func() bool { _, ok := d.split.Get(); return ok }
	actions := []core.Node{
		kit.Refresh(cx, d.split.Loading, d.split.Refetch),
		core.Show{When: loaded, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{Gap: 8},
				kit.More(menu, locales.MoreFor(cx, locales.SplitTunnels(cx)), kit.InDashboard(cx, kit.DashProfiles.In(d.AccountID)), ui.MenuItem{TextFunc: func() string { return d.turnText(cx) }, Icon: lucide.ArrowLeftRight, TestID: "turn", OnSelect: func() { d.add(true) }}),
				kit.New(ui.Button{Text: locales.Add(cx), Label: locales.AddDestinations(cx), Icon: lucide.Plus, TestID: "add-routes", OnPress: func() { d.add(false) }}))
		}},
	}
	body := kit.Async[Split]{Resource: d.split, Then: func(cx *core.Scope, get func() Split) core.Node {
		rows := func() []Route {
			q := d.filter.Get()
			return slices.DeleteFunc(slices.Clone(get().Routes), func(r Route) bool { return !kit.Matches(q, r.Destination(), r.Description) })
		}
		empty := core.Dynamic(func(cx *core.Scope) core.Node {
			if d.filter.Get() != "" {
				return noMatch(cx)
			}
			return kit.Blank{Icon: lucide.Split, Title: locales.NoDestinations(cx), TestID: "no-routes"}
		})
		return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, d.filter, locales.SearchDestinations(cx))),
			core.View{Style: core.Style{FlexShrink: core.NoShrink, Padding: core.Edges{Left: kit.Gutter, Right: kit.Gutter, Bottom: 8}}, Children: []core.Node{core.Text{TestID: "direction", Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
				if get().Only {
					return locales.GoesThrough(cx)
				}
				return locales.GoesAround(cx)
			}}}},
			kit.Table[Route]{TestID: "route", Label: locales.Destinations(cx), Rows: rows, Key: Route.Destination, Empty: empty, Columns: []kit.Column[Route]{
				{Title: locales.Destination(cx), Flex: 3, Mono: true, Text: Route.Destination},
				{Title: locales.Description(cx), Flex: 3, Text: func(r Route) string { return r.Description }},
				{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() Route) core.Node {
					return ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.RemoveName(cx, row().Destination()) }, TestID: "route-remove", OnPress: func() { d.remove(core.Untracked(cx, row)) }}
				}},
			}})
	}}
	return kit.Page{Title: locales.SplitTunnels(cx), Body: core.Group{body, d.confirm, d.form(cx)}, Back: func() { d.drop(d.key) }, TestID: "split-page", Actions: actions}.Screen(cx)
}

// remove asks to take one route out. Traffic to it then goes the other way.
func (d *splitPage) remove(r Route) {
	only := core.Untracked(d.cx, d.now).Only
	inWords := d.inWords()
	var now Split
	d.confirm.Ask(locales.RemoveTitle(d.page.cx, r.Destination()), "", locales.Remove(d.page.cx), func(ctx context.Context) (err error) {
		now, err = d.client.RemoveRoutes(ctx, d.AccountID, d.profile.ID, only, r.Destination())
		return inWords(err)
	}, func() { kit.Settle(d.cx, d.split, now) })
}

func (d *splitPage) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		turning := d.turning.Get()
		title, action := locales.AddDestinations(cx), locales.Add(cx)
		var fields []core.Node
		if turning {
			title, action = core.Untracked(cx, func() string { return d.turnText(cx) }), locales.Replace(cx)
			if n := len(core.Untracked(cx, d.now).Routes); n > 0 {
				fields = append(fields, core.Text{Content: locales.TurnText(cx, n), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})})
			}
		}
		parsed := func() ([]Route, string) { return ParseRoutes(d.text.Get()) }
		fields = append(fields, kit.Field{Label: locales.Destinations(cx), Control: core.VStack(core.Style{Gap: 6},
			ui.Input{Multiline: true, AutoFocus: true, Value: d.text.Get, OnChange: d.text.Set, Label: locales.Destinations(cx), Placeholder: "10.0.0.0/8\n*.intra.example.com", NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Style: core.Style{FontFamily: ui.Mono, FontSize: 12, MinHeight: core.Pt(110), MaxHeight: core.Pt(240)}, TestID: "routes-text"},
			core.Show{When: func() bool { _, bad := parsed(); return bad != "" }, Then: func(cx *core.Scope) core.Node {
				return complaint(func() string { _, bad := parsed(); return locales.BadDestination(cx, bad) }, "bad-route")
			}})})
		var now Split
		return kit.Form{Open: d.open, Title: title, Action: action, Fields: fields, TestID: "routes-form", Reload: d.split.Refetch,
			Valid:   func() bool { list, bad := parsed(); return bad == "" && len(list) > 0 },
			Unsaved: func() bool { return strings.TrimSpace(d.text.Get()) != "" },
			Submit: func() func(ctx context.Context) error {
				list := core.Untracked(d.cx, func() []Route { l, _ := parsed(); return l })
				old := core.Untracked(d.cx, d.now)
				inWords := d.inWords()
				return func(ctx context.Context) (err error) {
					if turning {
						now, err = d.client.SetSplit(ctx, d.AccountID, d.profile.ID, old, Split{Only: !old.Only, Routes: list})
					} else {
						now, err = d.client.AddRoutes(ctx, d.AccountID, d.profile.ID, old.Only, list...)
					}
					return inWords(err)
				}
			},
			Done: func() {
				kit.Notify(d.page.cx, locales.Saved(d.page.cx))
				kit.Settle(d.cx, d.split, now)
			}}
	})
}

// localsPage is the local domains of a profile.
type localsPage struct {
	*page
	cx      *core.Scope
	key     int
	profile Profile
	locals  *core.Resource[[]Local]
	filter  *core.Signal[string]
	confirm *kit.Confirm

	open                         *core.Signal[bool]
	old                          *core.Signal[Local]
	suffix, servers, description *core.Signal[string]
}

func newLocalsPage(p *page, cx *core.Scope, r route) *localsPage {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	return &localsPage{page: p, cx: cx, key: r.key, profile: *r.profile, locals: r.locals, filter: text(), confirm: kit.NewConfirm(cx), open: core.NewSignal(cx, false), old: core.NewSignalFunc(cx, Local{}, nil), suffix: text(), servers: text(), description: text()}
}

func (d *localsPage) edit(l Local) {
	d.old.Set(l)
	d.suffix.Set(l.Suffix)
	d.servers.Set(strings.Join(l.Servers, ", "))
	d.description.Set(l.Description)
	d.open.Set(true)
}

func (d *localsPage) screen(cx *core.Scope) base.NavPage {
	actions := []core.Node{
		kit.Refresh(cx, d.locals.Loading, d.locals.Refetch), kit.DashboardMenu(cx, kit.DashProfiles.In(d.AccountID)),
		core.Show{When: func() bool { _, ok := d.locals.Get(); return ok }, Then: func(cx *core.Scope) core.Node {
			return kit.New(ui.Button{Text: locales.AddDomain(cx), Icon: lucide.Plus, TestID: "add-local", OnPress: func() { d.edit(Local{}) }})
		}},
	}
	servers := func(l Local) string {
		if len(l.Servers) == 0 {
			return locales.ServersHint(cx)
		}
		return strings.Join(l.Servers, ", ")
	}
	body := kit.Async[[]Local]{Resource: d.locals, Then: func(cx *core.Scope, get func() []Local) core.Node {
		rows := func() []Local {
			q := d.filter.Get()
			return slices.DeleteFunc(slices.Clone(get()), func(l Local) bool { return !kit.Matches(q, append([]string{l.Suffix, l.Description}, l.Servers...)...) })
		}
		empty := core.Dynamic(func(cx *core.Scope) core.Node {
			if d.filter.Get() != "" {
				return noMatch(cx)
			}
			return kit.Blank{Icon: lucide.Globe, Title: locales.NoDomains(cx), TestID: "no-locals"}
		})
		remove := func(l Local) kit.Act {
			return kit.Act{Label: locales.RemoveName(cx, l.Suffix), Do: func() { d.remove(l) }}
		}
		return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, d.filter, locales.SearchDomains(cx))),
			kit.Table[Local]{TestID: "local", Label: locales.LocalDomains(cx), Rows: rows, Key: func(l Local) string { return l.Suffix }, OnOpen: d.edit, Empty: empty, Acts: func(l Local) []kit.Act { return []kit.Act{remove(l)} }, Columns: []kit.Column[Local]{
				{Title: locales.Domain(cx), Flex: 2, Mono: true, Text: func(l Local) string { return l.Suffix }},
				{Title: locales.Servers(cx), Flex: 2, Text: servers},
				{Title: locales.Description(cx), Flex: 2, Text: func(l Local) string { return l.Description }},
				{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() Local) core.Node {
					return ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.RemoveName(cx, row().Suffix) }, TestID: "local-remove", OnPress: func() { d.remove(core.Untracked(cx, row)) }}
				}},
			}})
	}}
	return kit.Page{Title: locales.LocalDomains(cx), Body: core.Group{body, d.confirm, d.form(cx)}, Back: func() { d.drop(d.key) }, TestID: "locals-page", Actions: actions}.Screen(cx)
}

func (d *localsPage) remove(l Local) {
	inWords := d.inWords()
	var now []Local
	d.confirm.Ask(locales.RemoveTitle(d.page.cx, l.Suffix), "", locales.Remove(d.page.cx), func(ctx context.Context) (err error) {
		now, err = d.client.RemoveLocals(ctx, d.AccountID, d.profile.ID, l.Suffix)
		return inWords(err)
	}, func() { kit.Settle(d.cx, d.locals, now) })
}

func (d *localsPage) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := d.old.Get()
		title := locales.EditDomain(cx)
		if old.Suffix == "" {
			title = locales.AddDomain(cx)
		}
		suffix := func() (string, bool) {
			if s := d.suffix.Get(); s != old.Suffix {
				return ParseSuffix(s)
			}
			return old.Suffix, old.Suffix != ""
		}
		servers := func() ([]string, string) {
			if s := d.servers.Get(); s != strings.Join(old.Servers, ", ") {
				return ParseServers(s)
			}
			return old.Servers, ""
		}
		badServer := func() string { _, bad := servers(); return bad }
		next := func() Local {
			l := old
			l.Suffix, _ = suffix()
			l.Servers, _ = servers()
			l.Description = typed(d.description.Get(), old.Description)
			return l
		}
		var now []Local
		return kit.Form{Open: d.open, Title: title, TestID: "local-form", Reload: d.locals.Refetch,
			Fields: []core.Node{
				kit.Field{Label: locales.Domain(cx), Control: core.VStack(core.Style{Gap: 6},
					ui.Input{Value: d.suffix.Get, OnChange: d.suffix.Set, Label: locales.Domain(cx), Placeholder: "intra.example.com", AutoFocus: true, KeyboardType: core.KeyboardURL, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "local-suffix"},
					core.Show{When: func() bool { _, ok := suffix(); return !ok && strings.TrimSpace(d.suffix.Get()) != "" }, Then: func(cx *core.Scope) core.Node {
						return complaint(func() string { return locales.BadDomain(cx) }, "bad-suffix")
					}})},
				kit.Field{Label: locales.Servers(cx), Control: core.VStack(core.Style{Gap: 6},
					ui.Input{Value: d.servers.Get, OnChange: d.servers.Set, Label: locales.Servers(cx), Placeholder: locales.ServersHint(cx), NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "local-servers"},
					core.Show{When: func() bool { return badServer() != "" }, Then: func(cx *core.Scope) core.Node {
						return complaint(func() string { return locales.BadServer(cx, badServer()) }, "bad-server")
					}})},
				kit.TextField(locales.Description(cx), d.description, ui.Input{TestID: "local-description"}),
			},
			Valid: func() bool { _, ok := suffix(); return ok && badServer() == "" },
			Unsaved: func() bool {
				l := next()
				return strings.TrimSpace(d.suffix.Get()) != old.Suffix || l.Description != old.Description || badServer() != "" || !slices.Equal(l.Servers, old.Servers)
			},
			Submit: func() func(ctx context.Context) error {
				l := core.Untracked(d.cx, next)
				inWords := d.inWords()
				return func(ctx context.Context) (err error) {
					now, err = d.client.SaveLocal(ctx, d.AccountID, d.profile.ID, old, l)
					return inWords(err)
				}
			},
			Done: func() {
				kit.Notify(d.page.cx, locales.Saved(d.page.cx))
				kit.Settle(d.cx, d.locals, now)
			}}
	})
}
