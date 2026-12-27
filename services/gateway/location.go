package gateway

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway/locales"
)

// Label is the location's name, or without one its ID.
func (l Location) Label() string { return cmp.Or(l.Name, l.ID) }

// endpointText is what an endpoint is called.
func endpointText(e Endpoint) string {
	switch e {
	case OverHTTPS:
		return "DNS over HTTPS"
	case OverTLS:
		return "DNS over TLS"
	case OverIPv4:
		return "IPv4"
	}
	return "IPv6"
}

// addresses are what to set a device to for e, with what tells them apart.
func (l Location) addresses(e Endpoint) []string {
	var list []string
	switch e {
	case OverHTTPS:
		list = []string{l.HTTPS()}
	case OverTLS:
		list = []string{l.TLS()}
	case OverIPv4:
		list = []string{l.IPv4, l.Backup}
	case OverIPv6:
		list = []string{l.IPv6}
	}
	return slices.DeleteFunc(list, func(a string) bool { return a == "" })
}

// locationsView is the table of the DNS locations.
func (p *page) locationsView(cx *core.Scope) core.Node {
	return kit.Async[[]Location]{Resource: p.locations, IsEmpty: func(l []Location) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.MapPin, Title: locales.NoLocations(cx), TestID: "no-locations"},
		Then: func(cx *core.Scope, get func() []Location) core.Node {
			texts := func(l Location) []string { return append([]string{l.Name, l.HTTPS(), l.IPv6}, l.Networks...) }
			ways := func(l Location) string {
				var on []string
				for _, e := range Endpoints {
					if l.Answers(e) {
						on = append(on, map[Endpoint]string{OverHTTPS: "DoH", OverTLS: "DoT", OverIPv4: "IPv4", OverIPv6: "IPv6"}[e])
					}
				}
				return strings.Join(on, ", ")
			}
			usual := func(l Location) string {
				if l.Default {
					return locales.Default(cx)
				}
				return ""
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterLocations(cx))),
				kit.Table[Location]{TestID: "location", Label: locales.Locations(cx), Rows: filtered(p, get, texts), Key: func(l Location) string { return l.ID }, OnOpen: func(l Location) { p.push(route{location: &l}) }, Empty: noMatch(cx),
					Columns: []kit.Column[Location]{
						{Title: locales.Name(cx), Flex: 2, Text: Location.Label},
						{Title: locales.Endpoints(cx), Flex: 2, Text: ways},
						{Title: locales.Networks(cx), Flex: 2, Mono: true, Wide: true, Text: func(l Location) string { return strings.Join(l.Networks, ", ") }},
						{Width: 72, Trailing: true, Text: usual, Cell: func(cx *core.Scope, row func() Location) core.Node {
							return core.Show{When: func() bool { return row().Default }, Then: func(cx *core.Scope) core.Node { return ui.Badge{Text: locales.Default(cx)} }}
						}},
					}})
		}}
}

// locationPage is a location's page, with the addresses to set devices to.
type locationPage struct {
	*page
	cx       *core.Scope
	key      int
	id       string
	location *core.Resource[Location]
	confirm  *kit.Confirm
}

func newLocationPage(p *page, cx *core.Scope, key int, l Location) *locationPage {
	return &locationPage{page: p, cx: cx, key: key, id: l.ID, confirm: kit.NewConfirm(cx), location: core.NewResourceWithValue(cx, l, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Location, error) {
		return p.client.Location(ctx, p.AccountID, l.ID)
	})}
}

func (d *locationPage) now() Location {
	l, _ := d.location.Get()
	return l
}

func (d *locationPage) screen(cx *core.Scope) base.NavPage {
	open := core.NewSignal(cx, false)
	actions := []core.Node{
		kit.Refresh(cx, d.location.Loading, d.location.Refetch),
		kit.More(open, locales.MoreFor(cx, core.Untracked(cx, d.now).Label()), kit.InDashboard(cx, kit.DashLocations.In(d.AccountID)),
			ui.MenuItem{Text: locales.DeleteLocation(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: d.remove}),
		ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: func() {
			l := core.Untracked(cx, d.now)
			d.push(route{edit: &l, saved: func(l Location) { kit.Settle(d.cx, d.location, l) }})
		}},
	}
	body := kit.Async[Location]{Resource: d.location, Then: func(cx *core.Scope, _ func() Location) core.Node { return d.sections(cx) }}
	return kit.Page{TitleFunc: func() string { return d.now().Label() }, Body: core.Group{body, d.confirm}, Back: func() { d.drop(d.key) }, TestID: "location-page", Actions: actions}.Screen(cx)
}

