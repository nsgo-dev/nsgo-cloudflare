package loadbalancing

import (
	"cmp"
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/loadbalancing/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows a zone's load balancers, with the pools of servers and the monitors of its account, and changes them. It fills what holds it.
type View struct {
	Session *session.Session
	ZoneID  string
	// ZoneName completes the hostname of a new load balancer.
	ZoneName string
	// AccountID is the zone's account, which has the pools and the monitors.
	AccountID string
	// Back, when set, puts a back button before the title, as in a page of a zone.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs.
const (
	tabBalancers = "balancers"
	tabPools     = "pools"
	tabMonitors  = "monitors"
)

// place is a page of the view: the lists when it is empty, else one load balancer or one pool.
type place struct{ balancer, pool string }

// page is the view's state.
type page struct {
	View
	cx        *core.Scope
	client    *Client
	nav       *base.Nav[place]
	tab       *core.Signal[string]
	balancers *core.Resource[[]Balancer]
	pools     *core.Resource[[]Pool]
	monitors  *core.Resource[[]Monitor]
	health    *core.Resource[map[string]PoolHealth]
	// switching turns something on or off.
	switching *kit.Task
	confirm   *kit.Confirm
	balancer  *balancerForm
	pool      *poolForm
	origin    *originForm
	monitor   *monitorForm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, place{}), tab: core.NewSignal(cx, tabBalancers), switching: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	p.balancers = kit.NewResource(cx, v.Session, v.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Balancer, error) {
		return p.client.Balancers(ctx, v.ZoneID)
	})
	p.pools = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Pool, error) {
		return p.client.Pools(ctx, v.AccountID)
	})
	p.monitors = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Monitor, error) {
		return p.client.Monitors(ctx, v.AccountID)
	})
	p.health = core.NewResource(cx, p.pools.Get, func(ctx context.Context, pools []Pool, _ core.ResourceInfo) (map[string]PoolHealth, error) {
		return p.client.Healths(ctx, v.AccountID, pools), nil
	})
	p.balancer, p.pool, p.origin, p.monitor = newBalancerForm(p), newPoolForm(p), newOriginForm(p), newMonitorForm(p)
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, at place, _ func() int) base.NavPage {
			switch {
			case at.balancer != "":
				return p.balancerPage(cx, at.balancer)
			case at.pool != "":
				return p.poolPage(cx, at.pool)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.lists(cx)
		}),
		p.balancer.render(cx), p.pool.render(cx), p.origin.render(cx), p.monitor.render(cx), p.confirm,
	}}
}

func (p *page) loading() bool {
	return p.balancers.Loading() || p.pools.Loading() || p.monitors.Loading() || p.health.Loading()
}

func (p *page) refresh() {
	p.balancers.Refetch()
	p.pools.Refetch()
	p.monitors.Refetch()
}

func (p *page) dash() string { return kit.DashBalancing.In(p.AccountID) }

func (p *page) lists(cx *core.Scope) base.NavPage {
	add := func(tab, text, label string, press func()) core.Node {
		return core.Show{When: func() bool { return p.tab.Get() == tab && (tab != tabBalancers || p.anyPool()) }, Then: func(cx *core.Scope) core.Node {
			return kit.New(ui.Button{Text: text, Label: label, Icon: lucide.Plus, TestID: "add", OnPress: press})
		}}
	}
	option := func(tab, label string) ui.Option[string] {
		return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab}
	}
	tabs := kit.Strip(cx, ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.tab.Set, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		option(tabBalancers, locales.Balancers(cx)), option(tabPools, locales.Pools(cx)), option(tabMonitors, locales.Monitors(cx))}})
	return kit.Page{Title: locales.Title(cx), TestID: "loadbalancing", Body: core.VStack(ui.FillRest, tabs, core.Dynamic(func(cx *core.Scope) core.Node {
		switch p.tab.Get() {
		case tabPools:
			return p.poolTable(cx)
		case tabMonitors:
			return p.monitorTable(cx)
		}
		return p.balancerTable(cx)
	})), Actions: []core.Node{kit.Refresh(cx, p.loading, p.refresh), kit.DashboardMenu(cx, p.dash()),
		add(tabBalancers, locales.Add(cx), locales.AddBalancer(cx), func() { p.balancer.ask(newBalancer) }),
		add(tabPools, locales.Add(cx), locales.AddPool(cx), func() { p.pool.ask(newPool) }),
		add(tabMonitors, locales.Add(cx), locales.AddMonitor(cx), func() {
			m := newMonitor
			m.HTTP.Host = p.ZoneName
			p.monitor.ask(m)
		})}}.Screen(cx)
}

func (p *page) anyPool() bool {
	list, ok := p.pools.Get()
	return !ok || p.pools.Err() != nil || len(list) > 0
}

// find is the item of a list with an ID, as last loaded.
func find[T any](r *core.Resource[[]T], is func(T) bool) (item T, ok bool) {
	list, _ := r.Get()
	if i := slices.IndexFunc(list, is); i >= 0 {
		return list[i], true
	}
	return item, false
}

