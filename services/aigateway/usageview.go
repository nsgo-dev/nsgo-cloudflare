package aigateway

import (
	"cmp"
	"context"
	"math"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
)

// history is what went through a gateway over a period: its numbers over time, and for which providers and models.
type history struct {
	*kit.Metrics
	usage *core.Resource[Usage]
	// models has the list count by model, and not by provider.
	models *core.Signal[bool]
}

// newHistory loads once wanted is set.
func newHistory(cx *core.Scope, client *Client, id string, wanted func() bool) *history {
	h := &history{Metrics: kit.NewMetrics(cx), models: core.NewSignal(cx, false)}
	h.usage = core.NewResource(cx, func() (Period, bool) { return Period(h.Period.Get()), wanted() }, func(ctx context.Context, at Period, _ core.ResourceInfo) (Usage, error) {
		return client.Usage(ctx, id, at)
	})
	metric := func(m kit.Metric, of func(Counts) float64) kit.Metric {
		m.Total = kit.TotalOf(h.usage, func(u Usage) (float64, bool) { return of(u.Total), u.Total.Requests > 0 })
		m.Body = kit.BodyOf(h.usage, func(u Usage) (kit.Series, bool) {
			s := kit.Series{Hourly: u.Period == Last24Hours, Times: u.Times, Values: make([]float64, len(u.Each))}
			for i, c := range u.Each {
				s.Values[i] = of(c)
			}
			return s, of(u.Total) > 0
		})
		return m
	}
	count := func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }
	h.All = []kit.Metric{
		metric(kit.Metric{ID: "requests", Title: func(cx *core.Scope) string { return locales.Requests(cx) }, Text: count, Whole: true, Color: core.ColorAccent}, func(c Counts) float64 { return c.Requests }),
		metric(kit.Metric{ID: "tokens", Title: func(cx *core.Scope) string { return locales.Tokens(cx) }, Text: count, Whole: true, Color: core.ColorAccent}, Counts.Tokens),
		metric(kit.Metric{ID: "cost", Title: func(cx *core.Scope) string { return locales.Cost(cx) }, Text: func(_ *core.Scope, v float64) string { return dollars(v) }, Color: core.ColorAccent}, func(c Counts) float64 { return c.Cost }),
		metric(kit.Metric{ID: "errors", Title: func(cx *core.Scope) string { return locales.Errors(cx) }, Text: count, Whole: true, Color: core.ColorDanger}, func(c Counts) float64 { return c.Errors }),
		metric(kit.Metric{ID: "cache-rate", Title: func(cx *core.Scope) string { return locales.CacheRate(cx) }, Text: percent, Color: core.ColorAccent}, Counts.CacheRate),
	}
	return h
}

// dollars writes a sum of costs, which three digits are enough for below a dollar, and 0 as such.
func dollars(v float64) string {
	if v <= 0 {
		return "$0"
	}
	if v < 1 {
		unit := math.Pow(10, math.Floor(math.Log10(v))-2)
		v = math.Round(v/unit) * unit
	}
	return costText(v)
}

func percent(cx *core.Scope, v float64) string {
	return i18n.FormatNumberWith(cx.Env().Language(), v, i18n.NumberOptions{Percent: true, MaxFraction: 1})
}

func (h *history) view(cx *core.Scope) core.Node {
	some := core.NewMemo(cx, func() bool {
		u, ok := h.usage.Get()
		return ok && h.usage.State() != core.ResourceErrored && len(u.Models) > 0
	})
	return kit.Scroll(h.Metrics, core.Show{When: some.Get, Then: func(cx *core.Scope) core.Node {
		return core.VStack(core.Style{Gap: 10, AlignItems: core.AlignStretch},
			core.HStack(core.Style{}, ui.Tabs[bool]{Size: ui.SizeSmall, Label: locales.CountBy(cx), Value: h.models.Get, OnChange: h.models.Set, TestID: "count-by",
				Options: []ui.Option[bool]{{Label: locales.Providers(cx), TestID: "by-provider"}, {Value: true, Label: locales.Models(cx), TestID: "by-model"}}}),
			core.Dynamic(h.ranking))
	}})
}

// ranking has a row for each provider or model: how many requests, what part of all, and what they took.
func (h *history) ranking(cx *core.Scope) core.Node {
	u, _ := h.usage.Get()
	list := u.Providers()
	if h.models.Get() {
		list = u.Models
	}
	rows := make([]core.Node, len(list))
	for i, one := range list {
		row := ui.FormRow{Title: ProviderName(one.Provider), Detail: locales.Took(cx, kit.Count(cx, one.Tokens()), dollars(one.Cost)), TestID: "rank-" + strconv.Itoa(i+1)}
		if h.models.Get() {
			row.Title, row.Detail = one.Model, cmp.Or(row.Title, locales.Unnamed(cx))+" · "+row.Detail
		}
		row.Title = cmp.Or(row.Title, locales.Unnamed(cx))
		// The two are sampled apart, so a list may be ahead.
		share := kit.Count(cx, one.Requests) + " · " + percent(cx, min(one.Requests/max(u.Total.Requests, 1), 1))
		row.Control = kit.Aside(func() string { return share })
		rows[i] = row
	}
	return ui.FormSection{TestID: "ranking", Children: rows}
}
