package realtime

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/realtime/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's SFU applications and TURN keys, makes, renames and deletes them. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the application or TURN key with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// kind is one of the two sorts of Item: how the client reaches them, what the view calls them, and those that are there.
type kind struct {
	// id is the kind's tab, and what its rows are called by in tests.
	id                                     string
	add, edit, none, filter, drop, meaning func(cx *core.Scope) string
	icon                                   func() *core.SVG
	dashboard                              kit.Place

	list   func(ctx context.Context, accountID string) ([]Item, error)
	create func(ctx context.Context, accountID, name string) (Made, error)
	rename func(ctx context.Context, accountID, id, name string) error
	remove func(ctx context.Context, accountID, id string) error

	// wanted has items load, once the tab was open or something of it is looked for.
	wanted *core.Signal[bool]
	items  *core.Resource[[]Item]
	query  *core.Signal[string]
}

// route is a page over the list, that of an item of kind; the zero route is the list. key tells the pages apart.
type route struct {
	key  int
	kind *kind
	item Item
}

// page is what the view's pages share.
type page struct {
	View
	cx         *core.Scope
	nav        *base.Nav[route]
	keys       int
	apps, turn *kind
	tab        *core.Signal[string]
	confirm    *kit.Confirm

	// The dialog names editing, which has no ID for a new one, among those of naming.
	open    *core.Signal[bool]
	naming  *core.Signal[*kind]
	editing *core.Signal[Item]
	name    *core.Signal[string]

	// made is what the dialog with the new secret shows while showing is on, and is empty after.
	made    *core.Signal[Made]
	showing *core.Signal[bool]
}

func (v View) build(cx *core.Scope) core.Node {
	c := NewClient(v.Session)
	p := &page{View: v, cx: cx, nav: base.NewNav(cx, route{}), confirm: kit.NewConfirm(cx), open: core.NewSignal(cx, false), editing: core.NewSignal(cx, Item{}), name: core.NewSignal(cx, ""), made: core.NewSignal(cx, Made{}), showing: core.NewSignal(cx, false),
		apps: &kind{id: "app", add: locales.CreateApp, edit: locales.RenameApp, none: locales.NoApps, filter: locales.FilterApps, drop: locales.DeleteApp, meaning: locales.DeleteAppText, icon: lucide.Video, dashboard: kit.DashSFU,
			list: c.Apps, create: c.CreateApp, rename: c.RenameApp, remove: c.DeleteApp},
		turn: &kind{id: "key", add: locales.CreateKey, edit: locales.RenameKey, none: locales.NoKeys, filter: locales.FilterKeys, drop: locales.DeleteKey, meaning: locales.DeleteKeyText, icon: lucide.KeyRound, dashboard: kit.DashTURN,
			list: c.TURNKeys, create: c.CreateTURNKey, rename: c.RenameTURNKey, remove: c.DeleteTURNKey}}
	p.tab, p.naming = core.NewSignal(cx, p.apps.id), core.NewSignal(cx, p.apps)
	for _, k := range []*kind{p.apps, p.turn} {
		k.query, k.wanted = core.NewSignal(cx, ""), core.NewSignal(cx, false)
		core.Watch(cx, p.tab.Get, func(tab string) {
			if tab == k.id {
				k.wanted.Set(true)
			}
		})
		k.items = kit.NewResource(cx, v.Session, v.AccountID+"/"+k.id, func() (struct{}, bool) { return struct{}{}, k.wanted.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Item, error) {
			return k.list(ctx, v.AccountID)
		})
	}
	at := kit.Arrive(cx, v.Item)
	// Looking for all there are would load what no tab asked for yet.
	at.Lists = nil
	kit.Follow(cx, at, p.nav, func() ([]route, bool, error) { return p.find(at.Item) }, func(r route) kit.Item { return kit.Item{ID: r.item.ID, Name: called(r.item)} }, p.push)
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		if r.kind == nil {
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.screen(cx)
		}
		return p.detail(cx, r)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.form(cx), p.secret(cx), p.confirm}}
}

// find looks for the item called id among the applications, then among the TURN keys, whose tab then shows.
func (p *page) find(id string) (all []route, known bool, err error) {
	if p.apps.items.Loading() {
		return nil, false, nil
	}
	is := func(r route) bool { return r.item.ID == id || called(r.item) == id }
	if all = p.apps.routes(); slices.ContainsFunc(all, is) {
		return all, true, nil
	}
	p.turn.wanted.Set(true)
	if all = p.turn.routes(); slices.ContainsFunc(all, is) {
		p.tab.Set(p.turn.id)
	}
	// Only one that neither list has is gone. While the applications cannot be read, their tab shows why.
	if state := p.turn.items.State(); p.apps.items.State() == core.ResourceReady {
		known, err = state == core.ResourceReady || state == core.ResourceErrored, p.turn.items.Err()
	}
	return all, known, err
}

