package gateway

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows an account's Gateway policies, DNS locations and lists, and counts its DNS queries. It edits the DNS policies, the locations and the lists, and switches the policies for network and HTTP traffic on and off. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the policy, location or list with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs of the first page.
const (
	tabDNS       = "dns"
	tabNetwork   = "network"
	tabHTTP      = "http"
	tabLocations = "locations"
	tabLists     = "lists"
	tabActivity  = "activity"
)

// What loads once something needs it. The policies of every tab are one request.
const (
	needLocations  = "locations"
	needLists      = "lists"
	needCategories = "categories"
	needApps       = "apps"
	needActivity   = "activity"
)

// route is a page of the stack: the tabs when it names nothing. A form's item has no ID when it is new.
type route struct {
	// key tells the pages apart, so that each can take itself off wherever it stands.
	key      int
	policy   *Policy
	location *Location
	// edit is the location whose form it is, and saved receives what that saved.
	edit  *Location
	saved func(Location)
	list  *List
}

// page is the view's state, which its pages share.
type page struct {
	View
	cx         *core.Scope
	client     *Client
	nav        *base.Nav[route]
	keys       int
	tab        *core.Signal[string]
	wanted     *core.Signal[string]
	query      *core.Signal[string]
	policies   *core.Resource[[]Policy]
	locations  *core.Resource[[]Location]
	lists      *core.Resource[[]List]
	categories *core.Resource[[]Category]
	apps       *core.Resource[Apps]
	// task changes policies where they are listed, one at a time.
	task    *kit.Task
	confirm *kit.Confirm
	listing *listDialogs
	// activity is the tab that counts the queries.
	activity *activity
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabDNS), wanted: core.NewSignal(cx, needLocations+" "+needLists+" "+needCategories), query: core.NewSignal(cx, ""), task: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	p.policies = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Policy, error) {
		return p.client.Policies(ctx, v.AccountID)
	})
	p.locations = load(p, needLocations, p.client.Locations)
	p.lists = load(p, needLists, p.client.Lists)
	p.categories = load(p, needCategories, p.client.Categories)
	p.apps = load(p, needApps, p.client.Apps)
	p.listing = newListDialogs(p)
	p.activity = newActivity(p)
	cx.Effect(func() {
		// There are thousands of applications, which most accounts name in no policy.
		list, _ := p.policies.Get()
		for _, o := range list {
			if m, ok := ParseMatch(o.Traffic); ok && slices.ContainsFunc(m.Conditions, func(c Condition) bool { return c.Kind == Application || c.Kind == ApplicationType }) {
				p.want(needApps)
				return
			}
		}
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, p.items, itemOf, p.push)
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			switch {
			case r.policy != nil:
				return newPolicyForm(p, cx, r.key, *r.policy).screen(cx)
			case r.location != nil:
				return newLocationPage(p, cx, r.key, *r.location).screen(cx)
			case r.edit != nil:
				return newLocationForm(p, cx, r.key, *r.edit, r.saved).screen(cx)
			case r.list != nil:
				return newListPage(p, cx, r.key, *r.list).screen(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.screen(cx)
		}),
		p.confirm, p.listing.render(cx),
	}}
}

