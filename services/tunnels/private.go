package tunnels

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels/locales"
)

// What a private route leads to.
const (
	toNetwork  = "network"
	toHostname = "hostname"
)

// privateRoutes is the tab of the private networks and hostnames a tunnel leads to, and the dialog that adds and edits one.
type privateRoutes struct {
	d *detail
	// wanted turns true as the tab first opens, which is when the routes load.
	wanted *core.Signal[bool]
	list   *core.Resource[[]PrivateRoute]

	open *core.Signal[bool]
	// old is the route the dialog edits, without an ID for a new one.
	old                                       *core.Signal[PrivateRoute]
	kind, network, virtual, hostname, comment *core.Signal[string]
	// under is whether the route takes the names under its hostname too.
	under *core.Signal[bool]
}

func newPrivateRoutes(d *detail) *privateRoutes {
	text := func() *core.Signal[string] { return core.NewSignal(d.cx, "") }
	r := &privateRoutes{d: d, wanted: core.NewSignal(d.cx, false), open: core.NewSignal(d.cx, false), old: core.NewSignal(d.cx, PrivateRoute{}), kind: text(), network: text(), virtual: text(), hostname: text(), comment: text(), under: core.NewSignal(d.cx, false)}
	r.list = core.NewResource(d.cx, func() (struct{}, bool) { return struct{}{}, r.wanted.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]PrivateRoute, error) {
		return d.client.PrivateRoutes(ctx, d.AccountID, d.id)
	})
	return r
}

// name is what r leads to.
func (r PrivateRoute) name() string { return cmp.Or(r.Hostname, r.Network) }

// called is what tells route from the tunnel's others: the same addresses may be in several virtual networks.
func (r *privateRoutes) called(route PrivateRoute) string {
	list, _ := r.list.Get()
	if route.VirtualNetwork != "" && slices.ContainsFunc(list, func(o PrivateRoute) bool { return o.ID != route.ID && o.name() == route.name() }) {
		return route.name() + " (" + route.VirtualNetwork + ")"
	}
	return route.name()
}

// edit opens the dialog on route, a new one without an ID.
func (r *privateRoutes) edit(route PrivateRoute) {
	r.old.Set(route)
	r.kind.Set(toNetwork)
	if route.Hostname != "" {
		r.kind.Set(toHostname)
	}
	r.network.Set(route.Network)
	r.virtual.Set(route.VirtualNetworkID)
	r.hostname.Set(route.Hostname)
	r.under.Set(!route.Exact)
	r.comment.Set(route.Comment)
	r.d.wantNetworks()
	r.open.Set(true)
}

// result is the route the fields describe.
func (r *privateRoutes) result() PrivateRoute {
	route := r.old.Get()
	route.Comment = strings.TrimSpace(r.comment.Get())
	if r.kind.Get() == toHostname {
		route.Exact = !r.under.Get()
		if name := r.hostname.Get(); name != route.Hostname {
			route.Hostname = input.Host(name)
		}
		return route
	}
	route.VirtualNetworkID = r.chosen()
	if text := r.network.Get(); text != route.Network {
		route.Network, _ = networkOf(text)
	}
	return route
}

// chosen is the virtual network picked, the default one until the user picks.
func (r *privateRoutes) chosen() string {
	if id := r.virtual.Get(); id != "" {
		return id
	}
	list, _ := r.d.networks.Get()
	for _, n := range list {
		if n.Default {
			return n.ID
		}
	}
	return ""
}

// unread reports whether the network's field holds what is no range of addresses.
func (r *privateRoutes) unread() bool {
	text := r.network.Get()
	_, ok := networkOf(text)
	return text != "" && !ok
}

func (r *privateRoutes) valid() bool {
	next := r.result()
	if next == r.old.Get() {
		return false
	}
	if r.kind.Get() == toNetwork {
		return next.Network != "" && !r.unread()
	}
	name := next.Hostname
	if !next.Exact {
		// With its subdomains, a name may have a wildcard in place of one whole part.
		parts := strings.Split(name, ".")
		if i := slices.Index(parts, "*"); i >= 0 {
			name = strings.Join(slices.Delete(parts, i, i+1), ".")
		}
	}
	_, notAddress := netip.ParseAddr(name)
	return name != "" && notAddress != nil && !strings.ContainsAny(name, " */:") && !hasPath(r.hostname.Get())
}

func (r *privateRoutes) submit() func(ctx context.Context) error {
	d := r.d
	old, next := r.old.GetUntracked(), core.Untracked(d.cx, r.result)
	return func(ctx context.Context) error {
		if old.ID != "" {
			return d.client.ChangePrivateRoute(ctx, d.AccountID, old, next)
		}
		_, err := d.client.AddPrivateRoute(ctx, d.AccountID, d.id, next)
		return err
	}
}

func (r *privateRoutes) remove(route PrivateRoute) {
	d := r.d
	d.confirm.Ask(locales.DeleteTitle(d.cx, core.Untracked(d.cx, func() string { return r.called(route) })), locales.RouteDeleteText(d.cx, core.Untracked(d.cx, d.name)), kit.DeleteLabel(d.cx),
		func(ctx context.Context) error { return d.client.DeletePrivateRoute(ctx, d.AccountID, route) }, func() {
			kit.Notify(d.cx, locales.RouteDeleted(d.cx))
			r.list.Refetch()
		})
}

