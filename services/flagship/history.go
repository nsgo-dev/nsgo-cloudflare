package flagship

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/flagship/locales"
)

// entries is what has been read of a flag's history, the newest first, and where the rest begins.
type entries struct {
	list []Change
	next string
}

// history is the tab of a flag's changes.
type history struct {
	*detail
	first *core.Resource[entries]
	// all is first with the pages after it.
	all  *core.Signal[entries]
	more *kit.Task
}

func newHistory(d *detail) *history {
	h := &history{detail: d, all: core.NewSignalFunc(d.cx, entries{}, nil), more: kit.NewTask(d.cx)}
	// A change of the flag adds to its history.
	h.first = kit.NewResource(d.cx, d.Session, d.AccountID+"/"+d.id+"/"+d.key, func() (string, bool) { return d.now().Updated.String(), d.tab.Get() == tabHistory }, func(ctx context.Context, _ string, _ core.ResourceInfo) (e entries, err error) {
		e.list, e.next, err = d.client.Changes(ctx, d.AccountID, d.id, d.key, "")
		return e, err
	})
	d.cx.Effect(func() {
		e, _ := h.first.Get()
		h.more.Stop()
		h.more.Reset()
		h.all.Set(e)
	})
	return h
}

func (h *history) loadMore() {
	e := h.all.GetUntracked()
	if e.next == "" {
		return
	}
	var found []Change
	var next string
	h.more.RunQuiet(func(ctx context.Context) (err error) {
		found, next, err = h.client.Changes(ctx, h.AccountID, h.id, h.key, e.next)
		return err
	}, func() {
		if h.all.GetUntracked().next == e.next {
			h.all.Set(entries{list: append(slices.Clone(e.list), found...), next: next})
		}
	})
}

// changeText says what the change at i of the history did, which shows against the one before it.
func (e entries) changeText(cx *core.Scope, i int) string {
	c := e.list[i]
	switch {
	case c.Event == "create":
		return locales.WasCreated(cx)
	case c.Event == "delete":
		return locales.WasDeleted(cx)
	case i+1 >= len(e.list) || c.Event != "update":
		return locales.WasChanged(cx)
	}
	now, was := c.Flag, e.list[i+1].Flag
	var parts []string
	add := func(changed bool, text string) {
		if changed {
			parts = append(parts, text)
		}
	}
	add(now.Enabled && !was.Enabled, locales.WasTurnedOn(cx))
	add(!now.Enabled && was.Enabled, locales.WasTurnedOff(cx))
	add(now.Default != was.Default, locales.DefaultNow(cx, now.Default))
	add(!sameVariations(now.Variations, was.Variations), locales.VariationsChanged(cx))
	add(!slices.EqualFunc(now.Rules, was.Rules, Rule.Equal), locales.RulesChanged(cx))
	add(now.Description != was.Description, locales.DescriptionChanged(cx))
	if len(parts) == 0 {
		return locales.WasChanged(cx)
	}
	text := parts[0]
	for _, p := range parts[1:] {
		text = locales.ListTwo(cx, text, p)
	}
	return text
}

func (h *history) view(cx *core.Scope) core.Node {
	type line struct {
		Change
		at int
	}
	rows := func() []line {
		var list []line
		for i, c := range h.all.Get().list {
			list = append(list, line{c, i})
		}
		return list
	}
	return core.VStack(ui.FillRest,
		kit.Async[entries]{Resource: h.first, IsEmpty: func(e entries) bool { return len(e.list) == 0 }, Empty: kit.Blank{Icon: lucide.ScrollText, Title: locales.NoHistory(cx), TestID: "no-history"}, Then: func(cx *core.Scope, _ func() entries) core.Node {
			return kit.Table[line]{TestID: "change", Label: locales.History(cx), Rows: rows, OnLoadMore: h.loadMore, Key: func(l line) string { return strconv.Itoa(l.at) },
				Columns: []kit.Column[line]{
					{Title: locales.Change(cx), Flex: 3, Lines: 2, Text: func(l line) string {
						if all := h.all.Get(); l.at < len(all.list) {
							return all.changeText(cx, l.at)
						}
						return ""
					}},
					{Title: locales.ChangedBy(cx), Flex: 2, Text: func(l line) string { return cmp.Or(l.Flag.UpdatedBy, "–") }},
					{Title: locales.Time(cx), Width: 128, Trailing: true, Text: func(l line) string {
						if l.Flag.Updated.IsZero() {
							return ""
						}
						return kit.Date(cx, l.Flag.Updated.Local(), "MMMdjm")
					}},
				}}
		}}, kit.Trouble(cx, h.more.Err, h.loadMore))
}