// load is the resource of something of the account, read once it is wanted.
func load[T any](p *page, name string, read func(ctx context.Context, accountID string) (T, error)) *core.Resource[T] {
	// Through a memo, or another thing wanted would load this one again.
	wanted := core.NewMemo(p.cx, func() bool { return strings.Contains(p.wanted.Get(), name) })
	return kit.NewResource(p.cx, p.Session, p.AccountID+"/"+name, func() (struct{}, bool) { return struct{}{}, wanted.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (T, error) { return read(ctx, p.AccountID) })
}

// want loads what is named, unless it is there already.
func (p *page) want(name string) {
	if now := p.wanted.GetUntracked(); !strings.Contains(now, name) {
		p.wanted.Set(now + " " + name)
	}
}

// items are the pages of what View.Item can name.
func (p *page) items() (all []route, known bool, err error) {
	policies, ok, _ := kit.Listed(p.policies, func(o Policy) route { return route{policy: &o} })()
	locations, found, _ := kit.Listed(p.locations, func(l Location) route { return route{location: &l} })()
	lists, have, _ := kit.Listed(p.lists, func(l List) route { return route{list: &l} })()
	return slices.Concat(policies, locations, lists), ok && found && have, nil
}

// itemOf is what the page of r is about.
func itemOf(r route) kit.Item {
	switch {
	case r.policy != nil:
		return kit.Item{ID: r.policy.ID, Name: r.policy.Name}
	case r.location != nil:
		return kit.Item{ID: r.location.ID, Name: r.location.Name}
	case r.list != nil:
		return kit.Item{ID: r.list.ID, Name: r.list.Name}
	}
	return kit.Item{}
}

func (p *page) push(r route) {
	p.keys++
	r.key = p.keys
	p.nav.Push(r)
}

// drop takes the page key off the stack and leaves the others, one that came to stand on it too.
func (p *page) drop(key int) { p.nav.Remove(func(r route) bool { return r.key == key }) }

func (p *page) show(tab string) {
	p.query.Set("")
	p.tab.Set(tab)
	if tab == tabActivity {
		p.want(needActivity)
	}
}

func (p *page) screen(cx *core.Scope) base.NavPage {
	body := core.VStack(ui.FillRest, p.tabs(cx), core.Dynamic(func(cx *core.Scope) core.Node {
		switch p.tab.Get() {
		case tabNetwork:
			return p.readView(cx, Network)
		case tabHTTP:
			return p.readView(cx, HTTP)
		case tabLocations:
			return p.locationsView(cx)
		case tabLists:
			return p.listsView(cx)
		case tabActivity:
			return p.activity.view(cx)
		}
		return p.dnsView(cx)
	}))
	loading := func() bool {
		switch p.tab.Get() {
		case tabLocations:
			return p.locations.Loading()
		case tabLists:
			return p.lists.Loading()
		case tabActivity:
			return p.activity.loading()
		}
		return p.policies.Loading()
	}
	refresh := func() {
		switch p.tab.GetUntracked() {
		case tabLocations:
			p.locations.Refetch()
		case tabLists:
			p.lists.Refetch()
		case tabActivity:
			p.activity.refetch()
		default:
			p.policies.Refetch()
			// Policies made elsewhere may name others.
			p.lists.Refetch()
			p.locations.Refetch()
		}
	}
	add := core.Dynamic(func(cx *core.Scope) core.Node {
		button := func(text string, press func()) core.Node {
			return kit.New(ui.Button{Text: text, Icon: lucide.Plus, OnPress: press, TestID: "add"})
		}
		switch p.tab.Get() {
		case tabDNS:
			return button(locales.AddPolicy(cx), func() { p.push(route{policy: &Policy{Kind: DNS, Action: Block, Enabled: true}}) })
		case tabLocations:
			return button(locales.AddLocation(cx), func() {
				p.push(route{edit: &Location{Off: []Endpoint{OverIPv4, OverIPv6}}, saved: func(l Location) { p.push(route{location: &l}) }})
			})
		case tabLists:
			return button(locales.AddList(cx), p.listing.create)
		}
		return core.Group{}
	})
	menu := core.Dynamic(func(cx *core.Scope) core.Node {
		place := map[string]kit.Place{tabLocations: kit.DashLocations, tabLists: kit.DashFilterLists, tabActivity: kit.DashQueries}[p.tab.Get()]
		return kit.DashboardMenu(cx, cmp.Or(place, kit.DashFilters).In(p.AccountID))
	})
	return kit.Page{Title: locales.Title(cx), TestID: "gateway", Body: body, Actions: []core.Node{kit.Refresh(cx, loading, refresh), menu, add}}.Screen(cx)
}

// tabs choose what the first page lists. They scroll sideways where they do not fit, as on a phone.
func (p *page) tabs(cx *core.Scope) core.Node {
	option := func(tab, label string) ui.Option[string] {
		return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab}
	}
	list := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.show, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		option(tabDNS, "DNS"), option(tabNetwork, locales.Network(cx)), option(tabHTTP, "HTTP"), option(tabLocations, locales.Locations(cx)), option(tabLists, locales.Lists(cx)), option(tabActivity, locales.Activity(cx))}}
	return kit.Strip(cx, list)
}

// filtered is the items of get that match the search field, by the texts of each.
func filtered[T any](p *page, get func() []T, texts func(T) []string) func() []T {
	return func() []T {
		q := p.query.Get()
		return slices.DeleteFunc(slices.Clone(get()), func(item T) bool { return !kit.Matches(q, texts(item)...) })
	}
}

func noMatch(cx *core.Scope) core.Node {
	return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
}