// Render implements core.Node.
func (r *privateRoutes) Render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		d, old := r.d, r.old.Get()
		form := kit.Form{Open: r.open, Title: locales.AddRoute(cx), TestID: "route-form", Valid: r.valid, Submit: r.submit, Reload: r.list.Refetch,
			Done: func() {
				kit.Notify(d.cx, locales.RouteSaved(d.cx))
				r.list.Refetch()
			}}
		if old.ID == "" {
			form.Fields = append(form.Fields, ui.Tabs[string]{Label: locales.RouteTo(cx), Variant: ui.TabsSegmented, Equal: true, Value: r.kind.Get, OnChange: r.kind.Set, TestID: "route-kind",
				Options: []ui.Option[string]{{Value: toNetwork, Label: locales.Network(cx), TestID: "route-to-network"}, {Value: toHostname, Label: locales.Hostname(cx), TestID: "route-to-hostname"}}})
		} else {
			form.Title = locales.EditRoute(cx)
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "route-delete", OnPress: func() {
				r.open.Set(false)
				r.remove(old)
			}}
		}
		form.Fields = append(form.Fields, core.Show{When: func() bool { return r.kind.Get() == toHostname },
			Then: func(cx *core.Scope) core.Node {
				return core.VStack(core.Style{Gap: 12},
					kit.TextField(locales.Hostname(cx), r.hostname, ui.Input{Placeholder: "wiki.corp.example", AutoFocus: old.ID == "", MaxLength: 255, TestID: "route-hostname"}),
					switched(locales.Subdomains(cx), r.under, "route-subdomains"))
			},
			Else: func(cx *core.Scope) core.Node {
				network := kit.TextField(locales.Network(cx), r.network, ui.Input{Placeholder: "10.20.0.0/16", AutoFocus: old.ID == "", Invalid: r.unread, TestID: "route-network"})
				network.Rule = locales.NetworkRule(cx)
				return core.VStack(core.Style{Gap: 12}, network, r.picker(cx))
			}},
			kit.TextField(locales.Comment(cx), r.comment, ui.Input{MaxLength: 100, TestID: "route-comment"}))
		return form
	})
}

// picker offers the account's virtual networks, once there is more than the default one.
func (r *privateRoutes) picker(cx *core.Scope) core.Node {
	d := r.d
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if err := d.networks.Err(); err != nil {
			return core.Text{Content: locales.NetworksFailed(cx, kit.Explain(cx, err)), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "route-no-networks"}
		}
		list, _ := d.networks.Get()
		if len(list) < 2 {
			return core.Group{}
		}
		options := make([]ui.Option[string], 0, len(list))
		for _, n := range list {
			options = append(options, ui.Option[string]{Value: n.ID, Label: n.Name})
		}
		label := locales.VirtualNetwork(cx)
		return kit.Field{Label: label, Control: ui.Select[string]{Options: options, Value: r.chosen, OnChange: r.virtual.Set, Label: label, Style: core.Style{Width: core.Pct(100)}, TestID: "route-virtual"}}
	})
}

// table is the tab.
func (r *privateRoutes) table(cx *core.Scope) core.Node {
	// Names under a hostname go with it, which its row says.
	scope := func(route PrivateRoute) string {
		if route.Hostname == "" || route.Exact {
			return ""
		}
		return locales.AndSubdomains(cx)
	}
	name := func(route PrivateRoute) string { return strings.TrimSpace(route.name() + " " + scope(route)) }
	return kit.Async[[]PrivateRoute]{Resource: r.list, IsEmpty: func(l []PrivateRoute) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Network, Title: locales.NoRoutes(cx), TestID: "no-routes"},
		Then: func(cx *core.Scope, get func() []PrivateRoute) core.Node {
			return kit.Table[PrivateRoute]{TestID: "route", Label: locales.PrivateRoutes(cx), Rows: get, Key: func(route PrivateRoute) string { return route.ID }, OnOpen: r.edit, Name: name,
				Acts: func(route PrivateRoute) []kit.Act {
					return kit.Acts(r.items(cx, func() PrivateRoute { return route })...)
				},
				Columns: []kit.Column[PrivateRoute]{
					{Title: locales.RouteTo(cx), Flex: 2, Text: name, Cell: func(cx *core.Scope, row func() PrivateRoute) core.Node {
						return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)},
							core.Text{ContentFunc: func() string { return row().name() }, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
							core.Text{ContentFunc: func() string { return scope(row()) }, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(10), MinWidth: core.Pt(0)})})
					}},
					{Title: locales.VirtualNetwork(cx), Flex: 1, Text: func(route PrivateRoute) string { return route.VirtualNetwork }},
					{Title: locales.Comment(cx), Flex: 1, Text: func(route PrivateRoute) string { return route.Comment }},
					{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() PrivateRoute) core.Node {
						return rowMenu(cx, "route-menu", func() string { return r.called(row()) }, r.items(cx, row)...)
					}},
				}}
		}}
}

// items is what the menu of row does.
func (r *privateRoutes) items(cx *core.Scope, row func() PrivateRoute) []core.Node {
	now := func() PrivateRoute { return core.Untracked(cx, row) }
	return []core.Node{
		ui.MenuItem{Text: locales.Edit(cx), Icon: lucide.Pencil, OnSelect: func() { r.edit(now()) }, TestID: "route-edit"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: func() { r.remove(now()) }, TestID: "route-remove"},
	}
}
