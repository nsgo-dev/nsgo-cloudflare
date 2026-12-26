package secretsstore

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/secretsstore/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists the secrets of an account's store, with a page for each. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the secret with this ID, which its store's and a slash go before when that is not the account's first store, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the store's secrets without a secret, else the secret's own.
type route struct{ secret Secret }

// page is what the view's pages share.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	stores *core.Resource[[]Store]
	// chosen is the ID of the store that shows, the first one when empty.
	chosen  *core.Signal[string]
	secrets *core.Resource[[]Secret]
	quota   *core.Resource[Quota]
	query   *core.Signal[string]
	form    *form
	confirm *kit.Confirm
}

func (v View) build(cx *core.Scope) core.Node {
	at := kit.Arrive(cx, v.Item)
	store, _, held := strings.Cut(at.Item, "/")
	if !held {
		store = ""
	}
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), chosen: core.NewSignal(cx, store), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx)}
	p.form = newForm(p)
	p.stores = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Store, error) {
		return p.client.Stores(ctx, v.AccountID)
	})
	p.secrets = kit.NewResource(cx, v.Session, v.AccountID, func() (string, bool) { id := p.store().ID; return id, id != "" }, func(ctx context.Context, id string, _ core.ResourceInfo) ([]Secret, error) {
		return p.client.List(ctx, v.AccountID, id)
	})
	p.quota = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Quota, error) {
		return p.client.Quota(ctx, v.AccountID)
	})
	kit.Follow(cx, at, p.nav, func() ([]route, bool, error) {
		if list, _ := p.stores.Get(); len(list) == 0 {
			return nil, p.stores.State() == core.ResourceReady, nil
		}
		return kit.Listed(p.secrets, func(s Secret) route { return route{s} })()
	}, func(r route) kit.Item { return kit.Item{ID: p.key(r.secret), Name: r.secret.Name} })
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		if r.secret.ID == "" {
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.list(cx)
		}
		return p.detail(cx, r.secret)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.form, p.confirm}}
}

// key is what View.Item takes for the secret.
func (p *page) key(s Secret) string {
	if list := p.known(); s.ID == "" || len(list) == 0 || list[0].ID == s.StoreID {
		return s.ID
	}
	return s.StoreID + "/" + s.ID
}

// store is the one that shows, zero while there is none.
func (p *page) store() Store {
	list, _ := p.stores.Get()
	if i := slices.IndexFunc(list, func(s Store) bool { return s.ID == p.chosen.Get() }); i >= 0 {
		return list[i]
	}
	if len(list) == 0 {
		return Store{}
	}
	return list[0]
}

// known is a copy of the stores that are loaded.
func (p *page) known() []Store {
	return core.Untracked(p.cx, func() []Store { list, _ := p.stores.Get(); return slices.Clone(list) })
}

// changed loads again what a change to the secrets shows in.
func (p *page) changed() {
	p.secrets.Refetch()
	p.quota.Refetch()
}

func (p *page) list(cx *core.Scope) base.NavPage {
	creating := core.NewSignal(cx, false)
	has := func() bool { return p.store().ID != "" }
	body := kit.Async[[]Store]{Resource: p.stores, IsEmpty: func(l []Store) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Vault, Title: locales.NoStore(cx), TestID: "no-store",
			Action: ui.Button{Text: locales.CreateStore(cx), Icon: lucide.Plus, TestID: "create-store", OnPress: func() { creating.Set(true) }}},
		Then: func(cx *core.Scope, get func() []Store) core.Node {
			return core.VStack(ui.FillRest,
				kit.Bar(kit.Search(cx, p.query, locales.Filter(cx)), core.Show{When: func() bool { return len(get()) > 1 }, Then: func(cx *core.Scope) core.Node {
					return ui.Select[string]{Label: locales.Store(cx), Value: func() string { return p.store().ID }, OnChange: p.chosen.Set, TestID: "store", Style: core.Style{MaxWidth: core.Pt(200), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, OptionsFunc: func() []ui.Option[string] {
						options := make([]ui.Option[string], len(get()))
						for i, s := range get() {
							options[i] = ui.Option[string]{Value: s.ID, Label: s.Name}
						}
						return options
					}}
				}}),
				kit.Async[[]Secret]{Resource: p.secrets, IsEmpty: func(l []Secret) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.KeyRound, Title: locales.None(cx), TestID: "empty"}, Then: p.table},
				p.foot(cx),
			)
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "secrets-store", Body: core.Group{body, p.storeForm(cx, creating)}, Actions: []core.Node{
		kit.Refresh(cx, func() bool { return p.stores.Loading() || p.secrets.Loading() || p.quota.Loading() }, func() {
			p.stores.Refetch()
			p.changed()
		}),
		kit.MoreWhile(locales.More(cx), kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashSecretsStore.In(p.AccountID))},
			kit.Choice{When: has, Item: ui.MenuItem{Text: locales.DeleteStore(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-store", OnSelect: p.deleteStore}}),
		// Without a store the page itself has the button for what comes first.
		core.Show{When: has, Then: func(cx *core.Scope) core.Node {
			return kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() { p.form.show(creates, Secret{Scopes: []string{Workers}}) }})
		}},
	}}.Screen(cx)
}

