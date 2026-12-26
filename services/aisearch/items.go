package aisearch

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aisearch/locales"
)

// read returns the instance's items from the first on, one page at least, until it has wanted of them.
func (x *instancePage) read(ctx context.Context, q ItemQuery, wanted int) (ItemPage, error) {
	var all ItemPage
	for page := 1; ; page++ {
		next, err := x.client.Items(ctx, x.AccountID, x.ref, q, page)
		if err != nil {
			return ItemPage{}, err
		}
		if all = joined(all, next); len(all.Items) >= min(wanted, all.Total) {
			return all, nil
		}
	}
}

// joined is all with the items of next that it lacks: a change elsewhere moves some from one page to the next.
func joined(all, next ItemPage) ItemPage {
	had := make(map[string]bool, len(all.Items))
	for _, i := range all.Items {
		had[i.ID] = true
	}
	fresh := slices.DeleteFunc(slices.Clone(next.Items), func(i Item) bool { return had[i.ID] })
	items := slices.Concat(all.Items, fresh)
	if len(fresh) == 0 {
		// A page of nothing new is the end, whatever the count says.
		return ItemPage{Items: items, Total: len(items)}
	}
	return ItemPage{Items: items, Total: next.Total}
}

// loaded is what the list shows, read without following it, and whether it is there and not on its way again.
func (x *instancePage) loaded() (now ItemPage, ok bool) {
	x.cx.Untrack(func() {
		now, ok = x.items.Get()
		ok = ok && !x.items.Loading()
	})
	return now, ok
}

func (x *instancePage) loadMore() {
	last, ok := x.loaded()
	if !ok {
		return
	}
	q, words := x.query.GetUntracked(), locales.For(x.cx)
	page := (len(last.Items)+itemsPerPage-1)/itemsPerPage + 1
	var next ItemPage
	x.more.Run(func(ctx context.Context) (err error) {
		next, err = x.client.Items(ctx, x.AccountID, x.ref, q, page)
		return explained(words, err)
	}, func() {
		// A reload or another search may have come first, and these belong to the list before it.
		if now, ok := x.loaded(); ok && x.query.GetUntracked() == q && len(now.Items) == len(last.Items) {
			x.items.Mutate(joined(now, next))
		}
	})
}

// typing is how long a search waits for the next letter.
const typing = 300 * time.Millisecond

func (x *instancePage) itemsTab(cx *core.Scope) core.Node {
	text := core.NewSignal(cx, x.query.GetUntracked().Search)
	stop := func() bool { return false }
	core.Watch(cx, func() string { return strings.TrimSpace(text.Get()) }, func(typed string) {
		stop()
		stop = x.cx.AfterFunc(typing, func() { x.ask(func(q *ItemQuery) { q.Search = typed }) })
	})
	options := []ui.Option[Status]{{Label: locales.All(cx), TestID: "status-all"}}
	for _, s := range Statuses {
		options = append(options, ui.Option[Status]{Value: s, Label: statusName(cx, s), TestID: "status-" + string(s)})
	}
	return core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, text, locales.FilterItems(cx)), ui.Select[Status]{Options: options, Value: func() Status { return x.query.Get().Status }, Label: locales.State(cx), TestID: "status",
			OnChange: func(s Status) { x.ask(func(q *ItemQuery) { q.Status = s }) }, Style: core.Style{Width: core.Pt(130), FlexShrink: core.NoShrink}}),
		kit.Async[ItemPage]{Resource: x.items, Then: func(cx *core.Scope, get func() ItemPage) core.Node {
			return core.VStack(ui.FillRest, x.itemTable(cx, func() []Item { return get().Items }),
				core.Show{When: func() bool { return len(get().Items) > 0 }, Then: func(cx *core.Scope) core.Node { return x.foot(cx, get) }})
		}},
	)
}

// ask changes what the list is of, which starts at its first page again.
func (x *instancePage) ask(change func(*ItemQuery)) {
	q := x.query.GetUntracked()
	change(&q)
	x.wanted.Store(0)
	x.query.Set(q)
}

func (x *instancePage) itemTable(cx *core.Scope, rows func() []Item) core.Node {
	empty := core.Dynamic(func(cx *core.Scope) core.Node {
		if x.query.Get() == (ItemQuery{}) {
			return kit.Blank{Icon: lucide.FileSearch, Title: locales.NoItems(cx), TestID: "no-items"}
		}
		return kit.Blank{Icon: lucide.SearchX, Title: locales.NoItemMatch(cx), TestID: "no-item-match"}
	})
	return kit.Table[Item]{TestID: "item", Label: locales.Items(cx), Paged: true, Rows: rows, Key: func(i Item) string { return i.ID }, Empty: empty,
		OnOpen: func(i Item) {
			x.item.Set(i)
			x.asked.Set(true)
		},
		Columns: []kit.Column[Item]{
			{Title: locales.Name(cx), Flex: 3, Text: func(i Item) string { return i.Key }},
			{Title: locales.Problem(cx), Flex: 2, Text: func(i Item) string { return i.Problem }},
			{Title: locales.Size(cx), Width: 88, End: true, Wide: true, Text: func(i Item) string { return size(cx, i) }},
			{Title: locales.State(cx), Width: 88, Trailing: true, Text: func(i Item) string { return statusName(cx, i.Status) }},
		}}
}