func (d *locationPage) remove() {
	name := core.Untracked(d.cx, d.now).Label()
	d.confirm.AskTyped(name, locales.DeleteTitle(d.page.cx, name), locales.DeleteLocationText(d.page.cx), kit.DeleteLabel(d.page.cx), func(ctx context.Context) error { return d.client.DeleteLocation(ctx, d.AccountID, d.id) }, func() {
		kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
		d.locations.Refetch()
		d.drop(d.key)
	})
}

func (d *locationPage) sections(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		l := d.now()
		var ways []core.Node
		for _, e := range Endpoints {
			if !l.Answers(e) {
				ways = append(ways, ui.FormRow{Title: endpointText(e), Value: func() string { return kit.OnOff(cx, false) }})
				continue
			}
			for i, a := range l.addresses(e) {
				title := endpointText(e)
				if i > 0 {
					title = locales.Backup(cx)
				}
				// Beside its title an address has no room on a phone.
				ways = append(ways, ui.FormRow{Title: title, Detail: a, DetailStyle: core.Style{FontFamily: ui.Mono}, Control: kit.CopyButton(cx, title, func() string { return a }), TestID: "address"})
			}
		}
		sections := []core.Node{ui.FormSection{Title: locales.Addresses(cx), Children: ways, TestID: "addresses"}}
		var networks []core.Node
		for _, n := range l.Networks {
			networks = append(networks, ui.FormRow{Title: n, TitleStyle: core.Style{FontFamily: ui.Mono}})
		}
		if len(networks) == 0 {
			networks = append(networks, ui.FormRow{Title: locales.NoNetworks(cx), TitleStyle: core.Style{Color: core.ColorTextMuted}, TestID: "no-networks"})
		}
		sections = append(sections, ui.FormSection{Title: locales.Networks(cx), Children: networks, TestID: "networks"},
			ui.FormSection{Children: []core.Node{
				ui.FormRow{Title: locales.DefaultLocation(cx), Value: func() string { return kit.OnOff(cx, l.Default) }},
				ui.FormRow{Title: locales.ClientSubnet(cx), Value: func() string { return kit.OnOff(cx, l.ClientSubnet) }},
				ui.FormRow{Title: locales.Updated(cx), Value: func() string { return kit.Time(cx, l.Updated) }},
			}})
		if list := l.Settings(); len(list) > 0 {
			sections = append(sections, ui.FormSection{Title: locales.Kept(cx), Children: []core.Node{core.View{Style: core.Style{Padding: core.Symmetric(8, 12)}, Children: []core.Node{
				core.Text{Content: settingLines(list), Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: "kept"}}}}})
		}
		return kit.Scroll(sections...)
	})
}

// locationForm is the page that adds and edits a location.
type locationForm struct {
	form
	old           Location
	saved         func(Location)
	name          *core.Signal[string]
	usual, subnet *core.Signal[bool]
	on            map[Endpoint]*core.Signal[bool]
	networks      *kit.Tags
}

func newLocationForm(p *page, cx *core.Scope, key int, l Location, saved func(Location)) *locationForm {
	title := locales.AddLocation(cx)
	if l.ID != "" {
		title = locales.EditLocation(cx)
	}
	f := &locationForm{form: newForm(p, cx, key, title, "location-form", p.locations.Refetch), old: l, saved: saved, name: core.NewSignal(cx, l.Name), usual: core.NewSignal(cx, l.Default), subnet: core.NewSignal(cx, l.ClientSubnet), on: map[Endpoint]*core.Signal[bool]{}, networks: kit.NewTags(cx, l.Networks, func(tags, before []string) []string { return cleaned(tags, before, cleanNetwork) })}
	for _, e := range Endpoints {
		f.on[e] = core.NewSignal(cx, l.Answers(e))
	}
	f.changed = func() bool { return !sameLocation(f.next(), f.old) }
	f.valid = func() bool { return f.next().Name != "" && f.bad(f.networks.Get()) == "" }
	f.save = f.request
	return f
}

func (f *locationForm) next() Location {
	l := f.old
	l.Name, l.Default, l.ClientSubnet, l.Networks, l.Off = typed(f.name.Get(), l.Name), f.usual.Get(), f.subnet.Get(), f.networks.Get(), nil
	for _, e := range Endpoints {
		if !f.on[e].Get() {
			l.Off = append(l.Off, e)
		}
	}
	return l
}

