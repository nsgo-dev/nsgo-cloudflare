package dns

import (
	"cmp"
	"context"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales"
)

// queriesPage is a page of the view: how many DNS queries the zone got over time, and for which names, of which types and with which answers. A press on one of them has the whole page count only those.
type queriesPage struct {
	*kit.Metrics
	p       *page
	by      *core.Signal[By]
	which   *core.Signal[Asked]
	queries *core.Resource[Queries]
	top     *core.Resource[[]Counted]
}

// counted is which queries the page counts, and what its list counts them by.
type counted struct {
	period Period
	by     By
	which  Asked
}

func (p *page) queries(cx *core.Scope, back func()) kit.Page {
	q := &queriesPage{Metrics: kit.NewMetrics(cx), p: p, by: core.NewSignal(cx, ByName), which: core.NewSignal(cx, Asked{})}
	q.queries = core.NewResource(cx, func() (counted, bool) { return counted{period: Period(q.Period.Get()), which: q.which.Get()}, true }, func(ctx context.Context, w counted, _ core.ResourceInfo) (Queries, error) {
		return p.client.Queries(ctx, p.ZoneID, w.period, w.which)
	})
	q.top = core.NewResource(cx, func() (counted, bool) { return counted{Period(q.Period.Get()), q.by.Get(), q.which.Get()}, true }, func(ctx context.Context, w counted, _ core.ResourceInfo) ([]Counted, error) {
		return p.client.TopQueries(ctx, p.ZoneID, w.period, w.by, w.which)
	})
	metric := func(id string, title func(cx *core.Scope) string, color core.Color, series func(Queries) Series) kit.Metric {
		return kit.Metric{ID: id, Title: title, Text: func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }, Whole: true, Color: color,
			Total: kit.TotalOf(q.queries, func(now Queries) (float64, bool) { return series(now).Total, true }),
			Body: kit.BodyOf(q.queries, func(now Queries) (kit.Series, bool) {
				s := series(now)
				return kit.Series{Hourly: len(s.Times) == 24, Times: s.Times, Values: s.Values}, s.Total > 0
			})}
	}
	q.All = []kit.Metric{
		metric("queries", func(cx *core.Scope) string { return locales.Queries(cx) }, core.ColorAccent, func(now Queries) Series { return now.All }),
		metric("missing", func(cx *core.Scope) string { return locales.QueriesMissing(cx) }, core.ColorAccent, func(now Queries) Series { return now.Missing }),
		metric("failed", func(cx *core.Scope) string { return locales.QueriesFailed(cx) }, core.ColorDanger, func(now Queries) Series { return now.Failed }),
	}
	return kit.Page{Title: locales.Queries(cx), TestID: "queries", Back: back, Body: q.view(cx),
		Actions: []core.Node{kit.Refresh(cx, func() bool { return q.queries.Loading() || q.top.Loading() }, func() { q.queries.Refetch(); q.top.Refetch() })}}
}

func (q *queriesPage) view(cx *core.Scope) core.Node {
	// Without the numbers over time the list would fail for the same reason, and say it again.
	some := core.NewMemo(cx, func() bool {
		now, ok := q.queries.Get()
		return ok && q.queries.State() != core.ResourceErrored && now.All.Total > 0
	})
	option := func(by By, id, label string) ui.Option[By] {
		return ui.Option[By]{Value: by, Label: label, TestID: "by-" + id}
	}
	return kit.Scroll(q.filters(cx), q.Metrics, core.Show{When: some.Get, Then: func(cx *core.Scope) core.Node {
		return core.VStack(core.Style{Gap: 10},
			ui.Tabs[By]{Size: ui.SizeSmall, Label: locales.CountBy(cx), Value: q.by.Get, OnChange: q.by.Set, Options: []ui.Option[By]{option(ByName, "name", locales.Name(cx)), option(ByType, "type", locales.Type(cx)), option(ByAnswer, "answer", locales.Answer(cx))}},
			kit.Async[[]Counted]{Resource: q.top, Style: core.Style{MinHeight: core.Pt(120)}, Then: func(cx *core.Scope, get func() []Counted) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node { return q.ranking(cx, get()) })
			}})
	}})
}

// filters are what the page is narrowed to, each with a button that takes it off.
func (q *queriesPage) filters(cx *core.Scope) core.Node {
	chip := func(id string, text func(Asked) string, off func(*Asked)) core.Node {
		return core.Show{When: func() bool { return text(q.which.Get()) != "" }, Then: func(cx *core.Scope) core.Node {
			now := func() string { return text(q.which.Get()) }
			return ui.Button{TextFunc: now, LabelFunc: func() string { return locales.ShowAll(cx, now()) }, Icon: lucide.X, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, TestID: "only-" + id, Style: core.Style{MaxWidth: core.Pct(100)}, OnPress: func() {
				which := q.which.GetUntracked()
				off(&which)
				q.which.Set(which)
			}}
		}}
	}
	return core.Show{When: func() bool { return q.which.Get() != Asked{} }, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "only", Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
			chip("name", func(a Asked) string { return a.Name }, func(a *Asked) { a.Name = "" }),
			chip("type", func(a Asked) string { return a.Type }, func(a *Asked) { a.Type = "" }),
			chip("answer", func(a Asked) string {
				if a.Answer == "" {
					return ""
				}
				return answerText(cx, a.Answer)
			}, func(a *Asked) { a.Answer = "" })}}
	}}
}

// ranking is a row for each of list: how many queries, and what part of all.
func (q *queriesPage) ranking(cx *core.Scope, list []Counted) core.Node {
	if len(list) == 0 {
		return kit.Blank{Icon: lucide.ChartColumn, Title: locales.NoQueries(cx), TestID: "no-queries"}
	}
	by := q.by.GetUntracked()
	rows := make([]core.Node, len(list))
	for i, one := range list {
		title := one.Value
		switch by {
		case ByName:
			// The root of the DNS has no name.
			title = cmp.Or(title, ".")
		case ByAnswer:
			title = answerText(cx, title)
		}
		row := ui.FormRow{Title: title, TestID: "rank-" + strconv.Itoa(i+1), Value: func() string {
			text := kit.Count(cx, one.Count)
			// The two are counted one after the other, so the list may be ahead.
			if now, _ := q.queries.Get(); now.All.Total > 0 {
				text += " · " + i18n.FormatNumberWith(cx.Env().Language(), min(one.Count/now.All.Total, 1), i18n.NumberOptions{Percent: true, MaxFraction: 1})
			}
			return text
		}}
		if one.Value != "" {
			row.OnPress = func() {
				which := q.which.GetUntracked()
				*[...]*string{&which.Name, &which.Type, &which.Answer}[by] = one.Value
				q.which.Set(which)
			}
		}
		rows[i] = kit.Row(row)
	}
	return ui.FormSection{TestID: "ranking", Children: rows}
}

// answerText says what a response code means, and names it: people look those up.
func answerText(cx *core.Scope, code string) string {
	switch code {
	case NoError:
		return locales.Answered(cx, code)
	case NXDomain:
		return locales.AnswerMissing(cx, code)
	case "SERVFAIL":
		return locales.AnswerFailed(cx, code)
	case "REFUSED":
		return locales.AnswerRefused(cx, code)
	}
	return code
}
