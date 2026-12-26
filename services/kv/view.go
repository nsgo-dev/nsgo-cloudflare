package kv

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's KV namespaces, the keys in each, and their values, which it edits. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the namespace with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the namespaces, one's keys when ns is set, and a key when keys is too.
type route struct {
	ns   *Namespace
	keys *keysPage
	// name is the key's, empty for a new one.
	name string
}

// page is the view's state, which its pages share.
type page struct {
	View
	cx         *core.Scope
	client     *Client
	nav        *base.Nav[route]
	namespaces *core.Resource[[]Namespace]
	query      *core.Signal[string]
	confirm    *kit.Confirm

	// The dialog names a new namespace, or the one renaming, whose page follows renamed.
	open     *core.Signal[bool]
	title    *core.Signal[string]
	renaming *core.Signal[Namespace]
	renamed  func(title string)
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	p := &page{View: v, cx: cx, client: client, nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx),
		open: core.NewSignal(cx, false), title: core.NewSignal(cx, ""), renaming: core.NewSignal(cx, Namespace{})}
	p.namespaces = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Namespace, error) {
		return client.Namespaces(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.namespaces, func(n Namespace) route { return route{ns: &n} }), func(r route) kit.Item {
		if r.ns == nil {
			return kit.Item{}
		}
		return kit.Item{ID: r.ns.ID, Name: r.ns.Title}
	})
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.keys != nil:
			return r.keys.entry(cx, r.name)
		case r.ns != nil:
			return p.keys(cx, *r.ns)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.form(cx), p.confirm}}
}

func (p *page) back() { p.nav.Pop(1) }

// list is the first page, of the account's namespaces.
func (p *page) list(cx *core.Scope) base.NavPage {
	create := func(variant ui.ButtonVariant, id string) core.Node {
		return kit.New(ui.Button{Text: locales.Create(cx), Icon: lucide.Plus, Variant: variant, TestID: id, OnPress: func() { p.name(Namespace{}, nil) }})
	}
	table := kit.Async[[]Namespace]{Resource: p.namespaces, IsEmpty: func(l []Namespace) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Layers, Title: locales.None(cx), TestID: "no-namespaces"},
		Then: func(cx *core.Scope, get func() []Namespace) core.Node {
			shown := func() []Namespace {
				return kit.Filter(get(), p.query.Get(), func(m kit.Matcher, n Namespace) bool { return m.Match(n.Title, n.ID) })
			}
			return core.VStack(ui.FillRest,
				kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Namespace]{TestID: "namespace", Label: locales.Title(cx), Rows: shown, Key: func(n Namespace) string { return n.ID },
					OnOpen: func(n Namespace) { p.nav.Push(route{ns: &n}) },
					Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Namespace]{
						{Title: locales.Name(cx), Compare: kit.ByText(func(n Namespace) string { return n.Title }), Text: func(n Namespace) string { return n.Title }},
						{Title: locales.Id(cx), Width: 260, Mono: true, Text: func(n Namespace) string { return n.ID }},
					}},
			)
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "kv", Body: table,
		Actions: []core.Node{kit.Refresh(cx, p.namespaces.Loading, p.namespaces.Refetch), kit.DashboardMenu(cx, kit.DashKV.In(p.AccountID)), create(ui.ButtonPrimary, "create")}}.Screen(cx)
}

// name opens the dialog that creates a namespace, or renames n when it has an ID and then tells renamed.
func (p *page) name(n Namespace, renamed func(title string)) {
	p.renaming.Set(n)
	p.renamed = renamed
	p.title.Set(n.Title)
	p.open.Set(true)
}

