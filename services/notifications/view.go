package notifications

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/notifications/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows what an account is told about, the webhooks and PagerDuty services it is told by, and what was sent, and edits all but the last. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the notification with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs of the first page, which are also the names of what they load. eligible has no tab.
const (
	tabPolicies  = "policies"
	tabWebhooks  = "webhooks"
	tabPagerDuty = "pagerduty"
	tabHistory   = "history"
	eligible     = "eligible"
)

// route is a page of the stack: the tabs when it names nothing.
type route struct {
	// pick is the choice of what a new notification is about, and form the page that edits one, without an ID when it is new.
	pick   bool
	form   *Policy
	record *Record
}

// page is the view's state. What its tabs and names need loads as it is first wanted.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	tab    *core.Signal[string]
	wanted *core.Signal[string]
	// query is the search of the tab in front, and picking that of the types.
	query, picking *core.Signal[string]

	policies *core.Resource[[]Policy]
	types    *core.Resource[[]AlertType]
	webhooks *core.Resource[[]Webhook]
	services *core.Resource[[]Service]
	eligible *core.Resource[map[string]bool]
	history  *historyTab

	// saving turns a notification on or off.
	saving  *kit.Task
	confirm *kit.Confirm
	webhook webhookForm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabPolicies), wanted: core.NewSignal(cx, ""), query: core.NewSignal(cx, ""), picking: core.NewSignal(cx, ""),
		saving: kit.NewTask(cx), confirm: kit.NewConfirm(cx), webhook: newWebhookForm(cx)}
	p.policies = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Policy, error) {
		return p.client.Policies(ctx, v.AccountID)
	})
	p.types = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]AlertType, error) {
		return p.client.Types(ctx, v.AccountID)
	})
	p.webhooks = kit.NewResource(cx, v.Session, v.AccountID, p.when(tabWebhooks), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Webhook, error) {
		return p.client.Webhooks(ctx, v.AccountID)
	})
	p.services = kit.NewResource(cx, v.Session, v.AccountID, p.when(tabPagerDuty), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Service, error) {
		return p.client.PagerDuty(ctx, v.AccountID)
	})
	p.eligible = core.NewResource(cx, p.when(eligible), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (map[string]bool, error) {
		return p.client.Eligible(ctx, v.AccountID)
	})
	p.history = newHistoryTab(p)
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.policies, func(o Policy) route { return route{form: &o} }), func(r route) kit.Item {
		if r.form == nil {
			return kit.Item{}
		}
		return kit.Item{ID: r.form.ID, Name: r.form.Name}
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			switch {
			case r.pick:
				return p.picker(cx)
			case r.form != nil:
				return newPolicyForm(p, cx, *r.form).screen(cx)
			case r.record != nil:
				return p.recordPage(cx, *r.record)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.screen(cx)
		}),
		p.addWebhook(cx), core.Dynamic(p.editWebhook), p.confirm,
	}}
}

func (p *page) when(name string) func() (struct{}, bool) {
	return func() (struct{}, bool) { return struct{}{}, strings.Contains(p.wanted.Get(), name) }
}

// want loads what is named, unless it is there already.
func (p *page) want(names ...string) {
	now := p.wanted.GetUntracked()
	for _, name := range names {
		if !strings.Contains(now, name) {
			now += " " + name
		}
	}
	p.wanted.Set(now)
}

func (p *page) show(tab string) {
	p.query.Set("")
	switch tab {
	case tabPagerDuty:
		p.want(tabPagerDuty, eligible)
	case tabHistory:
		// It names webhooks and services by their IDs.
		p.want(tabHistory, tabWebhooks, tabPagerDuty)
	default:
		p.want(tab)
	}
	p.tab.Set(tab)
}

