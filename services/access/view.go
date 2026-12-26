package access

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows an account's Access applications, reusable policies, groups, login methods, service tokens, users, login log and settings. It edits all but users, whom it signs out, and the log. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the application with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs of the first page, which are also the names of what they load. Those without a tab stand last. None of the names is a part of another.
const (
	tabApps     = "apps"
	tabPolicies = "policies"
	tabGroups   = "groups"
	tabMethods  = "methods"
	tabTokens   = "tokens"
	tabUsers    = "users"
	tabLogins   = "logins"
	tabSettings = "settings"
	lists       = "lists"
	postures    = "postures"
)

// route is a page of the stack: the tabs when it names nothing. Each form's item has no ID when it is new.
type route struct {
	app    *App
	form   *App
	policy *Policy
	// of is the application that policy belongs to, empty for a reusable one.
	of string
	// test is a policy to try on the account's users.
	test   *Policy
	group  *Group
	method *LoginMethod
	token  *ServiceToken
	user   *User
	org    *Organization
	// saved receives what the form of an application saved.
	saved func(App)
}

// page is the view's state. What its tabs and names need loads as it is first wanted.
type page struct {
	View
	cx       *core.Scope
	client   *Client
	nav      *base.Nav[route]
	tab      *core.Signal[string]
	wanted   *core.Signal[string]
	query    *core.Signal[string]
	apps     *core.Resource[[]App]
	policies *core.Resource[[]Policy]
	groups   *core.Resource[[]Group]
	tokens   *core.Resource[[]ServiceToken]
	users    *core.Resource[[]User]
	methods  *core.Resource[[]LoginMethod]
	org      *core.Resource[Organization]
	service  *tokensTab
	logins   *loginsTab
	lists    *core.Resource[[]List]
	postures *core.Resource[[]Posture]
	confirm  *kit.Confirm
	// opened is the application whose page is in the stack, nil without one.
	opened *core.Resource[App]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabApps), wanted: core.NewSignal(cx, tabApps), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx)}
	p.apps = load(p, tabApps, p.client.Apps)
	p.policies = load(p, tabPolicies, p.client.Policies)
	p.groups = load(p, tabGroups, p.client.Groups)
	p.tokens = load(p, tabTokens, p.client.Tokens)
	p.users = load(p, tabUsers, p.client.Users)
	p.methods = load(p, tabMethods, p.client.LoginMethods)
	p.org = load(p, tabSettings, p.client.Organization)
	p.lists = load(p, lists, p.client.Lists)
	p.postures = load(p, postures, p.client.Postures)
	p.service = newTokensTab(p)
	p.logins = newLoginsTab(p)
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.apps, func(a App) route { return route{app: &a} }), func(r route) kit.Item {
		if r.app == nil {
			return kit.Item{}
		}
		return kit.Item{ID: r.app.ID, Name: r.app.Name}
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			switch {
			case r.app != nil:
				return newAppPage(p, cx, *r.app).screen(cx)
			case r.form != nil:
				return newAppForm(p, cx, *r.form, r.saved).screen(cx)
			case r.policy != nil:
				return newPolicyForm(p, cx, r.policy, r.of).screen(cx)
			case r.test != nil:
				return p.testScreen(cx, *r.test)
			case r.group != nil:
				return newGroupForm(p, cx, *r.group).screen(cx)
			case r.method != nil:
				return p.methodScreen(cx, r.method)
			case r.token != nil:
				return p.service.screen(cx, *r.token)
			case r.user != nil:
				return p.userScreen(cx, *r.user)
			case r.org != nil:
				return newSettingsForm(p, cx, *r.org).screen(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.screen(cx)
		}),
		p.confirm, p.service.dialogs(cx),
	}}
}

// load is the resource of something of the account's, such as a list, read once it is wanted.
func load[T any](p *page, name string, read func(ctx context.Context, accountID string) (T, error)) *core.Resource[T] {
	return kit.NewResource(p.cx, p.Session, p.AccountID+"/"+name, p.when(name), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (T, error) { return read(ctx, p.AccountID) })
}

func (p *page) when(name string) func() (struct{}, bool) {
	return func() (struct{}, bool) { return struct{}{}, strings.Contains(p.wanted.Get(), name) }
}

// want loads the lists named, unless they are there already.
func (p *page) want(names ...string) {
	now := p.wanted.GetUntracked()
	for _, name := range names {
		if !strings.Contains(now, name) {
			now += " " + name
		}
	}
	p.wanted.Set(now)
}

// wantRules loads what rules name.
func (p *page) wantRules() { p.want(tabGroups, tabTokens, tabMethods, lists, postures) }

// reopen loads the application in the stack again, after a policy of it changed.
func (p *page) reopen() {
	if p.opened != nil {
		p.opened.Refetch()
	}
}

func (p *page) show(tab string) {
	p.query.Set("")
	p.logins.email.Set("")
	switch tab {
	case tabPolicies, tabGroups:
		p.want(tab)
		p.wantRules()
	case tabLogins:
		p.want(tab, tabApps)
	default:
		p.want(tab)
	}
	p.tab.Set(tab)
}

