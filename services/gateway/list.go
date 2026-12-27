package gateway

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway/locales"
)

// Label is the list's name, or without one its ID.
func (l List) Label() string { return cmp.Or(l.Name, l.ID) }

// listsView is the table of the lists.
func (p *page) listsView(cx *core.Scope) core.Node {
	return kit.Async[[]List]{Resource: p.lists, IsEmpty: func(l []List) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.List, Title: locales.NoLists(cx), TestID: "no-lists"},
		Then: func(cx *core.Scope, get func() []List) core.Node {
			texts := func(l List) []string { return []string{l.Name, l.Description, typeText(cx, l.Type)} }
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterLists(cx))),
				kit.Table[List]{TestID: "list", Label: locales.Lists(cx), Rows: filtered(p, get, texts), Key: func(l List) string { return l.ID }, OnOpen: func(l List) { p.push(route{list: &l}) }, Empty: noMatch(cx),
					Columns: []kit.Column[List]{
						{Title: locales.Name(cx), Flex: 2, Text: List.Label},
						{Title: locales.Type(cx), Width: 130, Text: func(l List) string { return typeText(cx, l.Type) }},
						{Title: locales.Description(cx), Flex: 2, Wide: true, Text: func(l List) string { return l.Description }},
						{Title: locales.Entries(cx), Width: 72, End: true, Trailing: true, Text: func(l List) string { return kit.Count(cx, float64(l.Count)) }},
					}})
		}}
}

// users are the policies that name the list id, wherever they do: one of addresses stands in what they say of who asks. known is whether they are all there are.
func (p *page) users(id string) (n int, known bool) {
	for _, o := range p.current() {
		if strings.Contains(plain(o.Traffic+" "+o.Identity+" "+o.Posture), "$"+plain(id)) {
			n++
		}
	}
	return n, core.Untracked(p.cx, p.policies.State) == core.ResourceReady
}

// listDialogs are the forms that make a list, rename one and add entries to it.
type listDialogs struct {
	p                       *page
	open, adding            *core.Signal[bool]
	old                     *core.Signal[List]
	name, description, kind *core.Signal[string]
	items                   *core.Signal[string]
	// done receives the list that was made or changed.
	done func(List)
	// into is the list that entries go to, and added runs once they are there.
	into  *core.Signal[List]
	added func()
}

func newListDialogs(p *page) *listDialogs {
	text := func() *core.Signal[string] { return core.NewSignal(p.cx, "") }
	return &listDialogs{p: p, open: core.NewSignal(p.cx, false), adding: core.NewSignal(p.cx, false), old: core.NewSignal(p.cx, List{}), into: core.NewSignal(p.cx, List{}), name: text(), description: text(), kind: core.NewSignal(p.cx, Domains), items: text()}
}

func (d *listDialogs) create() {
	d.edit(List{Type: Domains}, func(l List) { d.p.push(route{list: &l}) })
}

func (d *listDialogs) edit(l List, done func(List)) {
	d.old.Set(l)
	d.name.Set(l.Name)
	d.description.Set(l.Description)
	d.kind.Set(l.Type)
	d.items.Set("")
	d.done = done
	d.open.Set(true)
}

func (d *listDialogs) add(l List, added func()) {
	d.into.Set(l)
	d.items.Set("")
	d.added = added
	d.adding.Set(true)
}

// typesOf are the lists the form makes.
var typesOf = []string{Domains, IPs, URLs, Emails, Serials, Devices, AAGUIDs}

func examples(kind string) string {
	switch kind {
	case Domains:
		return "example.com\nexample.net"
	case IPs:
		return "203.0.113.0/24\n2001:db8::1"
	case URLs:
		return "https://example.com/downloads/"
	case Emails:
		return "ana@example.com"
	}
	return ""
}

// entries is the field of values, one on each line.
func (d *listDialogs) entries(cx *core.Scope, kind func() string) core.Node {
	bad := core.NewMemo(cx, func() string { _, bad := ParseItems(kind(), d.items.Get()); return bad })
	return kit.Field{Label: locales.EntriesField(cx), Control: core.VStack(core.Style{Gap: 6},
		core.Dynamic(func(cx *core.Scope) core.Node {
			return ui.Input{Multiline: true, Value: d.items.Get, OnChange: d.items.Set, Label: locales.EntriesField(cx), Placeholder: examples(kind()), NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Style: core.Style{FontFamily: ui.Mono, FontSize: 12, MinHeight: core.Pt(110), MaxHeight: core.Pt(240)}, TestID: "list-items"}
		}),
		core.Show{When: func() bool { return bad.Get() != "" }, Then: func(cx *core.Scope) core.Node {
			return complaint(func() string { return locales.BadEntry(cx, bad.Get()) }, "bad-entry")
		}})}
}