// routes are the pages of the items that are there.
func (k *kind) routes() []route {
	list, _ := k.items.Get()
	all := make([]route, len(list))
	for i, item := range list {
		all[i] = route{kind: k, item: item}
	}
	return all
}

func (p *page) push(r route) {
	p.keys++
	r.key = p.keys
	p.nav.Push(r)
}

// drop takes the page key off the stack and leaves the others.
func (p *page) drop(key int) { p.nav.Remove(func(r route) bool { return r.key == key }) }

// now is the kind whose tab is open.
func (p *page) now() *kind {
	if p.tab.Get() == p.turn.id {
		return p.turn
	}
	return p.apps
}

func (p *page) screen(cx *core.Scope) base.NavPage {
	tabs := kit.Strip(cx, ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.tab.Set, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		{Value: p.apps.id, Label: locales.Apps(cx), TestID: "tab-apps"}, {Value: p.turn.id, Label: locales.Keys(cx), TestID: "tab-keys"}}})
	return kit.Page{Title: locales.Title(cx), TestID: "realtime-page",
		Body: core.VStack(ui.FillRest, tabs, core.Dynamic(func(cx *core.Scope) core.Node { return p.list(cx, p.now()) })),
		Actions: []core.Node{
			kit.Refresh(cx, func() bool { return p.now().items.Loading() }, func() { core.Untracked(cx, p.now).items.Refetch() }),
			core.Dynamic(func(cx *core.Scope) core.Node { return kit.DashboardMenu(cx, p.now().dashboard.In(p.AccountID)) }),
			core.Dynamic(func(cx *core.Scope) core.Node {
				k := p.now()
				// Beside the whole words a phone cuts the page's own name.
				text := func() string {
					if cx.Env().Window().Width < kit.CompactWidth {
						return locales.Create(cx)
					}
					return k.add(cx)
				}
				return kit.New(ui.Button{TextFunc: text, Label: k.add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() { p.edit(k, Item{}) }})
			}),
		}}.Screen(cx)
}

// called is what an item goes by: one without a name has its ID alone.
func called(i Item) string { return cmp.Or(i.Name, i.ID) }

func (p *page) list(cx *core.Scope, k *kind) core.Node {
	return kit.Async[[]Item]{Resource: k.items, IsEmpty: func(l []Item) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: k.icon, Title: k.none(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Item) core.Node {
			rows := func() []Item {
				q := k.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(i Item) bool { return !kit.Matches(q, i.Name, i.ID) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, k.query, k.filter(cx))),
				kit.Table[Item]{TestID: k.id, Label: k.filter(cx), Rows: rows, Key: func(i Item) string { return i.ID },
					OnOpen: func(i Item) { p.push(route{kind: k, item: i}) },
					Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Item]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(called), Text: called},
						{Title: locales.Id(cx), Flex: 3, Mono: true, Wide: true, Text: func(i Item) string { return i.ID }},
						{Title: locales.Created(cx), Width: 130, Trailing: true, Compare: kit.ByTime(func(i Item) time.Time { return i.Created }), Text: func(i Item) string { return kit.Date(cx, i.Created, "yMMMd") }},
					}})
		}}
}

// detail is the page of an item, as the list has it now.
func (p *page) detail(cx *core.Scope, r route) base.NavPage {
	k := r.kind
	now := core.NewMemo(cx, func() Item {
		list, _ := k.items.Get()
		if i := slices.IndexFunc(list, func(i Item) bool { return i.ID == r.item.ID }); i >= 0 {
			return list[i]
		}
		return r.item
	})
	when := func(title string, at func(Item) time.Time) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return kit.Time(cx, at(now.Get())) }}
	}
	return kit.Page{TitleFunc: func() string { return called(now.Get()) }, Back: func() { p.nav.Pop(1) }, TestID: k.id + "-page",
		Body: core.VStack(ui.FillRest, kit.Trouble(cx, k.items.Err, k.items.Refetch), kit.Scroll(ui.FormSection{Children: []core.Node{
			// Under the title, since a phone has no room for an ID beside it.
			ui.FormRow{Title: locales.Id(cx), Below: core.Text{Content: r.item.ID, Selectable: core.SelectableOn, TestID: "id", Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}, Control: kit.CopyButton(cx, locales.Id(cx), func() string { return r.item.ID })},
			ui.FormRow{Title: locales.Secret(cx), Detail: locales.SecretGone(cx)},
			when(locales.Created(cx), func(i Item) time.Time { return i.Created }),
			when(locales.Modified(cx), func(i Item) time.Time { return i.Modified }),
		}})),
		Actions: []core.Node{
			kit.Refresh(cx, k.items.Loading, k.items.Refetch),
			kit.More(core.NewSignal(cx, false), locales.More(cx),
				kit.InDashboard(cx, k.dashboard.In(p.AccountID)),
				ui.MenuItem{Text: k.drop(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
					name := called(now.GetUntracked())
					p.confirm.AskTyped(name, locales.DeleteTitle(p.cx, name), k.meaning(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return k.remove(ctx, p.AccountID, r.item.ID) }, func() {
						kit.Notify(p.cx, locales.Deleted(p.cx))
						k.items.Refetch()
						p.drop(r.key)
					})
				}}),
			ui.Button{Text: locales.Rename(cx), Variant: ui.ButtonSecondary, TestID: "rename", OnPress: func() { p.edit(k, now.GetUntracked()) }},
		}}.Screen(cx)
}

