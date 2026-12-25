package tunnels

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's tunnels, and shows each one's hostnames and connectors. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// page is the view's state: the list, and what its pages share.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[Tunnel]
	tunnels *core.Resource[[]Tunnel]
	query   *core.Signal[string]
	confirm *kit.Confirm
	install *install
	counts  *counter

	creating *core.Signal[bool]
	name     *core.Signal[string]
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	p := &page{View: v, cx: cx, client: client, query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx), creating: core.NewSignal(cx, false), name: core.NewSignal(cx, "")}
	// A stack's route with no ID is the list.
	p.nav = base.NewNav(cx, Tunnel{})
	p.install = newInstall(p)
	p.counts = newCounter(p)
	p.tunnels = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Tunnel, error) {
		return client.List(ctx, v.AccountID)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, t Tunnel, _ func() int) base.NavPage {
			if t.ID == "" {
				return p.list(cx)
			}
			return newDetail(p, cx, t).screen(cx)
		}),
		p.createForm(cx), p.install, p.confirm,
	}}
}

// reload loads the list again, and its counts of connectors.
func (p *page) reload() {
	p.counts.reset()
	p.tunnels.Refetch()
}

func (p *page) list(cx *core.Scope) base.NavPage {
	add := func(cx *core.Scope) core.Node {
		return ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
			p.name.Set("")
			p.creating.Set(true)
		}}
	}
	shown := func(get func() []Tunnel) func() []Tunnel {
		return func() []Tunnel {
			q := p.query.Get()
			return slices.DeleteFunc(slices.Clone(get()), func(t Tunnel) bool { return !kit.Matches(q, t.Name, t.ID) })
		}
	}
	body := kit.Async[[]Tunnel]{Resource: p.tunnels, IsEmpty: func(l []Tunnel) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Waypoints, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Tunnel) core.Node {
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Tunnel]{TestID: "tunnel", Label: locales.Title(cx), Rows: shown(get), Key: func(t Tunnel) string { return t.ID }, OnOpen: p.nav.Push,
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Tunnel]{
						{Title: locales.Name(cx), Flex: 3, Text: func(t Tunnel) string { return t.Name }},
						{Title: locales.Status(cx), Width: 96, Trailing: true, Cell: func(cx *core.Scope, row func() Tunnel) core.Node {
							return badge(cx, func() Status { return row().Status })
						}},
						{Title: locales.Connectors(cx), Width: 88, End: true, Wide: true, Cell: p.counts.cell},
						{Title: locales.Created(cx), Width: 120, Text: func(t Tunnel) string { return kit.Ago(cx, t.Created) }},
					}})
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "tunnels", Body: body, Actions: []core.Node{kit.Refresh(cx, p.tunnels.Loading, p.reload), add(cx)}}.Screen(cx)
}

func (p *page) createForm(cx *core.Scope) core.Node {
	var made Tunnel
	return kit.Form{Open: p.creating, Title: locales.Add(cx), Action: locales.Create(cx), TestID: "create-form",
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
			p.nav.Push(made)
			p.install.show(made.ID)
		}}
}

// badge is a tunnel's status in its colour.
func badge(cx *core.Scope, status func() Status) core.Node {
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Children: []core.Node{ui.Badge{TextFunc: func() string {
		switch s := status(); s {
		case Healthy:
			return locales.Healthy(cx)
		case Degraded:
			return locales.Degraded(cx)
		case Down:
			return locales.Down(cx)
		case Inactive:
			return locales.Inactive(cx)
		default:
			return string(s)
		}
	}, VariantFunc: func() ui.BadgeVariant {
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
}

func newCounter(p *page) *counter {
	return &counter{p: p, known: core.NewSignalFunc(p.cx, map[string]int{}, nil), asked: map[string]bool{}, slots: make(chan struct{}, 4)}
}

func (c *counter) reset() {
	clear(c.asked)
	c.known.Set(map[string]int{})
}

func (c *counter) cell(cx *core.Scope, row func() Tunnel) core.Node {
	cx.Effect(func() {
		if t := row(); t.Status.Connected() && t.Connectors == 0 {
			c.ask(t.ID)
		}
	})
	return core.Text{MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
		t := row()
		n := t.Connectors
		if n == 0 && t.Status.Connected() {
			var ok bool
			if n, ok = c.known.Get()[t.ID]; !ok {
				return ""
			}
		}
		return kit.Count(cx, float64(n))
	}}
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