// cleanNetwork is a network as typed, and an address alone as the network of it.
func cleanNetwork(text string) string {
	text = strings.TrimSpace(input.Narrow(text))
	if a, err := netip.ParseAddr(text); err == nil {
		return netip.PrefixFrom(a, a.BitLen()).String()
	}
	if p, err := netip.ParsePrefix(text); err == nil {
		return p.Masked().String()
	}
	return text
}

// bad is the first of networks that is none, but for those the location already has.
func (f *locationForm) bad(networks []string) string {
	for _, n := range networks {
		if p, err := netip.ParsePrefix(n); (err != nil || !p.Addr().Is4()) && !slices.Contains(f.old.Networks, n) {
			return n
		}
	}
	return ""
}

func offSet(l Location) []string {
	var out []string
	for _, e := range l.Off {
		out = append(out, string(e))
	}
	return out
}

func sameLocation(a, b Location) bool {
	return a.Name == b.Name && a.Default == b.Default && a.ClientSubnet == b.ClientSubnet && sameSet(offSet(a), offSet(b)) && sameSet(a.Networks, b.Networks)
}

// mergeLocation puts into now what the form changed from old to next, and reports false when something of it was changed elsewhere too.
func mergeLocation(now *Location, old, next Location) bool {
	if !sameSet(next.Networks, old.Networks) && !sameSet(next.Networks, now.Networks) {
		if !sameSet(now.Networks, old.Networks) {
			return false
		}
		now.Networks = next.Networks
	}
	// Each endpoint is a switch of its own.
	for _, e := range Endpoints {
		if next.Answers(e) == old.Answers(e) || next.Answers(e) == now.Answers(e) {
			continue
		}
		now.Off = slices.DeleteFunc(slices.Clone(now.Off), func(o Endpoint) bool { return o == e })
		if !next.Answers(e) {
			now.Off = append(now.Off, e)
		}
	}
	return set(&now.Name, old.Name, next.Name) && set(&now.Default, old.Default, next.Default) && set(&now.ClientSubnet, old.ClientSubnet, next.ClientSubnet)
}

func (f *locationForm) request() (func(ctx context.Context) error, func()) {
	next, changed := core.Untracked(f.cx, f.next), locales.Changed(f.cx)
	var now Location
	return func(ctx context.Context) (err error) {
			if f.old.ID == "" {
				now, err = f.client.AddLocation(ctx, f.AccountID, next)
				return err
			}
			now, err = f.client.UpdateLocation(ctx, f.AccountID, f.old.ID, func(now *Location) error {
				if !mergeLocation(now, f.old, next) {
					return errors.New(changed)
				}
				return nil
			})
			return err
		}, func() {
			kit.Put(f.page.cx, f.locations, now, func(l Location) string { return l.ID })
			f.locations.Refetch()
			f.saved(now)
		}
}

func (f *locationForm) screen(cx *core.Scope) base.NavPage {
	ways := make([]core.Node, len(Endpoints))
	for i, e := range Endpoints {
		ways[i] = toggle(f.on[e], endpointText(e), "endpoint-"+string(e))
	}
	usual := core.Node(core.Group{})
	// There is always one, so it moves and never goes.
	if !f.old.Default {
		usual = toggle(f.usual, locales.DefaultLocation(cx), "location-default")
	}
	return f.form.screen(cx,
		kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", TestID: "location-name"}),
		kit.Field{Label: locales.Endpoints(cx), Control: core.VStack(core.Style{Gap: 10}, ways...)},
		kit.Field{Label: locales.Networks(cx), Control: core.VStack(core.Style{Gap: 6},
			f.networks.Input(ui.TagInput{Placeholder: "203.0.113.0/24", Label: locales.Networks(cx), TestID: "location-networks", Style: core.Style{Width: core.Pct(100)}, RemoveLabel: func(n string) string { return locales.Remove(cx, n) }}),
			core.Show{When: func() bool { return f.bad(f.networks.Entered()) != "" }, Then: func(cx *core.Scope) core.Node {
				return complaint(func() string { return locales.BadNetwork(cx, f.bad(f.networks.Entered())) }, "bad-network")
			}},
			core.Show{When: func() bool { return f.on[OverIPv4].Get() && len(f.networks.Get()) == 0 && !f.old.Dedicated }, Then: func(cx *core.Scope) core.Node {
				return core.Text{Content: locales.NeedNetwork(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "need-network"}
			}})},
		usual,
		toggle(f.subnet, locales.ClientSubnet(cx), "location-subnet"),
	)
}
