package workers

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// dispatchList is the page of the account's dispatch namespaces.
func (p *page) dispatchList(cx *core.Scope) base.NavPage {
	open, name, trusted := core.NewSignal(cx, false), core.NewSignal(cx, ""), core.NewSignal(cx, false)
	typed := func() string { return strings.TrimSpace(name.Get()) }
	return kit.Page{Title: locales.DispatchNamespaces(cx), Back: func() { p.nav.Pop(1) }, TestID: "dispatch",
		Actions: []core.Node{kit.Refresh(cx, p.dispatch.Loading, p.dispatch.Refetch), kit.DashboardMenu(cx, kit.DashWorkers.In(p.AccountID)), kit.New(ui.Button{Text: locales.AddShort(cx), Label: locales.AddNamespace(cx), Icon: lucide.Plus, TestID: "add-namespace", OnPress: func() {
			name.Set("")
			trusted.Set(false)
			open.Set(true)
		}})},
		Body: core.Group{kit.Async[[]DispatchNamespace]{Resource: p.dispatch, IsEmpty: func(l []DispatchNamespace) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.Boxes, Title: locales.NoNamespaces(cx), TestID: "no-namespaces"}, Then: func(cx *core.Scope, get func() []DispatchNamespace) core.Node {
				return kit.Table[DispatchNamespace]{TestID: "namespace", Label: locales.DispatchNamespaces(cx), Rows: get, Key: func(n DispatchNamespace) string { return n.Name }, OnOpen: func(n DispatchNamespace) { p.nav.Push(route{namespace: n.Name}) },
					Columns: []kit.Column[DispatchNamespace]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(n DispatchNamespace) string { return n.Name }), Text: func(n DispatchNamespace) string { return n.Name }},
						{Title: locales.Title(cx), Width: 110, Text: func(n DispatchNamespace) string { return locales.ScriptCount(cx, n.Scripts) }},
						{Title: locales.Modified(cx), Width: 110, Compare: kit.ByTime(func(n DispatchNamespace) time.Time { return n.Modified }), Text: func(n DispatchNamespace) string { return kit.Ago(cx, n.Modified) }},
						{Title: locales.Trust(cx), Width: 100, Trailing: true, Text: func(n DispatchNamespace) string {
							if n.Trusted {
								return locales.Trusted(cx)
							}
							return locales.Untrusted(cx)
						}},
					}}
			}},
			kit.Form{Open: open, Title: locales.AddNamespace(cx), Action: locales.Create(cx), TestID: "namespace-form", Reload: p.dispatch.Refetch,
				Fields: []core.Node{
					kit.TextField(locales.Name(cx), name, ui.Input{Placeholder: "customers", AutoFocus: true, TestID: "namespace-name"}),
					ui.FormSection{Children: []core.Node{ui.FormRow{Title: locales.TrustedScripts(cx), Detail: locales.TrustedText(cx), Control: ui.Switch{Label: locales.TrustedScripts(cx), Checked: trusted.Get, OnChange: trusted.Set, TestID: "namespace-trusted"}}}},
				},
				Valid: func() bool { return typed() != "" },
				Submit: func() func(ctx context.Context) error {
					name, trusted := core.Untracked(cx, typed), trusted.GetUntracked()
					return func(ctx context.Context) error {
						_, err := p.client.CreateDispatchNamespace(ctx, p.AccountID, name, trusted)
						return err
					}
				},
				Done: func() {
					kit.Notify(p.cx, locales.NamespaceCreated(p.cx))
					p.dispatch.Refetch()
				}},
		},
	}.Screen(cx)
}

// dispatched is the page of the scripts in a dispatch namespace.
func (p *page) dispatched(cx *core.Scope, namespace string) base.NavPage {
	confirm, query := kit.NewConfirm(cx), core.NewSignal(cx, "")
	scripts := kit.NewResource(cx, p.Session, p.AccountID+"/"+namespace, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]DispatchScript, error) {
		return p.client.DispatchScripts(ctx, p.AccountID, namespace)
	})
	remove := func() {
		confirm.AskTyped(namespace, locales.DeleteTitle(cx, namespace), locales.DeleteNamespaceText(cx), kit.DeleteLabel(cx), func(ctx context.Context) error {
			return p.client.DeleteDispatchNamespace(ctx, p.AccountID, namespace)
		}, func() {
			kit.Notify(p.cx, locales.NamespaceDeleted(p.cx))
			p.dispatch.Refetch()
			p.nav.Remove(func(r route) bool { return r.namespace == namespace })
		})
	}
	removeScript := func(name string) {
		confirm.AskTyped(name, locales.DeleteTitle(cx, name), locales.DeleteDispatchedText(cx), kit.DeleteLabel(cx), func(ctx context.Context) error {
			return p.client.DeleteDispatchScript(ctx, p.AccountID, namespace, name)
		}, func() {
			kit.Notify(p.cx, locales.Deleted(p.cx))
			scripts.Refetch()
			p.dispatch.Refetch()
		})
	}
	return kit.Page{Title: namespace, Back: func() { p.nav.Pop(1) }, TestID: "namespace-page",
		Actions: []core.Node{kit.Refresh(cx, scripts.Loading, scripts.Refetch), kit.MoreWhile(locales.More(cx), kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashWorkers.In(p.AccountID))},
			// Cloudflare deletes only an empty one.
			kit.Choice{When: func() bool { l, ok := scripts.Get(); return ok && len(l) == 0 }, Item: ui.MenuItem{Text: locales.DeleteNamespace(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-namespace", OnSelect: remove}},
			kit.Choice{When: func() bool { l, ok := scripts.Get(); return !ok || len(l) > 0 }, Item: ui.MenuItem{Text: locales.DeleteNamespaceFull(cx), Icon: lucide.Trash, Disabled: func() bool { return true }, TestID: "delete-namespace-full"}})},
		Body: core.Group{kit.Async[[]DispatchScript]{Resource: scripts, IsEmpty: func(l []DispatchScript) bool { return len(l) == 0 },
			Empty: kit.Blank{Icon: lucide.Zap, Title: locales.None(cx), TestID: "no-dispatched"}, Then: func(cx *core.Scope, get func() []DispatchScript) core.Node {
				shown := func() []DispatchScript {
					q := query.Get()
					return slices.DeleteFunc(slices.Clone(get()), func(s DispatchScript) bool { return !kit.Matches(q, s.Name) })
				}
				return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, query, locales.Search(cx))),
					kit.Table[DispatchScript]{TestID: "dispatched", Label: namespace, Rows: shown, Key: func(s DispatchScript) string { return s.Name }, Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
						Acts: func(s DispatchScript) []kit.Act {
							return []kit.Act{{Label: locales.DeleteNamed(cx, s.Name), Do: func() { removeScript(s.Name) }}}
						},
						Columns: []kit.Column[DispatchScript]{
							{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(s DispatchScript) string { return s.Name }), Text: func(s DispatchScript) string { return s.Name }},
							{Title: locales.Modified(cx), Width: 110, Compare: kit.ByTime(func(s DispatchScript) time.Time { return s.Modified }), Text: func(s DispatchScript) string { return kit.Ago(cx, s.Modified) }},
							{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() DispatchScript) core.Node {
								return ui.IconButton{Icon: lucide.Trash, LabelFunc: func() string { return locales.DeleteNamed(cx, row().Name) }, TestID: "delete-dispatched", OnPress: func() { removeScript(core.Untracked(cx, row).Name) }}
							}},
						}})
			}}, confirm},
	}.Screen(cx)
}