func (p *page) balancerOf(id string) (Balancer, bool) {
	return find(p.balancers, func(b Balancer) bool { return b.ID == id })
}

func (p *page) poolOf(id string) (Pool, bool) {
	return find(p.pools, func(o Pool) bool { return o.ID == id })
}

// poolName is the pool id by its name, or its ID while that is not known.
func (p *page) poolName(id string) string {
	o, _ := p.poolOf(id)
	return cmp.Or(o.Name, id)
}

func (p *page) monitorName(id string) string {
	m, ok := find(p.monitors, func(m Monitor) bool { return m.ID == id })
	if !ok {
		return id
	}
	return m.name()
}

// settle shows item in its list, in the place of the one that is it.
func settle[T any](cx *core.Scope, r *core.Resource[[]T], item T, is func(T) bool) {
	list := slices.Clone(core.Untracked(cx, func() []T { l, _ := r.Get(); return l }))
	if i := slices.IndexFunc(list, is); i >= 0 {
		list[i] = item
	} else {
		list = append(list, item)
	}
	kit.Settle(cx, r, list)
}

// turn switches something on, or off after a question, for that takes it from the requests that come now.
func (p *page) turn(on bool, title, text string, change func(ctx context.Context) error, done func()) {
	if on {
		p.switching.Run(change, done)
		return
	}
	p.confirm.Ask(title, text, locales.TurnOff(p.cx), change, done)
}

func (p *page) turnBalancer(b Balancer, on bool) {
	var saved Balancer
	p.turn(on, locales.OffTitle(p.cx, b.Name), locales.OffBalancerText(p.cx), func(ctx context.Context) (err error) {
		saved, err = p.client.UpdateBalancer(ctx, p.ZoneID, b.ID, func(now *Balancer) error { now.Enabled = on; return nil })
		return err
	}, func() { settle(p.cx, p.balancers, saved, func(o Balancer) bool { return o.ID == b.ID }) })
}

func (p *page) turnPool(o Pool, on bool) {
	var saved Pool
	p.turn(on, locales.OffTitle(p.cx, o.Name), locales.OffPoolText(p.cx), func(ctx context.Context) (err error) {
		saved, err = p.client.UpdatePool(ctx, p.AccountID, o.ID, func(now *Pool) error { now.Enabled = on; return nil })
		return err
	}, func() { p.savedPool(saved) })
}

func (p *page) savedPool(o Pool) {
	settle(p.cx, p.pools, o, func(was Pool) bool { return was.ID == o.ID })
}

func (p *page) turnOrigin(o Pool, origin Origin, on bool) {
	var saved Pool
	gone := errors.New(locales.Changed(p.cx))
	p.turn(on, locales.OffTitle(p.cx, origin.name()), locales.OffServerText(p.cx), func(ctx context.Context) (err error) {
		saved, err = p.client.UpdatePool(ctx, p.AccountID, o.ID, func(now *Pool) error {
			i := now.at(origin.Address)
			if i < 0 {
				return gone
			}
			now.Origins[i].Enabled = on
			return nil
		})
		return err
	}, func() { p.savedPool(saved) })
}

// at is the place of the origin at address, -1 when there is none.
func (p Pool) at(address string) int {
	return slices.IndexFunc(p.Origins, func(o Origin) bool { return o.Address == address })
}

func (o Origin) name() string { return cmp.Or(o.Name, o.Address) }

func (o Origin) target() string {
	if o.Port == 0 {
		return o.Address
	}
	return net.JoinHostPort(o.Address, strconv.Itoa(o.Port))
}

func healthText(cx *core.Scope, h Health) string {
	switch h {
	case Healthy:
		return locales.Healthy(cx)
	case Degraded:
		return locales.Degraded(cx)
	case Down:
		return locales.Down(cx)
	}
	return locales.Unknown(cx)
}

func healthBadge(h Health) ui.BadgeVariant {
	switch h {
	case Healthy:
		return ui.BadgeSuccess
	case Degraded:
		return ui.BadgeWarn
	case Down:
		return ui.BadgeDanger
	}
	return ui.BadgeNeutral
}

// badge is a state in a view of its own, which keeps it in the middle of its row.
func badge(id string, state func() (string, ui.BadgeVariant)) core.Node {
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { text, _ := state(); return text }, VariantFunc: func() ui.BadgeVariant { _, v := state(); return v }, TestID: id}}}
}

// healthOf is what the monitor of the pool id found last.
func (p *page) healthOf(id string) PoolHealth {
	all, _ := p.health.Get()
	return all[id]
}

func (p *page) poolState(cx *core.Scope, o Pool) (string, ui.BadgeVariant) {
	if !o.Enabled {
		return locales.Off(cx), ui.BadgeNeutral
	}
	h := p.healthOf(o.ID).Pool
	return healthText(cx, h), healthBadge(h)
}

