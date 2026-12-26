package vpc

import (
	"context"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vpc/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's Workers VPC services, and shows and edits each one. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the service with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the list without a service, else the service's own.
type route struct{ service Service }

// page is the view's state: the list, what names the tunnels and certificates of its services, and the dialog.
type page struct {
	View
	cx           *core.Scope
	client       *Client
	nav          *base.Nav[route]
	services     *core.Resource[[]Service]
	tunnels      *core.Resource[[]tunnels.Tunnel]
	certificates *core.Resource[[]Certificate]
	query        *core.Signal[string]
	confirm      *kit.Confirm
	form         *form
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx)}
	p.services = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Service, error) {
		return p.client.List(ctx, v.AccountID)
	})
	p.tunnels = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]tunnels.Tunnel, error) {
		return tunnels.NewClient(v.Session).List(ctx, v.AccountID)
	})
	p.certificates = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Certificate, error) {
		return p.client.Certificates(ctx, v.AccountID)
	})
	p.form = newForm(p)
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.services, func(s Service) route { return route{s} }), func(r route) kit.Item { return kit.Item{ID: r.service.ID, Name: r.service.Name} })
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		if r.service.ID != "" {
			return newDetail(p, cx, r.service).screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.form, p.confirm}}
}

func (p *page) refresh() {
	p.services.Refetch()
	p.named()
}

// named loads again what gives names to IDs.
func (p *page) named() {
	p.tunnels.Refetch()
	p.certificates.Refetch()
}

func (p *page) list(cx *core.Scope) base.NavPage {
	add := kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
		p.form.open(Service{Kind: HTTP}, p.services.Refetch, func(s Service) { p.nav.Push(route{s}) })
	}})
	body := kit.Async[[]Service]{Resource: p.services, IsEmpty: func(l []Service) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.EthernetPort, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Service) core.Node {
			shown := func() []Service {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(s Service) bool {
					return !kit.Matches(q, s.Name, s.ID, s.Address(), p.tunnel(s.Host.TunnelID))
				})
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Service]{TestID: "service", Label: locales.Title(cx), Rows: shown, Key: func(s Service) string { return s.ID }, OnOpen: func(s Service) { p.nav.Push(route{s}) },
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Service]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(s Service) string { return s.Name }), Text: func(s Service) string { return s.Name }},
						{Title: locales.Host(cx), Flex: 3, Mono: true, Compare: kit.ByText(Service.Address), Text: Service.Address},
						{Title: locales.Tunnel(cx), Flex: 2, Wide: true, Text: func(s Service) string { return p.tunnel(s.Host.TunnelID) }},
						{Title: locales.Kind(cx), Width: 104, Trailing: true, Text: kindText},
					}})
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "vpc", Body: body, Actions: []core.Node{kit.Refresh(cx, p.services.Loading, p.refresh), kit.DashboardMenu(cx, kit.DashVPC.In(p.AccountID)), add}}.Screen(cx)
}

// tunnel is a tunnel's name, or its ID when the token may not read tunnels or the tunnel is gone.
func (p *page) tunnel(id string) string {
	list, _ := p.tunnels.Get()
	if i := slices.IndexFunc(list, func(t tunnels.Tunnel) bool { return t.ID == id }); i >= 0 {
		return list[i].Name
	}
	return id
}

// certificate is a certificate's name, or its ID.
func (p *page) certificate(id string) string {
	list, _ := p.certificates.Get()
	if i := slices.IndexFunc(list, func(c Certificate) bool { return c.ID == id }); i >= 0 && list[i].Name != "" {
		return list[i].Name
	}
	return id
}

// kindText is what a service speaks, as far as Cloudflare is told.
func kindText(s Service) string {
	switch {
	case s.Protocol != "":
		return protocolText(s.Protocol)
	case s.Kind == HTTP:
		return "HTTP"
	case s.Kind == TCP:
		return "TCP"
	}
	return string(s.Kind)
}

func protocolText(protocol string) string {
	switch protocol {
	case Postgres:
		return "PostgreSQL"
	case MySQL:
		return "MySQL"
	}
	return protocol
}

func modeText(cx *core.Scope, m Mode) string {
	switch m {
	case VerifyFull, "":
		return locales.VerifyFull(cx)
	case VerifyCA:
		return locales.VerifyCa(cx)
	case VerifyNone:
		return locales.VerifyNone(cx)
	}
	return string(m)
}

