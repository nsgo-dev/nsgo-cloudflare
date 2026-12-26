package kv

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/kv/locales"
)

// metrics is the numbers of a namespace.
type metrics struct {
	*kit.Metrics
	operations *core.Resource[Operations]
	storage    *core.Resource[Storage]
}

// plot is s for the chart.
func (s Series) plot() kit.Series {
	return kit.Series{Hourly: s.Period == Last24Hours, Times: s.Times, Values: s.Values}
}

// newMetrics loads the numbers once shows holds, and from then on with each period.
func newMetrics(cx *core.Scope, k *keysPage, shows func() bool) *metrics {
	m := &metrics{Metrics: kit.NewMetrics(cx)}
	m.Untitled = true
	shown := false
	period := func() (Period, bool) {
		shown = shown || shows()
		return Period(m.Period.Get()), shown
	}
	m.operations = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Operations, error) {
		return k.client.Operations(ctx, k.AccountID, k.ns.ID, at)
	})
	m.storage = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Storage, error) {
		return k.client.Storage(ctx, k.AccountID, k.ns.ID, at)
	})
	count := func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }
	operations := func(id string, title func(cx *core.Scope) string, series func(o Operations) Series) kit.Metric {
		return kit.Metric{ID: id, Title: title, Text: count, Whole: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.operations, func(o Operations) (float64, bool) { return series(o).Total, true }),
			Body:  kit.BodyOf(m.operations, func(o Operations) (kit.Series, bool) { s := series(o); return s.plot(), s.Total > 0 })}
	}
	m.All = []kit.Metric{
		operations("reads", func(cx *core.Scope) string { return locales.Reads(cx) }, func(o Operations) Series { return o.Reads }),
		operations("writes", func(cx *core.Scope) string { return locales.Writes(cx) }, func(o Operations) Series { return o.Writes }),
		operations("deletes", func(cx *core.Scope) string { return locales.Deletes(cx) }, func(o Operations) Series { return o.Deletes }),
		operations("lists", func(cx *core.Scope) string { return locales.Lists(cx) }, func(o Operations) Series { return o.Lists }),
		{ID: "keys", Title: func(cx *core.Scope) string { return locales.Keys(cx) }, Text: count, Whole: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.storage, func(s Storage) (float64, bool) { return s.Keys.Total, s.Measured }), Body: kit.BodyOf(m.storage, func(s Storage) (kit.Series, bool) { return s.Keys.plot(), s.Measured })},
		{ID: "storage", Title: func(cx *core.Scope) string { return locales.Storage(cx) }, Text: func(cx *core.Scope, v float64) string { return kit.Bytes(cx, v) }, Bytes: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.storage, func(s Storage) (float64, bool) { return s.Bytes.Total, s.Measured }), Body: kit.BodyOf(m.storage, func(s Storage) (kit.Series, bool) { return s.Bytes.plot(), s.Measured })},
	}
	return m
}

func (m *metrics) loading() bool { return m.operations.Loading() || m.storage.Loading() }

func (m *metrics) refetch() {
	m.operations.Refetch()
	m.storage.Refetch()
}