func (p *page) form(*core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		n := p.renaming.Get()
		heading, done := locales.Create(cx), locales.Created(cx)
		if n.ID != "" {
			heading, done = locales.Rename(cx), locales.Renamed(cx)
		}
		return kit.Form{Open: p.open, Title: heading, Action: heading, TestID: "namespace-form",
			Fields: []core.Node{kit.TextField(locales.Name(cx), p.title, ui.Input{AutoFocus: true, TestID: "namespace-name", MaxLength: 512})},
			Valid:  func() bool { t := strings.TrimSpace(p.title.Get()); return t != "" && t != n.Title },
			Submit: func() func(ctx context.Context) error {
				title := strings.TrimSpace(p.title.GetUntracked())
				return func(ctx context.Context) error {
					if n.ID != "" {
						return p.client.RenameNamespace(ctx, p.AccountID, n.ID, title)
					}
					_, err := p.client.CreateNamespace(ctx, p.AccountID, title)
					if err != nil {
						// The namespace may be there all the same, when only the answer was lost.
						p.cx.Post(p.namespaces.Refetch)
					}
					return err
				}
			},
			Done: func() {
				kit.Notify(p.cx, done)
				if p.renamed != nil {
					p.renamed(strings.TrimSpace(p.title.GetUntracked()))
				}
				p.namespaces.Refetch()
			}}
	})
}

// keysPage is the state of the page of a namespace's keys.
type keysPage struct {
	*page
	cx    *core.Scope
	ns    Namespace
	title *core.Signal[string]
	// typed is the prefix field, and prefix what is asked for once typing rests.
	typed, prefix *core.Signal[string]
	first         *core.Resource[Page]
	more          *kit.Task
	selected      *core.Signal[map[string]bool]
	tab           *core.Signal[string]
	metrics       *metrics
	importing     *importing
	exporting     *exporting
}

const (
	tabKeys    = "keys"
	tabMetrics = "metrics"
)

// typingRest is how long the prefix stays unchanged before the keys are asked for: each list is a billed operation.
const typingRest = 350 * time.Millisecond