func (p *page) table(cx *core.Scope, get func() []Secret) core.Node {
	shown := func() []Secret {
		q := p.query.Get()
		return slices.DeleteFunc(slices.Clone(get()), func(s Secret) bool { return !kit.Matches(q, s.Name, s.Comment, scopesText(cx, s.Scopes)) })
	}
	return kit.Table[Secret]{TestID: "secret", Label: locales.Title(cx), Rows: shown, Key: func(s Secret) string { return s.ID }, OnOpen: func(s Secret) { p.nav.Push(route{s}) },
		Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
		Columns: []kit.Column[Secret]{
			{Title: locales.Name(cx), Flex: 3, Compare: kit.ByText(func(s Secret) string { return s.Name }), Text: func(s Secret) string { return s.Name }},
			{Title: locales.Services(cx), Flex: 2, Text: func(s Secret) string { return scopesText(cx, s.Scopes) }},
			{Title: locales.Comment(cx), Flex: 3, Wide: true, Text: func(s Secret) string { return s.Comment }},
			{Title: locales.Modified(cx), Width: 104, Trailing: true, Compare: kit.ByTime(func(s Secret) time.Time { return s.Modified }), Text: func(s Secret) string {
				if s.Status != Active && s.Status != "" {
					return statusText(cx, s.Status)
				}
				return kit.Ago(cx, s.Modified)
			}},
		}}
}

// foot says how much of the account's quota is used.
func (p *page) foot(cx *core.Scope) core.Node {
	return core.Group{
		kit.Trouble(cx, p.quota.Err, p.quota.Refetch),
		core.Show{When: func() bool { q, _ := p.quota.Get(); return q.Max > 0 && p.quota.Err() == nil }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{MinHeight: core.Pt(36), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine},
				core.Text{TestID: "quota", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), ContentFunc: func() string {
					q, _ := p.quota.Get()
					return locales.Quota(cx, kit.Count(cx, float64(q.Used)), kit.Count(cx, float64(q.Max)))
				}})
		}},
	}
}

// scopesText names the services scopes let in.
func scopesText(cx *core.Scope, scopes []string) string {
	if scopes == nil {
		return locales.Inherited(cx)
	}
	if len(scopes) == 0 {
		return locales.NoService(cx)
	}
	names := make([]string, len(scopes))
	for i, s := range scopes {
		names[i] = scopeName(cx, s)
	}
	return strings.Join(names, ", ")
}

// scopeName is a service's name, or as the API has it when newer than this package.
func scopeName(cx *core.Scope, scope string) string {
	switch scope {
	case Workers:
		return locales.Workers(cx)
	case AIGateway:
		return locales.AiGateway(cx)
	case Containers:
		return locales.Containers(cx)
	case Agents:
		return locales.Agents(cx)
	case Access:
		return locales.Access(cx)
	case DEX:
		return locales.Dex(cx)
	case WebSearch:
		return locales.WebSearch(cx)
	}
	return scope
}

func statusText(cx *core.Scope, s Status) string {
	switch s {
	case Pending:
		return locales.Pending(cx)
	case Active:
		return locales.Active(cx)
	case Deleted:
		return locales.StatusDeleted(cx)
	}
	return string(s)
}

// defaultStore is the name Cloudflare's dashboard gives an account's store.
const defaultStore = "default_secrets_store"

func (p *page) storeForm(cx *core.Scope, open *core.Signal[bool]) core.Node {
	name := core.NewSignal(cx, defaultStore)
	var made Store
	return kit.Form{Open: open, Title: locales.CreateStore(cx), Action: locales.Create(cx), TestID: "store-form", Reload: p.stores.Refetch,
		Fields: []core.Node{kit.TextField(locales.Name(cx), name, ui.Input{AutoFocus: true, TestID: "store-name"})},
		Valid:  func() bool { return strings.TrimSpace(name.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			name, one := strings.TrimSpace(name.GetUntracked()), errors.New(locales.OneStore(cx))
			return func(ctx context.Context) (err error) {
				if made, err = p.client.CreateStore(ctx, p.AccountID, name); HasStore(err) {
					return one
				}
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.StoreCreated(p.cx))
			// The list of stores follows a change after a while.
			kit.Settle(p.cx, p.stores, append(p.known(), made))
		}}
}

func (p *page) deleteStore() {
	s := core.Untracked(p.cx, p.store)
	p.confirm.AskTyped(s.Name, locales.DeleteTitle(p.cx, s.Name), locales.DeleteStoreText(p.cx), kit.DeleteLabel(p.cx),
		func(ctx context.Context) error { return p.client.DeleteStore(ctx, p.AccountID, s.ID) },
		func() {
			kit.Notify(p.cx, locales.StoreDeleted(p.cx))
			kit.Settle(p.cx, p.stores, slices.DeleteFunc(p.known(), func(o Store) bool { return o.ID == s.ID }))
			p.quota.Refetch()
		})
}