func (p *page) screen(cx *core.Scope) base.NavPage {
	body := core.VStack(ui.FillRest, p.tabs(cx), core.Dynamic(func(cx *core.Scope) core.Node {
		switch p.tab.Get() {
		case tabWebhooks:
			return p.webhooksView(cx)
		case tabPagerDuty:
			return p.pagerDutyView(cx)
		case tabHistory:
			return p.history.view(cx)
		}
		return p.policiesView(cx)
	}))
	loading := func() bool {
		switch p.tab.Get() {
		case tabWebhooks:
			return p.webhooks.Loading()
		case tabPagerDuty:
			return p.services.Loading() || p.eligible.Loading()
		case tabHistory:
			return p.history.first.Loading()
		}
		return p.policies.Loading() || p.types.Loading()
	}
	refresh := func() {
		switch p.tab.GetUntracked() {
		case tabWebhooks:
			p.webhooks.Refetch()
		case tabPagerDuty:
			p.services.Refetch()
			p.eligible.Refetch()
		case tabHistory:
			p.history.first.Refetch()
		default:
			p.policies.Refetch()
			p.types.Refetch()
		}
	}
	action := core.Dynamic(func(cx *core.Scope) core.Node {
		switch p.tab.Get() {
		case tabPolicies:
			// Beside the whole words a phone cuts the page's own name.
			text := func() string {
				if cx.Env().Window().Width < kit.CompactWidth {
					return locales.AddShort(cx)
				}
				return locales.Add(cx)
			}
			return kit.New(ui.Button{TextFunc: text, Label: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
				p.picking.Set("")
				p.nav.Push(route{pick: true})
			}})
		case tabWebhooks:
			return kit.New(ui.Button{Text: locales.AddWebhook(cx), Icon: lucide.Plus, TestID: "add", OnPress: p.webhook.ask})
		case tabPagerDuty:
			return core.Show{When: func() bool { list, _ := p.services.Get(); return len(list) > 0 }, Then: func(cx *core.Scope) core.Node {
				return ui.Button{Text: locales.Disconnect(cx), Variant: ui.ButtonDanger, TestID: "disconnect", OnPress: p.disconnect}
			}}
		}
		return core.Group{}
	})
	return kit.Page{Title: locales.Title(cx), TestID: "notifications", Body: body, Actions: []core.Node{kit.Refresh(cx, loading, refresh), kit.DashboardMenu(cx, kit.DashNotifications.In(p.AccountID)), action}}.Screen(cx)
}

// tabs choose what the first page lists. They scroll sideways where they do not fit, as on a phone.
func (p *page) tabs(cx *core.Scope) core.Node {
	option := func(tab, label string) ui.Option[string] {
		return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab}
	}
	list := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.show, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		option(tabPolicies, locales.Policies(cx)), option(tabWebhooks, locales.Webhooks(cx)), option(tabPagerDuty, locales.PagerDuty(cx)), option(tabHistory, locales.History(cx))}}
	return kit.Strip(cx, list)
}

// typeOf is the alert type id, false while the types are not known or when the account may no longer use it.
func (p *page) typeOf(id string) (AlertType, bool) {
	list, _ := p.types.Get()
	if i := slices.IndexFunc(list, func(t AlertType) bool { return t.ID == id }); i >= 0 {
		return list[i], true
	}
	return AlertType{}, false
}

// typeText is what a type is called, by its ID while its name is not known.
func (p *page) typeText(id string) string {
	t, _ := p.typeOf(id)
	return cmp.Or(t.Name, plain(id))
}

// plain is a name of the API's, such as "new_status", as words.
func plain(name string) string {
	text := strings.ReplaceAll(name, "_", " ")
	return strings.ToUpper(text[:min(1, len(text))]) + text[min(1, len(text)):]
}

// recipientsText is who o tells, in short.
func recipientsText(cx *core.Scope, o Policy) string {
	list := slices.Clone(o.To.Emails)
	if n := len(o.To.Webhooks); n > 0 {
		list = append(list, locales.CountWebhooks(cx, n))
	}
	if len(o.To.PagerDuty) > 0 {
		list = append(list, locales.PagerDuty(cx))
	}
	for _, way := range o.Others {
		list = append(list, plain(way))
	}
	if len(list) == 0 {
		return locales.Nobody(cx)
	}
	return strings.Join(list, ", ")
}

func noMatch(cx *core.Scope) core.Node {
	return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
}

