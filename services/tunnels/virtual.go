package tunnels

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels/locales"
)

// virtualNetworks is the page of the account's virtual networks, and the dialog that adds and edits one.
type virtualNetworks struct {
	*page
	cx   *core.Scope
	open *core.Signal[bool]
	// old is the virtual network the dialog edits, without an ID for a new one.
	old              *core.Signal[VirtualNetwork]
	newName, comment *core.Signal[string]
	first            *core.Signal[bool]
}

func newVirtualNetworks(p *page, cx *core.Scope) *virtualNetworks {
	p.wantNetworks()
	return &virtualNetworks{page: p, cx: cx, open: core.NewSignal(cx, false), old: core.NewSignal(cx, VirtualNetwork{}), newName: core.NewSignal(cx, ""), comment: core.NewSignal(cx, ""), first: core.NewSignal(cx, false)}
}

// edit opens the dialog on n, a new virtual network without an ID.
func (v *virtualNetworks) edit(n VirtualNetwork) {
	v.old.Set(n)
	v.newName.Set(n.Name)
	v.comment.Set(n.Comment)
	v.first.Set(n.Default)
	v.open.Set(true)
}

// result is the virtual network the fields describe.
func (v *virtualNetworks) result() VirtualNetwork {
	n := v.old.Get()
	n.Name, n.Comment, n.Default = strings.TrimSpace(v.newName.Get()), strings.TrimSpace(v.comment.Get()), v.first.Get()
	return n
}

func (v *virtualNetworks) remove(n VirtualNetwork) {
	v.confirm.Ask(locales.DeleteTitle(v.cx, n.Name), locales.VirtualDeleteText(v.cx), kit.DeleteLabel(v.cx),
		func(ctx context.Context) error { return v.client.DeleteVirtualNetwork(ctx, v.AccountID, n.ID) }, func() {
			kit.Notify(v.page.cx, locales.VirtualDeleted(v.page.cx))
			v.networks.Refetch()
		})
}

func (v *virtualNetworks) screen(cx *core.Scope) base.NavPage {
	body := kit.Async[[]VirtualNetwork]{Resource: v.networks, IsEmpty: func(l []VirtualNetwork) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Network, Title: locales.NoVirtualNetworks(cx), TestID: "no-virtual"},
		Then: func(cx *core.Scope, get func() []VirtualNetwork) core.Node {
			return kit.Table[VirtualNetwork]{TestID: "virtual", Label: locales.VirtualNetworks(cx), Rows: get, Key: func(n VirtualNetwork) string { return n.ID }, OnOpen: v.edit,
				Name: func(n VirtualNetwork) string { return n.Name },
				Acts: func(n VirtualNetwork) []kit.Act { return kit.Acts(v.items(cx, func() VirtualNetwork { return n })...) },
				Columns: []kit.Column[VirtualNetwork]{
					{Title: locales.Name(cx), Flex: 2, Text: func(n VirtualNetwork) string { return n.Name }},
					{Title: locales.Comment(cx), Flex: 2, Text: func(n VirtualNetwork) string { return n.Comment }},
					{Title: locales.Created(cx), Width: 120, Wide: true, Text: func(n VirtualNetwork) string { return kit.Ago(cx, n.Created) }},
					{Width: 80, Trailing: true, Text: func(n VirtualNetwork) string {
						if n.Default {
							return locales.Default(cx)
						}
						return ""
					}, Cell: func(cx *core.Scope, row func() VirtualNetwork) core.Node {
						return core.Show{When: func() bool { return row().Default }, Then: func(cx *core.Scope) core.Node {
							return core.View{Children: []core.Node{ui.Badge{Text: locales.Default(cx)}}}
						}}
					}},
					{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() VirtualNetwork) core.Node {
						return rowMenu(cx, "virtual-menu", func() string { return row().Name }, v.items(cx, row)...)
					}},
				}}
		}}
	add := ui.Button{Text: locales.AddVirtual(cx), Icon: lucide.Plus, TestID: "add-virtual", OnPress: func() { v.edit(VirtualNetwork{}) }}
	return kit.Page{Title: locales.VirtualNetworks(cx), TestID: "virtual-page", Back: func() { v.nav.Pop(1) }, Body: core.Group{body, v.form(cx)},
		Actions: []core.Node{kit.Refresh(cx, v.networks.Loading, v.networks.Refetch), add}}.Screen(cx)
}

// items is what the menu of row does.
func (v *virtualNetworks) items(cx *core.Scope, row func() VirtualNetwork) []core.Node {
	now := func() VirtualNetwork { return core.Untracked(cx, row) }
	return []core.Node{
		ui.MenuItem{Text: locales.Edit(cx), Icon: lucide.Pencil, OnSelect: func() { v.edit(now()) }, TestID: "virtual-edit"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: func() { v.remove(now()) }, TestID: "virtual-remove"},
	}
}

func (v *virtualNetworks) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := v.old.Get()
		form := kit.Form{Open: v.open, Title: locales.AddVirtual(cx), TestID: "virtual-form", Reload: v.networks.Refetch,
			Valid: func() bool { n := v.result(); return n.Name != "" && n != old },
			Submit: func() func(ctx context.Context) error {
				next := core.Untracked(v.cx, v.result)
				return func(ctx context.Context) error {
					if old.ID != "" {
						return v.client.ChangeVirtualNetwork(ctx, v.AccountID, old, next)
					}
					_, err := v.client.AddVirtualNetwork(ctx, v.AccountID, next)
					return err
				}
			},
			Done: func() {
				kit.Notify(v.page.cx, locales.VirtualSaved(v.page.cx))
				v.networks.Refetch()
			}}
		if old.ID != "" {
			form.Title = locales.EditVirtual(cx)
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "virtual-delete", OnPress: func() {
				v.open.Set(false)
				v.remove(old)
			}}
		}
		form.Fields = []core.Node{
			kit.TextField(locales.Name(cx), v.newName, ui.Input{Placeholder: "staging", AutoFocus: old.ID == "", MaxLength: 256, TestID: "virtual-name"}),
			kit.TextField(locales.Comment(cx), v.comment, ui.Input{MaxLength: 256, TestID: "virtual-comment"}),
		}
		if !old.Default {
			// The default one only stops being it as another becomes it.
			form.Fields = append(form.Fields, switched(locales.MakeDefault(cx), v.first, "virtual-default"))
		}
		return form
	})
}
