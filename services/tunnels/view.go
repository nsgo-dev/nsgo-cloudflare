package tunnels

import (
	"context"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's tunnels, shows each one's hostnames, private routes and connectors, and the virtual networks the routes are in. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the tunnel with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the list when it names nothing, a tunnel's, or the virtual networks'.
type route struct {
	tunnel   Tunnel
	networks bool
}

// page is the view's state: the list, and what its pages share.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	tunnels *core.Resource[[]Tunnel]
	query   *core.Signal[string]
	confirm *kit.Confirm
	install *install
	// detail is the tunnel's page that shows, if one does.
	detail *detail
	counts *counter
	// networks are the account's virtual networks, which load once something wants them.
	networks *core.Resource[[]VirtualNetwork]
	wanted   *core.Signal[bool]

	creating *core.Signal[bool]
	name     *core.Signal[string]
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	p := &page{View: v, cx: cx, client: client, query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx), creating: core.NewSignal(cx, false), name: core.NewSignal(cx, ""), wanted: core.NewSignal(cx, false)}
	p.nav = base.NewNav(cx, route{})
	p.install = newInstall(p)
	p.counts = newCounter(p)
	p.tunnels = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Tunnel, error) {
		return client.List(ctx, v.AccountID)
	})
	p.networks = kit.NewResource(cx, v.Session, v.AccountID, func() (struct{}, bool) { return struct{}{}, p.wanted.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]VirtualNetwork, error) {
		return client.VirtualNetworks(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.tunnels, func(t Tunnel) route { return route{tunnel: t} }), func(r route) kit.Item { return kit.Item{ID: r.tunnel.ID, Name: r.tunnel.Name} })
	p.watch()
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			switch {
			case r.networks:
				return newVirtualNetworks(p, cx).screen(cx)
			case r.tunnel.ID != "":
				return newDetail(p, cx, r.tunnel).screen(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.list(cx)
		}),
		p.createForm(cx), p.install, p.confirm,
	}}
}

// reload loads the list again, and its counts of connectors.
func (p *page) reload() {
	p.counts.reset()
	p.tunnels.Refetch()
}

// wantNetworks loads the virtual networks, unless they are there already.
func (p *page) wantNetworks() {
	if core.Untracked(p.cx, p.networks.Err) != nil {
		p.networks.Refetch()
	}
	p.wanted.Set(true)
}

func (p *page) list(cx *core.Scope) base.NavPage {
	add := func(cx *core.Scope) core.Node {
		return kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
			p.name.Set("")
			p.creating.Set(true)
		}})
	}
	shown := func(get func() []Tunnel) func() []Tunnel {
		return func() []Tunnel {
			return kit.Filter(get(), p.query.Get(), func(m kit.Matcher, t Tunnel) bool { return m.Match(t.Name, t.ID) })
		}
	}
	body := kit.Async[[]Tunnel]{Resource: p.tunnels, IsEmpty: func(l []Tunnel) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Waypoints, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Tunnel) core.Node {
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Tunnel]{TestID: "tunnel", Label: locales.Title(cx), Rows: shown(get), Key: func(t Tunnel) string { return t.ID }, OnOpen: func(t Tunnel) { p.nav.Push(route{tunnel: t}) },
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Tunnel]{
						{Title: locales.Name(cx), Flex: 3, Compare: kit.ByText(func(t Tunnel) string { return t.Name }), Text: func(t Tunnel) string { return t.Name }},
						{Title: locales.Status(cx), Width: 96, Trailing: true, Text: func(t Tunnel) string { return statusText(cx, t.Status) }, Cell: func(cx *core.Scope, row func() Tunnel) core.Node {
							return badge(cx, func() Status { return row().Status })
						}},
						{Title: locales.Connectors(cx), Width: 88, End: true, Wide: true, Text: func(t Tunnel) string { return p.counts.text(cx, t) }, Cell: p.counts.cell},
						{Title: locales.Created(cx), Width: 120, Compare: kit.ByTime(func(t Tunnel) time.Time { return t.Created }), Text: func(t Tunnel) string { return kit.Ago(cx, t.Created) }},
					}})
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "tunnels", Body: body, Actions: []core.Node{kit.Refresh(cx, p.tunnels.Loading, p.reload),
		ui.IconButton{Icon: lucide.Network, Label: locales.VirtualNetworks(cx), OnPress: func() { p.nav.Push(route{networks: true}) }, TestID: "virtual-networks"}, kit.DashboardMenu(cx, kit.DashTunnels.In(p.AccountID)), add(cx)}}.Screen(cx)
}

