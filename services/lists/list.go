package lists

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/lists/locales"
)

// listPage is the page of a list's items.
type listPage struct {
	*page
	cx   *core.Scope
	list List
	// typed is the search field, and search what is asked for once typing rests.
	typed, search *core.Signal[string]
	first         *core.Resource[Page]
	more          *kit.Task
	// selected are the values of the chosen items by their IDs.
	selected *core.Signal[map[string]string]
	adding   *adding
	item     *itemForm
}

// typingRest is how long the search stays unchanged before the items are asked for.
const typingRest = 350 * time.Millisecond

func newListPage(p *page, cx *core.Scope, list List) *listPage {
	l := &listPage{page: p, cx: cx, list: list, typed: core.NewSignal(cx, ""), search: core.NewSignal(cx, ""), more: kit.NewTask(cx), selected: core.NewSignalFunc(cx, map[string]string{}, nil)}
	l.first = kit.NewResource(cx, p.Session, p.AccountID+"/"+list.ID, func() (string, bool) { return l.search.Get(), true }, func(ctx context.Context, search string, _ core.ResourceInfo) (Page, error) {
		return p.client.Items(ctx, p.AccountID, list.ID, Query{Search: search})
	})
	core.Watch(cx, l.typed.Get, func(typed string) {
		cx.AfterFunc(typingRest, func() {
			if typed != l.typed.GetUntracked() {
				return
			}
			if typed = searched(list.Kind, typed); typed != l.search.GetUntracked() {
				l.selected.Set(map[string]string{})
				l.search.Set(typed)
			}
		})
	})
	l.adding, l.item = newAdding(l), newItemForm(l)
	if list.Kind == Redirects {
		p.redirect.Set(true)
	}
	return l
}

// searched is what someone typed the way Cloudflare looks for it among items of kind: an address by its beginning, a number as a whole.
func searched(kind Kind, typed string) string {
	typed = strings.TrimSpace(input.Narrow(typed))
	if kind == ASNs && len(typed) > 2 && strings.EqualFold(typed[:2], "AS") {
		return strings.TrimSpace(typed[2:])
	}
	if kind == IPs {
		return strings.ToLower(typed)
	}
	return typed
}

func (l *listPage) screen(cx *core.Scope) base.NavPage {
	kit.Steady(cx, func() bool { return len(l.selected.Get()) > 0 })
	width := core.NewSignal(cx, core.Points(0))
	narrow := core.NewMemo(cx, func() bool { return width.Get() < kit.CompactWidth })
	hint := map[Kind]string{IPs: locales.StartOfAddress(cx), Hostnames: locales.SearchHostnames(cx), ASNs: locales.WholeNumber(cx), Redirects: locales.SearchUrls(cx)}[l.list.Kind]
	children := []core.Node{
		core.Show{When: func() bool { return len(l.selected.Get()) > 0 }, Then: l.selection,
			Else: func(cx *core.Scope) core.Node { return kit.Bar(kit.Search(cx, l.typed, hint)) }},
		kit.Async[Page]{Resource: l.first, IsEmpty: func(p Page) bool { return len(p.Items) == 0 }, Empty: core.Dynamic(l.empty),
			Then: func(cx *core.Scope, get func() Page) core.Node {
				return core.VStack(ui.FillRest, core.Dynamic(func(cx *core.Scope) core.Node { return l.table(cx, get, narrow.Get()) }), l.foot(cx, get))
			}},
		l.adding.dialog(cx), l.item.dialog(cx),
	}
	label := locales.AddItems(cx)
	add := l.adding.start
	if l.list.Kind == Redirects {
		children = append([]core.Node{l.strip(cx, l.list.Name)}, children...)
		label, add = locales.AddRedirect(cx), func() { l.item.edit(Item{Redirect: Redirect{Status: Statuses[0], KeepPath: true}}) }
	}
	return kit.Page{Title: l.list.Name, Back: func() { l.nav.Pop(1) }, TestID: "items", Body: core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: children},
		Actions: []core.Node{kit.Refresh(cx, l.first.Loading, l.reload), l.menu(cx), kit.New(ui.Button{Text: label, Icon: lucide.Plus, TestID: "add-items", OnPress: add})}}.Screen(cx)
}

// reload loads the items anew, and what counts them.
func (l *listPage) reload() {
	l.selected.Set(map[string]string{})
	l.first.Refetch()
	l.lists.Refetch()
	if l.list.Kind == Redirects {
		l.rules.Refetch()
	}
}

// now is the list as it was last loaded.
func (l *listPage) now() List {
	all := core.Untracked(l.cx, func() []List { all, _ := l.lists.Get(); return all })
	if i := slices.IndexFunc(all, func(o List) bool { return o.ID == l.list.ID }); i >= 0 {
		return all[i]
	}
	return l.list
}