// edit opens the dialog that names i, a new one of k when it has no ID.
func (p *page) edit(k *kind, i Item) {
	p.cx.Batch(func() {
		p.naming.Set(k)
		p.editing.Set(i)
		p.name.Set(i.Name)
		p.open.Set(true)
	})
}

func (p *page) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		k, old := p.naming.Get(), p.editing.Get()
		title, action := k.edit(cx), ""
		if old.ID == "" {
			title, action = k.add(cx), locales.Create(cx)
		}
		var made Made
		return kit.Form{Open: p.open, Title: title, Action: action, TestID: "name-form", Reload: k.items.Refetch,
			Fields: []core.Node{kit.TextField(locales.Name(cx), p.name, ui.Input{AutoFocus: true, Placeholder: "production", TestID: "item-name"})},
			Valid: func() bool {
				name := strings.TrimSpace(p.name.Get())
				return name != "" && name != old.Name
			},
			Submit: func() func(ctx context.Context) error {
				name := strings.TrimSpace(p.name.GetUntracked())
				return func(ctx context.Context) (err error) {
					if old.ID != "" {
						return k.rename(ctx, p.AccountID, old.ID, name)
					}
					made, err = k.create(ctx, p.AccountID, name)
					return err
				}
			},
			Done: func() {
				k.items.Refetch()
				if old.ID != "" {
					kit.Notify(p.cx, locales.Renamed(p.cx))
					return
				}
				p.cx.Batch(func() {
					p.made.Set(made)
					p.showing.Set(true)
				})
			}}
	})
}

// secretExpiry is how long a copied secret stays on the clipboard.
const secretExpiry = 5 * time.Minute

// secret is the dialog with a new item's secret, and forgets it when the user is done. Only its button closes it, for a stray Escape would lose the secret for good.
func (p *page) secret(cx *core.Scope) core.Node {
	line := func(label, testID string, text func() string, copy core.Node) core.Node {
		// Any more room at the sides would break the 32 characters of an ID on a phone.
		return kit.Field{Label: label, Control: core.HStack(core.Style{Gap: 4, Padding: core.Edges{Left: 8, Right: 4, Top: 4, Bottom: 4}, Background: ui.ColorInset, CornerRadius: ui.RadiusControl},
			core.Text{ContentFunc: text, Label: label, Selectable: core.SelectableOn, TestID: testID, Style: ui.TypeCode.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}, copy)}
	}
	id := func() string { return p.made.Get().ID }
	kit.Covers(cx, p.showing.Get)
	return ui.Dialog{Open: p.showing.Get, OnOpenChange: func(bool, base.Reason) {}, NoCloseOnEscape: true, NoCloseOnBackdropPress: true, NoGrabber: true, TestID: "secret-dialog", StyleFunc: kit.DialogWidth(cx, 520),
		TitleFunc: func() string { return called(p.made.Get().Item) }, Description: locales.SecretOnce(cx),
		Children: []core.Node{core.VStack(core.Style{Gap: 14},
			line(locales.Id(cx), "made-id", id, kit.CopyButton(cx, locales.Id(cx), id)),
			line(locales.Secret(cx), "made-secret", func() string { return p.made.Get().Secret }, ui.IconButton{Icon: lucide.Copy, Label: locales.CopySecret(cx), TestID: "copy-secret", OnPress: func() {
				cx.SetClipboard(p.made.GetUntracked().Secret, core.ClipboardOptions{Sensitive: true, Expire: secretExpiry})
				kit.Notify(cx, locales.Copied(cx))
			}}))},
		Footer: []core.Node{ui.Button{Text: locales.Done(cx), TestID: "secret-done", OnPress: func() {
			p.showing.Set(false)
			p.made.Set(Made{})
		}}}}
}