func (p *page) keys(cx *core.Scope, ns Namespace) base.NavPage {
	k := &keysPage{page: p, cx: cx, ns: ns, title: core.NewSignal(cx, ns.Title), typed: core.NewSignal(cx, ""), prefix: core.NewSignal(cx, ""),
		more: kit.NewTask(cx), selected: core.NewSignalFunc(cx, map[string]bool{}, nil), tab: core.NewSignal(cx, tabKeys)}
	kit.Steady(cx, func() bool { return len(k.selected.Get()) > 0 })
	shows := func(tab string) func() bool { return func() bool { return k.tab.Get() == tab } }
	k.metrics = newMetrics(cx, k, shows(tabMetrics))
	k.first = kit.NewResource(cx, p.Session, p.AccountID+"/"+ns.ID, func() (string, bool) { return k.prefix.Get(), true }, func(ctx context.Context, prefix string, _ core.ResourceInfo) (Page, error) {
		return p.client.List(ctx, p.AccountID, ns.ID, Query{Prefix: prefix})
	})
	k.importing, k.exporting = newImporting(k), newExporting(k)
	core.Watch(cx, k.typed.Get, func(typed string) {
		cx.AfterFunc(typingRest, func() {
			if typed != k.prefix.GetUntracked() {
				k.selected.Set(map[string]bool{})
				k.prefix.Set(typed)
			}
		})
	})
	width := core.NewSignal(cx, core.Points(0))
	narrow := core.NewMemo(cx, func() bool { return width.Get() < kit.CompactWidth })
	tabs := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: k.tab.Get, OnChange: k.tab.Set, Label: locales.Section(cx), TestID: "tabs", Options: []ui.Option[string]{
		{Value: tabKeys, Label: locales.Keys(cx), TestID: "tab-keys"},
		{Value: tabMetrics, Label: locales.Metrics(cx), TestID: "tab-metrics"},
	}}
	body := core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		kit.Strip(cx, tabs),
		core.Show{When: shows(tabKeys), Then: func(cx *core.Scope) core.Node {
			return core.VStack(ui.FillRest,
				core.Show{When: func() bool { return len(k.selected.Get()) > 0 }, Then: func(cx *core.Scope) core.Node { return k.selection(cx, narrow.Get) },
					Else: func(cx *core.Scope) core.Node { return kit.Bar(kit.Search(cx, k.typed, locales.Prefix(cx))) }},
				kit.Async[Page]{Resource: k.first, IsEmpty: func(p Page) bool { return len(p.Keys) == 0 }, Empty: core.Dynamic(k.empty),
					Then: func(cx *core.Scope, get func() Page) core.Node {
						return core.VStack(ui.FillRest, core.Dynamic(func(cx *core.Scope) core.Node { return k.table(cx, get, narrow.Get()) }), k.foot(cx, get))
					}})
		}},
		core.Show{When: shows(tabMetrics), Then: func(*core.Scope) core.Node { return kit.Scroll(k.metrics) }},
	}}
	menu := core.NewSignal(cx, false)
	return kit.Page{TitleFunc: k.title.Get, Back: p.back, TestID: "keys", Body: core.Group{body, k.importing, k.exporting}, Actions: []core.Node{
		kit.Refresh(cx, func() bool {
			if k.tab.Get() == tabMetrics {
				return k.metrics.loading()
			}
			return k.first.Loading()
		}, func() {
			if k.tab.GetUntracked() == tabMetrics {
				k.metrics.refetch()
				return
			}
			k.selected.Set(map[string]bool{})
			k.first.Refetch()
		}),
		kit.More(menu, locales.More(cx),
			ui.MenuItem{Text: locales.Rename(cx), Icon: lucide.Pencil, TestID: "rename", OnSelect: func() {
				p.name(Namespace{ID: ns.ID, Title: k.title.GetUntracked()}, k.title.Set)
			}},
			ui.MenuItem{Text: locales.ImportFile(cx), Icon: lucide.Upload, TestID: "import", OnSelect: k.importing.pick},
			ui.MenuItem{Text: locales.ExportFile(cx), Icon: lucide.Download, TestID: "export", OnSelect: func() { k.exporting.show(nil) }},
			kit.InDashboard(cx, kit.DashKVNamespace.In(p.AccountID, ns.ID)),
			ui.MenuItem{Text: locales.DeleteNamespace(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-namespace", OnSelect: func() {
				name := k.title.GetUntracked()
				p.confirm.AskTyped(name, locales.DeleteNamespaceTitle(p.cx), locales.DeleteNamespaceText(p.cx, name), locales.DeleteNamespace(p.cx),
					func(ctx context.Context) error { return p.client.DeleteNamespace(ctx, p.AccountID, ns.ID) },
					func() {
						kit.Notify(p.cx, locales.NamespaceDeleted(p.cx))
						p.nav.Remove(func(r route) bool { return r.ns != nil && r.ns.ID == ns.ID })
						p.namespaces.Refetch()
					})
			}}),
		kit.New(ui.Button{Text: locales.AddKey(cx), Icon: lucide.Plus, TestID: "add-key", OnPress: func() { p.nav.Push(route{ns: &ns, keys: k}) }}),
	}}.Screen(cx)
}

func (k *keysPage) empty(cx *core.Scope) core.Node {
	if prefix := k.prefix.Get(); prefix != "" {
		return kit.Blank{Icon: lucide.SearchX, Title: locales.NoPrefix(cx, prefix), TestID: "no-prefix"}
	}
	return kit.Blank{Icon: lucide.KeyRound, Title: locales.NoKeys(cx), TestID: "no-keys"}
}

// table is the loaded keys. Their checkboxes lead in a wide table, and end the row where its columns stack.
func (k *keysPage) table(cx *core.Scope, get func() Page, narrow bool) core.Node {
	check := kit.Column[Key]{Width: 16, Trailing: true, Cell: func(cx *core.Scope, row func() Key) core.Node {
		return ui.Checkbox{LabelFunc: func() string { return locales.Select(cx, row().Name) }, Checked: func() bool { return k.selected.Get()[row().Name] },
			OnChange: func(on bool) { k.choose(on, core.Untracked(cx, row).Name) }}
	}}
	columns := []kit.Column[Key]{
		{Title: locales.Key(cx), Flex: 3, Text: func(k Key) string { return k.Name }},
		{Title: locales.Metadata(cx), Flex: 2, Mono: true, Wide: true, Text: func(k Key) string { return string(k.Metadata) }},
		{Title: locales.Expires(cx), Width: 110, Text: func(k Key) string {
			switch {
			case narrow && k.Expires.IsZero():
				return locales.NeverExpires(cx)
			case narrow:
				return locales.ExpiresIn(cx, kit.FromNow(cx, k.Expires))
			case k.Expires.IsZero():
				return locales.Never(cx)
			}
			return kit.FromNow(cx, k.Expires)
		}},
	}
	if narrow {
		columns = append(columns, check)
	} else {
		columns = append([]kit.Column[Key]{check}, columns...)
	}
	return kit.Table[Key]{TestID: "key", Label: locales.Keys(cx), Paged: true, Rows: func() []Key { return get().Keys }, Key: func(k Key) string { return k.Name },
		Name: func(k Key) string { return k.Name },
		Acts: func(key Key) []kit.Act {
			return []kit.Act{kit.Picking(cx, k.selected.Get()[key.Name], func(on bool) { k.choose(on, key.Name) })}
		},
		OnOpen: func(key Key) { k.nav.Push(route{ns: &k.ns, keys: k, name: key.Name}) }, Columns: columns}
}