// detail is a service's page.
type detail struct {
	*page
	cx      *core.Scope
	id      string
	service *core.Resource[Service]
}

func newDetail(p *page, cx *core.Scope, s Service) *detail {
	d := &detail{page: p, cx: cx, id: s.ID}
	d.service = core.NewResourceWithValue(cx, s, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Service, error) {
		return p.client.Get(ctx, p.AccountID, d.id)
	})
	return d
}

func (d *detail) now() Service {
	s, _ := d.service.Get()
	return s
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	edit := ui.Button{Text: locales.EditShort(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: func() {
		d.form.open(core.Untracked(cx, d.now), func() { d.service.Refetch(); d.services.Refetch() }, func(s Service) {
			kit.Settle(d.cx, d.service, s)
			kit.Notify(d.cx, locales.Saved(d.cx))
		})
	}}
	refresh := func() { d.service.Refetch(); d.named() }
	return kit.Page{TitleFunc: func() string { return d.now().Name }, Back: func() { d.nav.Pop(1) }, TestID: "service-page",
		Body:    kit.Async[Service]{Resource: d.service, Then: func(cx *core.Scope, get func() Service) core.Node { return d.sections(cx, get) }},
		Actions: []core.Node{kit.Refresh(cx, d.service.Loading, refresh), d.menu(cx), edit}}.Screen(cx)
}

func (d *detail) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return kit.More(open, locales.More(cx), kit.InDashboard(cx, kit.DashVPC.In(d.AccountID)),
		ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
			name := core.Untracked(cx, d.now).Name
			d.confirm.Ask(locales.DeleteTitle(d.cx, name), locales.DeleteText(d.cx), kit.DeleteLabel(d.cx), func(ctx context.Context) error { return d.client.Delete(ctx, d.AccountID, d.id) }, func() {
				kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
				d.services.Refetch()
				d.nav.Remove(func(r route) bool { return r.service.ID == d.id })
			})
		}})
}

func (d *detail) sections(cx *core.Scope, get func() Service) core.Node {
	when := func(has func(s Service) bool, row core.Node) core.Node {
		return core.Show{When: func() bool { return has(get()) }, Then: func(*core.Scope) core.Node { return row }}
	}
	port := func(title string, of func(s Service) int) core.Node {
		return when(func(s Service) bool { return of(s) > 0 }, ui.FormRow{Title: title, Value: func() string { return strconv.Itoa(of(get())) }})
	}
	return kit.Scroll(
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Kind(cx), Value: func() string { return kindText(get()) }},
			kit.Value(cx, locales.Host(cx), func() string { return get().Host.String() }),
			when(func(s Service) bool { return s.Kind == HTTP && s.HTTPPort == 0 && s.HTTPSPort == 0 }, ui.FormRow{Title: locales.Ports(cx), Value: func() string { return "80, 443" }}),
			port(locales.HttpPort(cx), func(s Service) int { return s.HTTPPort }),
			port(locales.HttpsPort(cx), func(s Service) int { return s.HTTPSPort }),
			port(locales.Port(cx), func(s Service) int { return s.TCPPort }),
		}},
		ui.FormSection{Title: locales.Network(cx), Children: []core.Node{
			kit.Value(cx, locales.Tunnel(cx), func() string { return d.tunnel(get().Host.TunnelID) }),
			when(func(s Service) bool { return s.Host.Name != "" }, ui.FormRow{Title: locales.Resolvers(cx), DetailFunc: func() string { return resolversText(cx, get().Host) }}),
		}},
		ui.FormSection{Title: "TLS", Children: []core.Node{
			ui.FormRow{Title: locales.Verification(cx), TestID: "verification", Value: func() string { return modeText(cx, get().TLS.Mode) }},
			when(func(s Service) bool { return s.TLS.CA != "" }, ui.FormRow{Title: locales.Ca(cx), Value: func() string { return d.certificate(get().TLS.CA) }}),
			when(func(s Service) bool { return s.TLS.Client != "" }, ui.FormRow{Title: locales.ClientCertificate(cx), Value: func() string { return d.certificate(get().TLS.Client) }}),
		}},
		ui.FormSection{Children: []core.Node{
			kit.Value(cx, locales.Id(cx), func() string { return get().ID }),
			ui.FormRow{Title: locales.Created(cx), Value: func() string { return kit.Time(cx, get().Created) }},
			ui.FormRow{Title: locales.Changed(cx), Value: func() string { return kit.Time(cx, get().Updated) }},
		}})
}