func (p *page) screen(cx *core.Scope) base.NavPage {
	missing := core.NewMemo(cx, func() bool { return NotEnabled(p.apps.Err()) })
	body := core.Dynamic(func(cx *core.Scope) core.Node {
		if missing.Get() {
			return kit.Blank{Icon: lucide.ShieldCheck, Title: locales.NotEnabled(cx), TestID: "not-enabled", Action: ui.Button{Text: locales.OpenDashboard(cx), Icon: lucide.ExternalLink, Variant: ui.ButtonSecondary, TestID: "open-dashboard",
				OnPress: func() { cx.OpenURL(kit.DashZeroTrust.In(p.AccountID), nil) }}}
		}
		return core.VStack(ui.FillRest, p.tabs(cx), core.Dynamic(func(cx *core.Scope) core.Node {
			switch p.tab.Get() {
			case tabPolicies:
				return p.policiesView(cx)
			case tabGroups:
				return p.groupsView(cx)
			case tabMethods:
				return p.methodsView(cx)
			case tabTokens:
				return p.service.view(cx)
			case tabUsers:
				return p.usersView(cx)
			case tabLogins:
				return p.logins.view(cx)
			case tabSettings:
				return p.settingsView(cx)
			}
			return p.appsView(cx)
		}))
	})
	loading := func() bool {
		switch p.tab.Get() {
		case tabPolicies:
			return p.policies.Loading()
		case tabGroups:
			return p.groups.Loading()
		case tabMethods:
			return p.methods.Loading()
		case tabTokens:
			return p.tokens.Loading()
		case tabUsers:
			return p.users.Loading()
		case tabLogins:
			return p.logins.first.Loading()
		case tabSettings:
			return p.org.Loading()
		}
		return p.apps.Loading()
	}
	refresh := func() {
		switch p.tab.GetUntracked() {
		case tabPolicies:
			p.policies.Refetch()
		case tabGroups:
			p.groups.Refetch()
		case tabMethods:
			p.methods.Refetch()
		case tabTokens:
			p.tokens.Refetch()
		case tabUsers:
			p.users.Refetch()
		case tabLogins:
			p.logins.refresh()
		case tabSettings:
			p.org.Refetch()
		default:
			p.apps.Refetch()
		}
	}
	add := core.Dynamic(func(cx *core.Scope) core.Node {
		button := func(text string, press func()) core.Node {
			return kit.New(ui.Button{Text: text, Icon: lucide.Plus, OnPress: press, TestID: "add"})
		}
		if missing.Get() {
			return core.Group{}
		}
		switch p.tab.Get() {
		case tabApps:
			return button(locales.AddApp(cx), func() {
				p.nav.Push(route{form: &App{Type: SelfHosted, Session: "24h", Launcher: true}, saved: func(a App) { p.nav.Push(route{app: &a}) }})
			})
		case tabPolicies:
			return button(locales.AddPolicy(cx), func() { p.nav.Push(route{policy: &Policy{Action: Allow}}) })
		case tabGroups:
			return button(locales.AddGroup(cx), func() { p.nav.Push(route{group: &Group{}}) })
		case tabMethods:
			return button(locales.AddMethod(cx), func() {
				p.nav.Push(route{method: &LoginMethod{Type: Google, Scopes: []string{"openid", "email", "profile"}}})
			})
		case tabTokens:
			return button(locales.AddToken(cx), p.service.create)
		case tabSettings:
			return ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, TestID: "edit", Disabled: func() bool { return p.org.State() != core.ResourceReady }, OnPress: func() {
				o := core.Untracked(cx, func() Organization { o, _ := p.org.Get(); return o })
				p.nav.Push(route{org: &o})
			}}
		}
		return core.Group{}
	})
	menu := core.Dynamic(func(cx *core.Scope) core.Node {
		place, ok := map[string]kit.Place{tabApps: kit.DashApps, tabPolicies: kit.DashPolicies, tabGroups: kit.DashGroups, tabTokens: kit.DashServiceTokens, tabLogins: kit.DashLogins}[p.tab.Get()]
		if !ok {
			place = kit.DashZeroTrust
		}
		return kit.DashboardMenu(cx, place.In(p.AccountID))
	})
	return kit.Page{Title: locales.Title(cx), TestID: "access", Body: body, Actions: []core.Node{kit.Refresh(cx, loading, refresh), menu, add}}.Screen(cx)
}

// tabs choose what the first page lists. They scroll sideways where they do not fit, as on a phone.
func (p *page) tabs(cx *core.Scope) core.Node {
	option := func(tab, label string) ui.Option[string] {
		return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab}
	}
	list := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.show, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		option(tabApps, locales.Apps(cx)), option(tabPolicies, locales.Policies(cx)), option(tabGroups, locales.Groups(cx)), option(tabMethods, locales.Methods(cx)), option(tabTokens, locales.Tokens(cx)), option(tabUsers, locales.Users(cx)), option(tabLogins, locales.Logins(cx)), option(tabSettings, locales.Settings(cx))}}
	return kit.Strip(cx, list)
}