func (l *listPage) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	place := kit.DashConfigurations
	if l.list.Kind == Redirects {
		place = kit.DashRedirects
	}
	items := []core.Node{kit.InDashboard(cx, place.In(l.AccountID))}
	if l.list.Kind == Redirects {
		items = append(items, ui.MenuItem{Text: locales.Import(cx), Icon: lucide.FileUp, TestID: "import", OnSelect: l.adding.start})
	} else {
		items = append(items, ui.MenuItem{Text: locales.CopyExpression(cx), Icon: lucide.Copy, TestID: "copy-expression", OnSelect: func() {
			cx.SetClipboard(l.list.Expression())
			kit.Notify(cx, locales.Copied(cx))
		}})
	}
	return kit.More(open, locales.More(cx), append(items,
		ui.MenuItem{Text: locales.EditDescription(cx), Icon: lucide.Pencil, TestID: "describe", OnSelect: func() { l.edit(l.now()) }},
		ui.MenuItem{Text: locales.DeleteList(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-list", OnSelect: func() {
			text := locales.DeleteText(l.page.cx)
			if n := l.now().Rules; n > 0 {
				text = locales.DeleteUsed(l.page.cx, n)
			}
			l.confirm.AskTyped(l.list.Name, locales.DeleteTitle(l.page.cx, l.list.Name), text, locales.DeleteList(l.page.cx),
				func(ctx context.Context) error { return l.client.Delete(ctx, l.AccountID, l.list.ID) }, func() {
					kit.Notify(l.page.cx, locales.Deleted(l.page.cx))
					l.nav.Remove(func(o List) bool { return o.ID == l.list.ID })
					l.lists.Refetch()
				})
		}})...)
}

func (l *listPage) empty(cx *core.Scope) core.Node {
	if q := l.search.Get(); q != "" {
		return kit.Blank{Icon: lucide.SearchX, Title: locales.NoItemMatch(cx, q), TestID: "no-item-match"}
	}
	return kit.Blank{Icon: lucide.ListChecks, Title: locales.NoItems(cx), TestID: "no-items"}
}

// table is the loaded items. Their checkboxes lead in a wide table, and end the row where its columns stack.
func (l *listPage) table(cx *core.Scope, get func() Page, narrow bool) core.Node {
	check := kit.Column[Item]{Width: 16, Trailing: true, Cell: func(cx *core.Scope, row func() Item) core.Node {
		return ui.Checkbox{LabelFunc: func() string { return locales.Select(cx, row().Value) }, Checked: func() bool { _, on := l.selected.Get()[row().ID]; return on },
			OnChange: func(on bool) { l.choose(on, core.Untracked(cx, row)) }}
	}}
	value := kit.Column[Item]{Title: locales.Address(cx), Flex: 2, Text: func(i Item) string { return i.Value }}
	comment := kit.Column[Item]{Title: locales.Description(cx), Flex: 3, Text: func(i Item) string { return i.Comment }}
	columns := []kit.Column[Item]{value, comment}
	switch l.list.Kind {
	case Hostnames:
		columns[0].Title = locales.Hostname(cx)
		columns[0].Text = func(i Item) string {
			if i.Apex {
				return i.Value + ", " + strings.TrimPrefix(i.Value, "*.")
			}
			return i.Value
		}
	case ASNs:
		columns[0].Title = locales.Asn(cx)
	case Redirects:
		columns[0].Title, columns[0].Flex = locales.SourceUrl(cx), 3
		comment.Wide, comment.Flex = true, 2
		columns = []kit.Column[Item]{columns[0], {Title: locales.TargetUrl(cx), Flex: 3, Text: func(i Item) string { return i.Redirect.Target }},
			{Title: locales.Status(cx), Width: 52, Wide: true, Text: func(i Item) string { return strconv.Itoa(i.Redirect.Status) }}, comment}
	}
	if narrow {
		columns = append(columns, check)
	} else {
		// The table mutes every column after the first, which the checkboxes are here.
		text := columns[0].Text
		columns[0].Cell = func(_ *core.Scope, row func() Item) core.Node {
			return core.Text{ContentFunc: func() string { return text(row()) }, MaxLines: 1, Style: ui.TypeLabel}
		}
		columns = append([]kit.Column[Item]{check}, append(columns, kit.Column[Item]{Title: locales.Modified(cx), Width: 110, Text: func(i Item) string { return kit.Ago(cx, i.Modified) }})...)
	}
	return kit.Table[Item]{TestID: "item", Label: l.list.Name, Paged: true, Rows: func() []Item { return get().Items }, Key: func(i Item) string { return i.ID }, Name: func(i Item) string { return i.Value },
		Acts: func(i Item) []kit.Act {
			_, on := l.selected.Get()[i.ID]
			return []kit.Act{kit.Picking(cx, on, func(on bool) { l.choose(on, i) })}
		},
		OnOpen: l.item.edit, Columns: columns}
}

func (l *listPage) choose(on bool, items ...Item) {
	next := maps.Clone(l.selected.GetUntracked())
	for _, i := range items {
		if on {
			next[i.ID] = i.Value
		} else {
			delete(next, i.ID)
		}
	}
	l.selected.Set(next)
}