func (k *keysPage) choose(on bool, names ...string) {
	next := maps.Clone(k.selected.GetUntracked())
	for _, name := range names {
		if on {
			next[name] = true
		} else {
			delete(next, name)
		}
	}
	k.selected.Set(next)
}

// selection takes the prefix field's place while keys are selected.
func (k *keysPage) selection(cx *core.Scope, narrow func() bool) core.Node {
	all := func() bool { p, _ := k.first.Get(); return len(k.selected.Get()) == len(p.Keys) }
	clear := func() { k.selected.Set(map[string]bool{}) }
	return kit.Bar(
		ui.Checkbox{Label: locales.SelectAll(cx), Checked: all, Indeterminate: func() bool { return !all() }, TestID: "select-all", OnChange: func(on bool) {
			if !on {
				k.selected.Set(map[string]bool{})
				return
			}
			now, _ := k.loaded()
			names := make([]string, len(now.Keys))
			for i, key := range now.Keys {
				names[i] = key.Name
			}
			k.choose(true, names...)
		}},
		core.Text{ContentFunc: func() string { return locales.Selected(cx, len(k.selected.Get())) }, Style: ui.TypeLabel, TestID: "selected"},
		core.Spacer(),
		core.Show{When: narrow, Then: func(cx *core.Scope) core.Node {
			return ui.IconButton{Icon: lucide.X, Label: locales.ClearSelection(cx), TestID: "clear-selection", OnPress: clear}
		}, Else: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.ClearSelection(cx), Variant: ui.ButtonGhost, TestID: "clear-selection", OnPress: clear}
		}},
		ui.IconButton{Icon: lucide.Download, Label: locales.ExportSelected(cx), TestID: "export-keys", OnPress: func() { k.exporting.show(k.chosen()) }},
		ui.Button{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.ButtonDanger, TestID: "delete-keys", OnPress: k.deleteSelected},
	)
}

// chosen are the selected keys, in the list's order.
func (k *keysPage) chosen() []Key {
	now, _ := k.loaded()
	selected := k.selected.GetUntracked()
	return slices.DeleteFunc(slices.Clone(now.Keys), func(key Key) bool { return !selected[key.Name] })
}

// deleteSelected asks, naming the first few of the keys.
func (k *keysPage) deleteSelected() {
	names := slices.Sorted(maps.Keys(k.selected.GetUntracked()))
	const named = 3
	text := i18n.FormatList(k.cx.Env().Language(), names[:min(len(names), named)], i18n.Conjunction, i18n.LongWidth)
	if len(names) > named {
		text = locales.AndMore(k.page.cx, strings.Join(names[:named], ", "), kit.Count(k.page.cx, float64(len(names)-named)))
	}
	var failed []string
	k.confirm.Ask(locales.DeleteKeysTitle(k.page.cx, len(names)), text, kit.DeleteLabel(k.page.cx),
		func(ctx context.Context) (err error) {
			failed, err = k.client.DeleteAll(ctx, k.AccountID, k.ns.ID, names)
			return err
		},
		func() {
			k.gone(slices.DeleteFunc(slices.Clone(names), func(name string) bool { return slices.Contains(failed, name) })...)
			if len(failed) > 0 {
				kit.Fail(k.page.cx, errors.New(locales.NotDeleted(k.page.cx, len(failed))))
				return
			}
			kit.Notify(k.page.cx, locales.KeysDeleted(k.page.cx, len(names)))
		})
}