func (p *page) createForm(cx *core.Scope) core.Node {
	var made Tunnel
	return kit.Form{Open: p.creating, Title: locales.Add(cx), Action: locales.Create(cx), TestID: "create-form",
		Reload: p.reload,
		Fields: []core.Node{kit.TextField(locales.Name(cx), p.name, ui.Input{Placeholder: "office-gateway", AutoFocus: true, TestID: "create-name"})},
		Valid:  func() bool { return strings.TrimSpace(p.name.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			name := strings.TrimSpace(p.name.GetUntracked())
			return func(ctx context.Context) (err error) {
				made, err = p.client.Create(ctx, p.AccountID, name)
				return err
			}
		},
		Done: func() {
			p.reload()
			p.nav.Push(route{tunnel: made})
			p.install.show(made.ID)
		}}
}

// statusText is the word for a tunnel's status.
func statusText(cx *core.Scope, status Status) string {
	switch status {
	case Healthy:
		return locales.Healthy(cx)
	case Degraded:
		return locales.Degraded(cx)
	case Down:
		return locales.Down(cx)
	case Inactive:
		return locales.Inactive(cx)
	default:
		return string(status)
	}
}

// badge is a tunnel's status in its colour.
func badge(cx *core.Scope, status func() Status) core.Node {
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Children: []core.Node{ui.Badge{TextFunc: func() string { return statusText(cx, status()) }, VariantFunc: func() ui.BadgeVariant {
		switch status() {
		case Healthy:
			return ui.BadgeSuccess
		case Degraded:
			return ui.BadgeWarn
		case Down:
			return ui.BadgeDanger
		}
		return ui.BadgeNeutral
	}, TestID: "status"}}}
}

// counter asks how many connectors a tunnel has where the list does not say, for the rows that show and a few at a time.
type counter struct {
	p     *page
	known *core.Signal[map[string]int]
	asked map[string]bool
	slots chan struct{}
	// waiting has the tunnel of each cell that shows one nothing was asked for yet, and settle stops the timer that asks.
	waiting map[*core.Scope]string
	settle  func() bool
}

// rest is how long no new row may show before connectors are asked for, so that scrolling through hundreds of tunnels does not send a request for each.
const rest = 200 * time.Millisecond

func newCounter(p *page) *counter {
	return &counter{p: p, known: core.NewSignalFunc(p.cx, map[string]int{}, nil), asked: map[string]bool{}, slots: make(chan struct{}, 4), waiting: map[*core.Scope]string{}, settle: func() bool { return false }}
}

func (c *counter) reset() {
	clear(c.asked)
	c.known.Set(map[string]int{})
}

func (c *counter) cell(cx *core.Scope, row func() Tunnel) core.Node {
	cx.Effect(func() {
		if t := row(); t.Status.Connected() && t.Connectors == 0 {
			c.want(cx, t.ID)
		}
	})
	return core.Text{MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string { return c.text(cx, row()) }}
}

// text is how many connectors t has, or nothing while that is not known.
func (c *counter) text(cx *core.Scope, t Tunnel) string {
	n := t.Connectors
	if n == 0 && t.Status.Connected() {
		var ok bool
		if n, ok = c.known.Get()[t.ID]; !ok {
			return ""
		}
	}
	return kit.Count(cx, float64(n))
}

// want asks for the tunnel's connectors once the list is at rest, if the cell still shows it then.
func (c *counter) want(cell *core.Scope, id string) {
	if c.asked[id] {
		return
	}
	c.waiting[cell] = id
	cell.Cleanup(func() { delete(c.waiting, cell) })
	c.settle()
	c.p.cx.Run(func() {
		c.settle = c.p.cx.AfterFunc(rest, func() {
			for _, id := range c.waiting {
				c.ask(id)
			}
			clear(c.waiting)
		})
	})
}

func (c *counter) ask(id string) {
	if c.asked[id] {
		return
	}
	c.asked[id] = true
	var ctx context.Context
	c.p.cx.Run(func() { ctx = c.p.cx.Context() })
	go func() {
		c.slots <- struct{}{}
		list, err := c.p.client.Connectors(ctx, c.p.AccountID, id)
		<-c.slots
		if err != nil {
			// The cell stays empty; the tunnel's page says what is wrong.
			return
		}
		c.p.cx.Post(func() {
			next := map[string]int{id: len(list)}
			for k, v := range c.known.GetUntracked() {
				if k != id {
					next[k] = v
				}
			}
			c.known.Set(next)
		})
	}()
}