// selection takes the search field's place while items are selected.
func (l *listPage) selection(cx *core.Scope) core.Node {
	all := func() bool { p, _ := l.first.Get(); return len(l.selected.Get()) == len(p.Items) }
	return kit.Bar(
		ui.Checkbox{Label: locales.SelectAll(cx), Checked: all, Indeterminate: func() bool { return !all() }, TestID: "select-all", OnChange: func(on bool) {
			if !on {
				l.selected.Set(map[string]string{})
				return
			}
			now, _ := l.loaded()
			l.choose(true, now.Items...)
		}},
		core.Text{ContentFunc: func() string { return locales.Selected(cx, len(l.selected.Get())) }, Style: ui.TypeLabel, TestID: "selected"},
		core.Spacer(),
		// An icon, as a phone has no room for more words.
		ui.IconButton{Icon: lucide.X, Label: locales.ClearSelection(cx), TestID: "clear-selection", OnPress: func() { l.selected.Set(map[string]string{}) }},
		ui.Button{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.ButtonDanger, TestID: "delete-items", OnPress: func() { l.remove(l.selected.GetUntracked()) }},
	)
}

// remove asks, naming the first few of the items, whose values are by their IDs.
func (l *listPage) remove(items map[string]string) {
	values := slices.Sorted(maps.Values(items))
	const named = 3
	text := i18n.FormatList(l.cx.Env().Language(), values[:min(len(values), named)], i18n.Conjunction, i18n.LongWidth)
	if len(values) > named {
		text = locales.AndMore(l.page.cx, strings.Join(values[:named], ", "), kit.Count(l.page.cx, float64(len(values)-named)))
	}
	ids := slices.Collect(maps.Keys(items))
	l.confirm.Ask(locales.DeleteItemsTitle(l.page.cx, len(values)), text, kit.DeleteLabel(l.page.cx),
		l.told(func(ctx context.Context) error { return l.client.Remove(ctx, l.AccountID, l.list.ID, ids) }),
		func() {
			kit.Notify(l.page.cx, locales.Deleted(l.page.cx))
			l.gone(items)
			l.lists.Refetch()
		})
}

// foot counts the loaded items and asks for the next ones.
func (l *listPage) foot(cx *core.Scope, get func() Page) core.Node {
	return core.HStack(core.Style{Gap: 12, MinHeight: core.Pt(40), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine},
		core.Text{TestID: "count", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1}), ContentFunc: func() string {
			count := countText(cx, l.list.Kind, len(get().Items))
			if get().Cursor != "" {
				return locales.First(cx, count)
			}
			return count
		}},
		core.Show{When: func() bool { return get().Cursor != "" }, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.LoadMore(cx), Variant: ui.ButtonSecondary, Busy: l.more.Busy, OnPress: l.loadMore, TestID: "load-more"}
		}},
	)
}

// loaded is what the table shows, read without following it, and whether it is there and not on its way again.
func (l *listPage) loaded() (now Page, ok bool) {
	l.cx.Untrack(func() {
		now, ok = l.first.Get()
		ok = ok && !l.first.Loading()
	})
	return now, ok
}

func (l *listPage) loadMore() {
	last, ok := l.loaded()
	if !ok {
		return
	}
	q := Query{Search: l.search.GetUntracked(), Cursor: last.Cursor}
	var next Page
	l.more.Run(func(ctx context.Context) (err error) {
		next, err = l.client.Items(ctx, l.AccountID, l.list.ID, q)
		return err
	}, func() {
		// Another search or a refresh may have come first, and these items belong to neither.
		if now, ok := l.loaded(); ok && now.Cursor == q.Cursor && l.search.GetUntracked() == q.Search {
			l.first.Mutate(Page{Items: slices.Concat(now.Items, next.Items), Cursor: next.Cursor})
		}
	})
}

// put is kit.Put for the items, which are loaded a page at a time.
func (l *listPage) put(saved Item) {
	now := core.Untracked(l.cx, func() Page { p, _ := l.first.Get(); return p })
	if i := slices.IndexFunc(now.Items, func(o Item) bool { return o.ID == saved.ID }); i >= 0 {
		now.Items = slices.Clone(now.Items)
		now.Items[i] = saved
		l.first.Mutate(now)
	}
}

// gone takes deleted items off the table, which keeps the others that were loaded. Without a table to change, or with nothing left in it but more to come, the items load again.
func (l *listPage) gone(items map[string]string) {
	l.selected.Set(map[string]string{})
	now, ok := Page{}, false
	l.cx.Untrack(func() {
		now, ok = l.first.Get()
		ok = ok && l.first.Err() == nil
	})
	now.Items = slices.DeleteFunc(slices.Clone(now.Items), func(i Item) bool { _, deleted := items[i.ID]; return deleted })
	if !ok || len(now.Items) == 0 && now.Cursor != "" {
		l.first.Refetch()
		return
	}
	kit.Settle(l.cx, l.first, now)
}