func (d *listDialogs) render(cx *core.Scope) core.Node {
	parsed := func(kind string) ([]Item, bool) {
		items, bad := ParseItems(kind, d.items.Get())
		return items, bad == ""
	}
	form := core.Dynamic(func(cx *core.Scope) core.Node {
		old := d.old.Get()
		title := locales.AddList(cx)
		fields := []core.Node{kit.TextField(locales.Name(cx), d.name, ui.Input{AutoFocus: true, TestID: "list-name"})}
		if old.ID == "" {
			options := make([]ui.Option[string], len(typesOf))
			for i, t := range typesOf {
				options[i] = ui.Option[string]{Value: t, Label: typeText(cx, t), TestID: "type-" + t}
			}
			fields = append(fields, kit.Field{Label: locales.Type(cx), Control: ui.Select[string]{Options: options, Value: d.kind.Get, OnChange: d.kind.Set, Label: locales.Type(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "list-type"}})
		} else {
			title = locales.EditList(cx)
		}
		fields = append(fields, kit.TextField(locales.Description(cx), d.description, ui.Input{TestID: "list-description"}))
		if old.ID == "" {
			fields = append(fields, d.entries(cx, d.kind.Get))
		}
		var now List
		return kit.Form{Open: d.open, Title: title, Fields: fields, TestID: "list-form", Reload: d.p.lists.Refetch,
			Valid: func() bool {
				_, ok := parsed(d.kind.Get())
				return ok && strings.TrimSpace(d.name.Get()) != ""
			},
			Unsaved: func() bool {
				return strings.TrimSpace(d.items.Get()) != "" || typed(d.name.Get(), old.Name) != old.Name || typed(d.description.Get(), old.Description) != old.Description
			},
			Submit: func() func(ctx context.Context) error {
				next := old
				next.Name, next.Description, next.Type = typed(d.name.GetUntracked(), old.Name), typed(d.description.GetUntracked(), old.Description), d.kind.GetUntracked()
				items := core.Untracked(d.p.cx, func() []Item { i, _ := parsed(next.Type); return i })
				changed := locales.Changed(d.p.cx)
				return func(ctx context.Context) (err error) {
					if old.ID == "" {
						now, err = d.p.client.AddList(ctx, d.p.AccountID, next, items)
						return err
					}
					now, err = d.p.client.UpdateList(ctx, d.p.AccountID, old.ID, func(l *List) error {
						if !set(&l.Name, old.Name, next.Name) || !set(&l.Description, old.Description, next.Description) {
							return errors.New(changed)
						}
						return nil
					})
					return err
				}
			},
			Done: func() {
				kit.Notify(d.p.cx, locales.Saved(d.p.cx))
				kit.Put(d.p.cx, d.p.lists, now, func(l List) string { return l.ID })
				d.p.lists.Refetch()
				d.done(now)
			}}
	})
	adding := kit.Form{Open: d.adding, Title: locales.AddEntries(cx), Fields: []core.Node{d.entries(cx, func() string { return d.into.Get().Type })}, Action: locales.Add(cx), TestID: "entries-form", Reload: func() { d.added() },
		Valid:   func() bool { items, ok := parsed(d.into.Get().Type); return ok && len(items) > 0 },
		Unsaved: func() bool { return strings.TrimSpace(d.items.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			l := d.into.GetUntracked()
			items := core.Untracked(d.p.cx, func() []Item { i, _ := parsed(l.Type); return i })
			return func(ctx context.Context) error { return d.p.client.AddItems(ctx, d.p.AccountID, l.ID, items) }
		},
		Done: func() {
			kit.Notify(d.p.cx, locales.Saved(d.p.cx))
			d.added()
		}}
	return core.Group{form, adding}
}

// listPage is a list's page, with everything in it.
type listPage struct {
	*page
	cx      *core.Scope
	key     int
	list    *core.Signal[List]
	items   *core.Resource[[]Item]
	filter  *core.Signal[string]
	confirm *kit.Confirm
}

func newListPage(p *page, cx *core.Scope, key int, l List) *listPage {
	return &listPage{page: p, cx: cx, key: key, list: core.NewSignal(cx, l), filter: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx), items: core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Item, error) {
		return p.client.Items(ctx, p.AccountID, l.ID)
	})}
}

