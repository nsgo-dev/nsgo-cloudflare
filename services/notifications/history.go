package notifications

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/notifications/locales"
)

// batch is what has been read of the history from since until before.
type batch struct {
	since, before time.Time
	records       []Record
	// pages is how many were read, and more whether there may be another.
	pages int
	more  bool
}

// historyTab is what was sent, by how long ago.
type historyTab struct {
	*page
	// days is the length of the period up to now.
	days  *core.Signal[int]
	first *core.Resource[batch]
	// all is first with the pages after it.
	all  *core.Signal[batch]
	more *kit.Task
	// wanted is whether the list asked for more, which it does once for as many rows, while that could not be had.
	wanted bool
	// lists counts the times the list began anew.
	lists int
}

func newHistoryTab(p *page) *historyTab {
	h := &historyTab{page: p, days: core.NewSignal(p.cx, 7), all: core.NewSignalFunc(p.cx, batch{}, nil), more: kit.NewTask(p.cx)}
	h.first = core.NewResource(p.cx, func() (int, bool) { _, ok := p.when(tabHistory)(); return h.days.Get(), ok }, func(ctx context.Context, days int, _ core.ResourceInfo) (batch, error) {
		b := batch{before: time.Now(), pages: 1}
		b.since = b.before.AddDate(0, 0, -days)
		var err error
		b.records, b.more, err = p.client.History(ctx, p.AccountID, b.since, b.before, 1)
		return b, err
	})
	p.cx.Effect(func() {
		b, _ := h.first.Get()
		h.lists++
		h.wanted = h.more.Stop() || h.wanted
		h.more.Reset()
		h.all.Set(b)
		if h.wanted {
			h.wanted = false
			p.cx.Post(h.loadMore)
		}
	})
	return h
}

// loadMore adds the page after the last one.
func (h *historyTab) loadMore() {
	b, list := h.all.GetUntracked(), h.lists
	if core.Untracked(h.cx, h.first.Loading) {
		h.wanted = true
		return
	}
	if !b.more {
		return
	}
	var next []Record
	var more bool
	h.more.RunQuiet(func(ctx context.Context) (err error) {
		next, more, err = h.client.History(ctx, h.AccountID, b.since, b.before, b.pages+1)
		return err
	}, func() {
		// Another period, or a refresh, has begun a new list meanwhile.
		if h.lists != list {
			return
		}
		b.records = append(slices.Clone(b.records), next...)
		b.pages, b.more = b.pages+1, more
		h.all.Set(b)
	})
}

// viaText is the way a record was sent.
func viaText(cx *core.Scope, mechanism string) string {
	switch mechanism {
	case ByEmail:
		return locales.Email(cx)
	case ByWebhook:
		return locales.Webhook(cx)
	case ByPagerDuty:
		return locales.PagerDuty(cx)
	}
	return plain(mechanism)
}

// targetText is who a record went to, by name where it has an ID of one.
func (p *page) targetText(cx *core.Scope, r Record) string {
	switch r.Mechanism {
	case ByWebhook:
		list, _ := p.webhooks.Get()
		if i := slices.IndexFunc(list, func(w Webhook) bool { return w.ID == r.Target }); i >= 0 {
			return list[i].Name
		}
	case ByPagerDuty:
		list, _ := p.services.Get()
		if i := slices.IndexFunc(list, func(s Service) bool { return s.ID == r.Target }); i >= 0 {
			return list[i].Name
		}
	}
	return cmp.Or(r.Target, viaText(cx, r.Mechanism))
}

func (h *historyTab) view(cx *core.Scope) core.Node {
	period := func(days int, text string) ui.Option[int] { return ui.Option[int]{Value: days, Label: text} }
	rows := func() []Record {
		seen := map[string]bool{}
		var list []Record
		for _, r := range h.all.Get().records {
			if r.ID == "" || !seen[r.ID] {
				seen[r.ID] = true
				list = append(list, r)
			}
		}
		slices.SortStableFunc(list, func(a, b Record) int { return b.Sent.Compare(a.Sent) })
		return list
	}
	short := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return kit.Date(cx, t.Local(), "MMMdjm")
	}
	return core.VStack(ui.FillRest,
		kit.Bar(ui.Select[int]{Options: []ui.Option[int]{period(1, locales.LastDay(cx)), period(7, locales.LastWeek(cx)), period(30, locales.LastMonth(cx)), period(90, locales.LastQuarter(cx))},
			Value: h.days.Get, OnChange: h.days.Set, Label: locales.Period(cx), TestID: "period"}),
		kit.Async[batch]{Resource: h.first, Then: func(cx *core.Scope, _ func() batch) core.Node {
			return kit.Table[Record]{TestID: "record", Label: locales.History(cx), Rows: rows, Key: func(r Record) string { return r.ID }, OnOpen: func(r Record) { h.nav.Push(route{record: &r}) }, OnLoadMore: h.loadMore,
				Empty: kit.Blank{Icon: lucide.ScrollText, Title: locales.NoHistory(cx), TestID: "no-history"},
				Columns: []kit.Column[Record]{
					{Title: locales.Name(cx), Flex: 3, Text: func(r Record) string { return cmp.Or(r.Name, h.typeText(r.Type)) }},
					{Title: locales.Type(cx), Flex: 3, Wide: true, Text: func(r Record) string { return h.typeText(r.Type) }},
					{Title: locales.Recipients(cx), Flex: 3, Text: func(r Record) string { return h.targetText(cx, r) }},
					{Title: locales.Time(cx), Width: 128, Trailing: true, Text: func(r Record) string { return short(r.Sent) }},
				}}
		}}, kit.Trouble(cx, h.more.Err, h.loadMore))
}

// recordPage is all there is to something that was sent.
func (p *page) recordPage(cx *core.Scope, r Record) base.NavPage {
	rows := []core.Node{
		ui.FormRow{Title: locales.Type(cx), Value: func() string { return p.typeText(r.Type) }},
		ui.FormRow{Title: locales.Recipients(cx), Value: func() string { return p.targetText(cx, r) }},
		ui.FormRow{Title: locales.Via(cx), Value: func() string { return viaText(cx, r.Mechanism) }},
		ui.FormRow{Title: locales.Time(cx), Value: func() string { return kit.Time(cx, r.Sent) }},
	}
	if r.Description != "" {
		rows = append(rows, ui.FormRow{Title: locales.Description(cx), Detail: r.Description})
	}
	parts := []core.Node{ui.FormSection{Children: rows}}
	if r.Body != "" {
		title := locales.Message(cx)
		parts = append(parts, core.VStack(core.Style{Gap: 6},
			core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween, Padding: core.Symmetric(0, kit.Gutter)},
				core.Text{Content: title, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), Role: core.RoleHeader}, kit.CopyButton(cx, title, func() string { return r.Body })),
			core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(8, kit.Gutter)}, Children: []core.Node{
				core.Text{Content: r.Body, Label: title, Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: "record-body"}}}))
	}
	return kit.Page{Title: cmp.Or(r.Name, p.typeText(r.Type)), Back: func() { p.nav.Pop(1) }, TestID: "record-page", Actions: []core.Node{kit.DashboardMenu(cx, kit.DashNotifications.In(p.AccountID))}, Body: kit.Scroll(parts...)}.Screen(cx)
}