// filtered is the items of get that match the search field, by the texts of each.
func filtered[T any](p *page, get func() []T, texts func(T) []string) func() []T {
	return func() []T {
		return kit.Filter(get(), p.query.Get(), func(m kit.Matcher, item T) bool { return m.MatchSlice(texts(item)) })
	}
}

func (p *page) noMatch(cx *core.Scope) core.Node {
	return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
}

// appsView is the table of the applications.
func (p *page) appsView(cx *core.Scope) core.Node {
	where := func(a App) string {
		text := a.Address()
		if more := len(a.Destinations) - 1; more > 0 {
			text += " +" + kit.Count(cx, float64(more))
		}
		return text
	}
	return kit.Async[[]App]{Resource: p.apps, IsEmpty: func(l []App) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.AppWindow, Title: locales.NoApps(cx), TestID: "no-apps"},
		Then: func(cx *core.Scope, get func() []App) core.Node {
			texts := func(a App) []string {
				list := []string{a.Name, a.Domain, typeText(cx, a.Type)}
				for _, d := range a.Destinations {
					list = append(list, d.Address)
				}
				return list
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterApps(cx))),
				kit.Table[App]{TestID: "app", Label: locales.Apps(cx), Rows: filtered(p, get, texts), Key: func(a App) string { return a.ID }, OnOpen: func(a App) { p.nav.Push(route{app: &a}) },
					Name: App.Label, Empty: p.noMatch(cx),
					Columns: []kit.Column[App]{
						{Title: locales.Name(cx), Flex: 2, Text: App.Label},
						{Title: locales.Type(cx), Width: 120, Text: func(a App) string { return typeText(cx, a.Type) }},
						{Title: locales.Address(cx), Flex: 3, Mono: true, Text: where},
						{Title: locales.Policies(cx), Width: 72, End: true, Wide: true, Text: func(a App) string { return kit.Count(cx, float64(len(a.Policies))) }},
						{Title: locales.SessionShort(cx), Width: 96, Wide: true, Text: func(a App) string { return durationText(cx, a.Session) }},
					}})
		}}
}

// policiesView is the table of the reusable policies.
func (p *page) policiesView(cx *core.Scope) core.Node {
	return kit.Async[[]Policy]{Resource: p.policies, IsEmpty: func(l []Policy) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.ShieldCheck, Title: locales.NoPolicies(cx), TestID: "no-policies"},
		Then: func(cx *core.Scope, get func() []Policy) core.Node {
			texts := func(o Policy) []string { return []string{o.Name, actionText(cx, o.Action), p.summary(cx, o.Rules)} }
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterPolicies(cx))),
				kit.Table[Policy]{TestID: "policy", Label: locales.Policies(cx), Rows: filtered(p, get, texts), Key: func(o Policy) string { return o.ID }, OnOpen: func(o Policy) { p.nav.Push(route{policy: &o}) }, Empty: p.noMatch(cx),
					Columns: []kit.Column[Policy]{
						{Title: locales.Name(cx), Flex: 2, Text: func(o Policy) string { return o.Name }},
						{Title: locales.Action(cx), Width: 108, Trailing: true, Text: func(o Policy) string { return actionText(cx, o.Action) }, Cell: func(cx *core.Scope, row func() Policy) core.Node {
							return actionBadge(cx, func() string { return row().Action })
						}},
						{Title: locales.Rules(cx), Flex: 3, Text: func(o Policy) string { return p.summary(cx, o.Rules) }},
						{Title: locales.Apps(cx), Width: 84, End: true, Wide: true, Text: func(o Policy) string { return kit.Count(cx, float64(o.Apps)) }},
					}})
		}}
}

// groupsView is the table of the Access groups.
func (p *page) groupsView(cx *core.Scope) core.Node {
	return kit.Async[[]Group]{Resource: p.groups, IsEmpty: func(l []Group) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Users, Title: locales.NoGroups(cx), TestID: "no-groups"},
		Then: func(cx *core.Scope, get func() []Group) core.Node {
			texts := func(g Group) []string { return []string{g.Name, p.summary(cx, g.Rules)} }
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterGroups(cx))),
				kit.Table[Group]{TestID: "group", Label: locales.Groups(cx), Rows: filtered(p, get, texts), Key: func(g Group) string { return g.ID }, OnOpen: func(g Group) { p.nav.Push(route{group: &g}) }, Empty: p.noMatch(cx),
					Columns: []kit.Column[Group]{
						{Title: locales.Name(cx), Flex: 2, Text: func(g Group) string { return g.Name }},
						{Title: locales.Rules(cx), Flex: 4, Text: func(g Group) string { return p.summary(cx, g.Rules) }},
						{Title: locales.Updated(cx), Width: 110, Wide: true, Text: func(g Group) string { return kit.Ago(cx, g.Updated) }},
					}})
		}}
}