// reload loads the entries again, and the lists, which count them.
func (d *listPage) reload() {
	d.items.Refetch()
	d.lists.Refetch()
}

func (d *listPage) screen(cx *core.Scope) base.NavPage {
	first := core.Untracked(cx, d.list.Get)
	open := core.NewSignal(cx, false)
	actions := []core.Node{
		kit.Refresh(cx, d.items.Loading, d.reload),
		kit.More(open, locales.MoreFor(cx, first.Label()), kit.InDashboard(cx, kit.DashFilterLists.In(d.AccountID)),
			ui.MenuItem{Text: locales.EditList(cx), Icon: lucide.Pencil, TestID: "edit", OnSelect: func() { d.listing.edit(d.list.GetUntracked(), d.list.Set) }},
			ui.MenuItem{Text: locales.DeleteList(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: d.remove}),
	}
	if Taker(first.Type) {
		actions = append(actions, kit.New(ui.Button{Text: locales.AddEntries(cx), Icon: lucide.Plus, TestID: "add-entries", OnPress: func() { d.listing.add(d.list.GetUntracked(), d.reload) }}))
	}
	name := func(i Item) string {
		if first.Type == "CATEGORY" {
			return d.valueText(ContentCategory, i.Value)
		}
		return i.Value
	}
	body := kit.Async[[]Item]{Resource: d.items, IsEmpty: func(l []Item) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.List, Title: locales.NoEntries(cx), TestID: "no-entries"},
		Then: func(cx *core.Scope, get func() []Item) core.Node {
			rows := func() []Item {
				q := d.filter.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(i Item) bool { return !kit.Matches(q, name(i), i.Description) })
			}
			columns := []kit.Column[Item]{
				{Title: locales.Value(cx), Flex: 3, Mono: true, Text: name},
				{Title: locales.Description(cx), Flex: 2, Text: func(i Item) string { return i.Description }},
				{Title: locales.Added(cx), Width: 110, Wide: true, Text: func(i Item) string { return kit.Ago(cx, i.Created) }},
				{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() Item) core.Node {
					return ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.Remove(cx, name(row())) }, TestID: "entry-remove", OnPress: func() { d.take(core.Untracked(cx, row), name) }}
				}},
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, d.filter, locales.FilterEntries(cx))),
				kit.Table[Item]{TestID: "entry", Label: locales.Entries(cx), Rows: rows, Key: func(i Item) string { return i.Value }, Columns: columns, Empty: noMatch(cx)})
		}}
	return kit.Page{TitleFunc: func() string { return d.list.Get().Label() }, Body: core.Group{body, d.confirm}, Back: func() { d.drop(d.key) }, TestID: "list-page", Actions: actions}.Screen(cx)
}

// take asks to remove an entry.
func (d *listPage) take(i Item, name func(Item) string) {
	l := d.list.GetUntracked()
	said := core.Untracked(d.cx, func() string { return name(i) })
	d.confirm.Ask(locales.RemoveTitle(d.cx, said), "", locales.RemoveEntry(d.cx), func(ctx context.Context) error { return d.client.RemoveItems(ctx, d.AccountID, l.ID, i.Value) }, func() {
		left := core.Untracked(d.cx, func() []Item { v, _ := d.items.Get(); return v })
		d.items.Mutate(slices.DeleteFunc(slices.Clone(left), func(o Item) bool { return o.Value == i.Value }))
		d.reload()
	})
}

func (d *listPage) remove() {
	l := d.list.GetUntracked()
	text := ""
	if n, known := d.users(l.ID); n > 0 {
		text = locales.DeleteUsedText(d.page.cx, n)
	} else if known {
		text = locales.DeleteListText(d.page.cx)
	}
	d.confirm.AskTyped(l.Label(), locales.DeleteTitle(d.page.cx, l.Label()), text, kit.DeleteLabel(d.page.cx), func(ctx context.Context) error { return d.client.DeleteList(ctx, d.AccountID, l.ID) }, func() {
		kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
		d.lists.Refetch()
		d.drop(d.key)
	})
}