func size(cx *core.Scope, i Item) string {
	if i.Size == 0 {
		return ""
	}
	return kit.Bytes(cx, float64(i.Size))
}

// statusName is a status, or as the API has it when newer than this package.
func statusName(cx *core.Scope, s Status) string {
	switch s {
	case Queued:
		return locales.Waiting(cx)
	case Running:
		return locales.Indexing(cx)
	case Completed:
		return locales.Indexed(cx)
	case Failed:
		return locales.Failed(cx)
	case Skipped:
		return locales.Skipped(cx)
	case Outdated:
		return locales.Outdated(cx)
	}
	return string(s)
}

func (x *instancePage) foot(cx *core.Scope, get func() ItemPage) core.Node {
	more := func() bool { p := get(); return len(p.Items) < p.Total }
	return core.HStack(core.Style{Gap: 12, MinHeight: core.Pt(40), Padding: core.Symmetric(4, kit.Gutter), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine},
		core.Text{TestID: "items-shown", Style: caption.Merge(core.Style{FlexGrow: 1}), ContentFunc: func() string {
			if p := get(); more() {
				return locales.ShownOf(cx, kit.Count(cx, float64(len(p.Items))), kit.Count(cx, float64(p.Total)))
			}
			return locales.Shown(cx, len(get().Items))
		}},
		core.Show{When: more, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.LoadMore(cx), Variant: ui.ButtonSecondary, Busy: x.more.Busy, OnPress: x.loadMore, TestID: "load-more"}
		}},
	)
}

// tall is a scroll for what may be taller than the window, which a centred dialog clips.
func tall(cx *core.Scope, children ...core.Node) core.Node {
	return core.Scroll{StyleFunc: func() core.Style { return core.Style{MaxHeight: core.Pt(max(cx.Env().Window().Height-190, 160))} }, Children: children}
}

// itemDialog shows an item with its log, which says more of what went wrong than the item's code.
func (x *instancePage) itemDialog(cx *core.Scope) core.Node {
	again := kit.NewTask(cx)
	return kit.Info{Open: x.asked, Title: locales.Item(cx), TestID: "item-info", Children: []core.Node{tall(cx, core.Dynamic(func(cx *core.Scope) core.Node {
		i := x.item.Get()
		rows := []core.Node{kit.Value(cx, locales.Name(cx), func() string { return i.Key }), ui.FormRow{Title: locales.State(cx), Value: func() string { return statusName(cx, i.Status) }}}
		if i.Problem != "" {
			rows = append(rows, ui.FormRow{Title: locales.Problem(cx), Detail: i.Problem, TestID: "item-problem"})
		}
		if i.Size > 0 {
			rows = append(rows, ui.FormRow{Title: locales.Size(cx), Value: func() string { return size(cx, i) }})
		}
		if i.Chunks > 0 {
			rows = append(rows, ui.FormRow{Title: locales.Chunks(cx), Value: func() string { return kit.Count(cx, float64(i.Chunks)) }})
		}
		if !i.Seen.IsZero() {
			rows = append(rows, ui.FormRow{Title: locales.LastSeen(cx), Value: func() string { return kit.Ago(cx, i.Seen) }})
		}
		rows = append(rows, ui.FormRow{Title: locales.IndexAgain(cx), Variant: ui.FormRowAccent, Disabled: again.Busy, TestID: "index-again", OnPress: func() { x.reindex(again, i) }})
		return core.VStack(core.Style{Gap: 16}, ui.FormSection{Children: rows}, x.events())
	}))}}
}

func (x *instancePage) events() core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if x.log.State() == core.ResourceErrored {
			return kit.Trouble(cx, x.log.Err, x.log.Refetch)
		}
		list, ok := x.log.Get()
		if !ok || x.log.Loading() {
			return core.View{Style: core.Style{AlignItems: core.AlignCenter, Padding: core.All(8)}, Children: []core.Node{ui.Spinner{Size: 16, Label: locales.Log(cx)}}}
		}
		if len(list) == 0 {
			return nil
		}
		rows := make([]core.Node, len(list))
		for i, e := range list {
			rows[i] = ui.FormRow{Title: cmp.Or(e.Message, e.Problem, e.Action), Detail: kit.Time(cx, e.At), TestID: "event"}
		}
		return ui.FormSection{Title: locales.Log(cx), Children: rows}
	})
}

func (x *instancePage) reindex(task *kit.Task, i Item) {
	words := locales.For(x.cx)
	task.Run(func(ctx context.Context) error {
		return explained(words, x.client.Reindex(ctx, x.AccountID, x.ref, i.ID))
	}, func() {
		kit.Notify(x.page.cx, locales.IndexingAgain(x.page.cx))
		if x.item.GetUntracked().ID == i.ID {
			x.asked.Set(false)
		}
		x.reload()
	})
}