func (p *page) policiesView(cx *core.Scope) core.Node {
	return kit.Async[[]Policy]{Resource: p.policies, IsEmpty: func(l []Policy) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Bell, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Policy) core.Node {
			shown := func() []Policy {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(o Policy) bool {
					return !kit.Matches(q, append([]string{o.Name, o.Description, p.typeText(o.Type)}, o.To.Emails...)...)
				})
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterPolicies(cx))),
				kit.Table[Policy]{TestID: "policy", Label: locales.Policies(cx), Rows: shown, Key: func(o Policy) string { return o.ID }, OnOpen: func(o Policy) { p.nav.Push(route{form: &o}) }, Empty: noMatch(cx),
					Acts: func(o Policy) []kit.Act {
						if p.saving.Busy() {
							return nil
						}
						return []kit.Act{kit.Switching(cx, o.Enabled, func(on bool) { p.enable(o, on) })}
					},
					Columns: []kit.Column[Policy]{
						{Title: locales.Name(cx), Flex: 3, Text: func(o Policy) string { return o.Name }},
						{Title: locales.Type(cx), Flex: 3, Wide: true, Text: func(o Policy) string { return p.typeText(o.Type) }},
						{Title: locales.Recipients(cx), Flex: 3, Text: func(o Policy) string { return recipientsText(cx, o) }},
						{Title: locales.Enabled(cx), Width: 58, Trailing: true, Text: func(o Policy) string { return kit.OnOff(cx, o.Enabled) }, Cell: func(cx *core.Scope, row func() Policy) core.Node {
							return ui.Switch{LabelFunc: func() string { return locales.EnableNamed(cx, row().Name) }, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, TestID: "policy-enabled", Disabled: p.saving.Busy,
								OnChange: func(on bool) { p.enable(core.Untracked(cx, row), on) }}
						}},
					}})
		}}
}

// enable turns a notification on or off.
func (p *page) enable(o Policy, on bool) {
	p.saving.Run(func(ctx context.Context) (err error) {
		o, err = p.client.Update(ctx, p.AccountID, o.ID, func(now *Policy) error { now.Enabled = on; return nil })
		return err
	}, func() {
		// The list may be loading with the notification as it was.
		list := core.Untracked(p.cx, func() []Policy { l, _ := p.policies.Get(); return slices.Clone(l) })
		for i := range list {
			if list[i].ID == o.ID {
				list[i] = o
			}
		}
		kit.Settle(p.cx, p.policies, list)
	})
}

// picker is the page that chooses what a new notification is about.
func (p *page) picker(cx *core.Scope) base.NavPage {
	body := kit.Async[[]AlertType]{Resource: p.types, Then: func(cx *core.Scope, get func() []AlertType) core.Node {
		shown := func() []AlertType {
			q := p.picking.Get()
			return slices.DeleteFunc(slices.Clone(get()), func(t AlertType) bool { return !kit.Matches(q, t.Name, t.Group, t.Description) })
		}
		return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.picking, locales.FilterTypes(cx))),
			kit.Table[AlertType]{TestID: "type", Label: locales.ChooseType(cx), Rows: shown, Key: func(t AlertType) string { return t.ID }, Empty: noMatch(cx),
				OnOpen: func(t AlertType) { p.nav.Push(route{form: &Policy{Type: t.ID, Enabled: true}}) },
				Columns: []kit.Column[AlertType]{
					{Title: locales.Type(cx), Flex: 2, Text: func(t AlertType) string { return t.Name }},
					{Title: locales.Group(cx), Width: 150, Wide: true, Text: func(t AlertType) string { return t.Group }},
					{Title: locales.Description(cx), Flex: 4, Lines: 3, Text: func(t AlertType) string { return t.Description }},
				}})
	}}
	return kit.Page{Title: locales.ChooseType(cx), Body: body, Back: func() { p.nav.Pop(1) }, TestID: "types", Actions: []core.Node{kit.Refresh(cx, p.types.Loading, p.types.Refetch), kit.DashboardMenu(cx, kit.DashNotifications.In(p.AccountID))}}.Screen(cx)
}