// foot counts the loaded keys and asks for the next ones.
func (k *keysPage) foot(cx *core.Scope, get func() Page) core.Node {
	return core.HStack(core.Style{Gap: 12, MinHeight: core.Pt(40), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine},
		core.Text{TestID: "count", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1}), ContentFunc: func() string {
			if p := get(); p.Cursor != "" {
				return locales.CountMore(cx, len(p.Keys))
			}
			return locales.Count(cx, len(get().Keys))
		}},
		core.Show{When: func() bool { return get().Cursor != "" }, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.LoadMore(cx), Variant: ui.ButtonSecondary, Busy: k.more.Busy, OnPress: k.loadMore, TestID: "load-more"}
		}},
	)
}

// loaded is what the list shows, read without following it, and whether it is there and not on its way again.
func (k *keysPage) loaded() (now Page, ok bool) {
	k.cx.Untrack(func() {
		now, ok = k.first.Get()
		ok = ok && !k.first.Loading()
	})
	return now, ok
}

// change shows what a change made of the keys. Without a list to change, as after one that failed to come, it loads again.
func (k *keysPage) change(change func(now Page) Page) {
	now, ok := Page{}, false
	k.cx.Untrack(func() {
		now, ok = k.first.Get()
		ok = ok && k.first.Err() == nil
	})
	if !ok {
		k.first.Refetch()
		return
	}
	if now = change(now); len(now.Keys) == 0 && now.Cursor != "" {
		k.first.Refetch()
		return
	}
	kit.Settle(k.cx, k.first, now)
}

func (k *keysPage) loadMore() {
	last, ok := k.loaded()
	if !ok {
		return
	}
	q := Query{Prefix: k.prefix.GetUntracked(), Cursor: last.Cursor}
	var next Page
	k.more.Run(func(ctx context.Context) (err error) {
		next, err = k.client.List(ctx, k.AccountID, k.ns.ID, q)
		return err
	}, func() {
		// Another prefix or a refresh may have come first, and these keys belong to neither.
		if now, ok := k.loaded(); ok && now.Cursor == q.Cursor && k.prefix.GetUntracked() == q.Prefix {
			k.first.Mutate(Page{Keys: slices.Concat(now.Keys, next.Keys), Cursor: next.Cursor})
		}
	})
}

// gone takes keys that were deleted off the list, which Cloudflare may go on listing for about a minute.
func (k *keysPage) gone(names ...string) {
	k.choose(false, names...)
	deleted := make(map[string]bool, len(names))
	for _, name := range names {
		deleted[name] = true
	}
	k.change(func(now Page) Page {
		now.Keys = slices.DeleteFunc(slices.Clone(now.Keys), func(key Key) bool { return deleted[key.Name] })
		return now
	})
}

// put shows saved keys in their places on the list, which Cloudflare may take about a minute to do.
func (k *keysPage) put(keys ...Key) {
	prefix := k.prefix.GetUntracked()
	saved := map[string]Key{}
	for _, key := range keys {
		if strings.HasPrefix(key.Name, prefix) {
			saved[key.Name] = key
		}
	}
	if len(saved) == 0 {
		return
	}
	k.change(func(now Page) Page {
		if now.Cursor != "" && len(now.Keys) > 0 {
			// Those past the end come with the keys not loaded yet.
			last := now.Keys[len(now.Keys)-1].Name
			maps.DeleteFunc(saved, func(name string, _ Key) bool { return name > last })
		}
		now.Keys = slices.DeleteFunc(slices.Clone(now.Keys), func(key Key) bool { _, there := saved[key.Name]; return there })
		now.Keys = slices.SortedFunc(slices.Values(slices.AppendSeq(now.Keys, maps.Values(saved))), func(a, b Key) int { return cmp.Compare(a.Name, b.Name) })
		return now
	})
}