// balancerHealth is Down when no pool of b serves, and Degraded when one of them is not healthy.
func (p *page) balancerHealth(b Balancer) Health {
	well, ill, unknown := 0, 0, 0
	for _, id := range b.Pools {
		o, ok := p.poolOf(id)
		if ok && !o.Enabled {
			continue
		}
		switch p.healthOf(id).Pool {
		case Healthy:
			well++
		case Degraded:
			well++
			ill++
		case Down:
			ill++
		default:
			unknown++
		}
	}
	switch {
	case well+ill == 0:
		return Unknown
	case ill == 0:
		return Healthy
	case well+unknown == 0:
		return Down
	}
	return Degraded
}

func (p *page) balancerState(cx *core.Scope, b Balancer) (string, ui.BadgeVariant) {
	if !b.Enabled {
		return locales.Off(cx), ui.BadgeNeutral
	}
	h := p.balancerHealth(b)
	return healthText(cx, h), healthBadge(h)
}

func (p *page) balancerTable(cx *core.Scope) core.Node {
	empty := core.Dynamic(func(cx *core.Scope) core.Node {
		if p.anyPool() {
			return kit.Blank{Icon: lucide.Split, Title: locales.NoBalancers(cx), TestID: "empty"}
		}
		// Neither is there before the add-on is paid for, which nothing here can do.
		return kit.Blank{Icon: lucide.Split, Title: locales.Paid(cx), Action: kit.DashboardButton(cx, p.dash()), TestID: "empty"}
	})
	names := func(b Balancer) string {
		list := make([]string, len(b.Pools))
		for i, id := range b.Pools {
			list[i] = p.poolName(id)
		}
		return strings.Join(list, ", ")
	}
	return kit.Async[[]Balancer]{Resource: p.balancers, IsEmpty: func(l []Balancer) bool { return len(l) == 0 }, Empty: empty, Then: func(cx *core.Scope, get func() []Balancer) core.Node {
		return kit.Table[Balancer]{TestID: "balancer", Label: locales.Balancers(cx), Rows: get, Key: func(b Balancer) string { return b.ID }, OnOpen: func(b Balancer) { p.nav.Push(place{balancer: b.ID}) }, Columns: []kit.Column[Balancer]{
			{Title: locales.Hostname(cx), Flex: 3, Compare: kit.ByText(func(b Balancer) string { return b.Name }), Text: func(b Balancer) string { return b.Name }},
			{Title: locales.Pools(cx), Flex: 3, Text: names},
			{Title: locales.State(cx), Width: 120, Trailing: true, Text: func(b Balancer) string { t, _ := p.balancerState(cx, b); return t }, Cell: func(cx *core.Scope, row func() Balancer) core.Node {
				return badge("", func() (string, ui.BadgeVariant) { return p.balancerState(cx, row()) })
			}},
		}}
	}}
}

func (p *page) poolTable(cx *core.Scope) core.Node {
	servers := func(o Pool) string {
		list := make([]string, len(o.Origins))
		for i, origin := range o.Origins {
			list[i] = origin.name()
		}
		return strings.Join(list, ", ")
	}
	return kit.Async[[]Pool]{Resource: p.pools, IsEmpty: func(l []Pool) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.Server, Title: locales.NoPools(cx), TestID: "empty"}, Then: func(cx *core.Scope, get func() []Pool) core.Node {
		return kit.Table[Pool]{TestID: "pool", Label: locales.Pools(cx), Rows: get, Key: func(o Pool) string { return o.ID }, OnOpen: func(o Pool) { p.nav.Push(place{pool: o.ID}) },
			Acts: func(o Pool) []kit.Act {
				if p.switching.Busy() {
					return nil
				}
				return []kit.Act{kit.Switching(cx, o.Enabled, func(on bool) { p.turnPool(o, on) })}
			},
			Columns: []kit.Column[Pool]{
				{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(o Pool) string { return o.Name }), Text: func(o Pool) string { return o.Name }},
				{Title: locales.Servers(cx), Flex: 3, Text: servers},
				{Title: locales.State(cx), Width: 120, Text: func(o Pool) string { t, _ := p.poolState(cx, o); return t }, Cell: func(cx *core.Scope, row func() Pool) core.Node {
					return badge("", func() (string, ui.BadgeVariant) { return p.poolState(cx, row()) })
				}},
				{Title: locales.On(cx), Width: 52, Trailing: true, Text: func(o Pool) string { return kit.OnOff(cx, o.Enabled) }, Cell: func(cx *core.Scope, row func() Pool) core.Node {
					return ui.Switch{LabelFunc: func() string { return row().Name }, Checked: func() bool { return row().Enabled }, Disabled: p.switching.Busy, Size: ui.SizeSmall, TestID: "pool-on", OnChange: func(on bool) { p.turnPool(core.Untracked(cx, row), on) }}
				}},
			}}
	}}
}
