package d1

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1/locales"
)

// metrics is the numbers of a database.
type metrics struct {
	*kit.Metrics
	traffic  *core.Resource[Traffic]
	storage  *core.Resource[Storage]
	insights *insights
}

// plot is s for the chart.
func (s Series) plot() kit.Series {
	return kit.Series{Hourly: s.Period == Last24Hours, Times: s.Times, Values: s.Values}
}

// newMetrics loads the numbers once the tab of them shows.
func newMetrics(cx *core.Scope, d *databasePage) *metrics {
	m := &metrics{Metrics: kit.NewMetrics(cx)}
	m.Untitled = true
	shown := d.on(tabMetrics)
	period := func() (Period, bool) {
		_, ok := shown()
		return Period(m.Period.Get()), ok
	}
	m.traffic = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Traffic, error) {
		return d.client.Traffic(ctx, d.AccountID, d.db.ID, at)
	})
	m.storage = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Storage, error) {
		return d.client.Storage(ctx, d.AccountID, d.db.ID, at)
	})
	m.insights = newInsights(cx, d, period)
	count := func(id string, title func(cx *core.Scope) string, series func(t Traffic) Series) kit.Metric {
		return kit.Metric{ID: id, Title: title, Text: func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }, Whole: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.traffic, func(t Traffic) (float64, bool) { return series(t).Total, true }),
			Body:  kit.BodyOf(m.traffic, func(t Traffic) (kit.Series, bool) { s := series(t); return s.plot(), s.Total > 0 })}
	}
	m.All = []kit.Metric{
		count("rows-read", func(cx *core.Scope) string { return locales.RowsRead(cx) }, func(t Traffic) Series { return t.RowsRead }),
		count("rows-written", func(cx *core.Scope) string { return locales.RowsWritten(cx) }, func(t Traffic) Series { return t.RowsWritten }),
		count("read-queries", func(cx *core.Scope) string { return locales.ReadQueries(cx) }, func(t Traffic) Series { return t.ReadQueries }),
		count("write-queries", func(cx *core.Scope) string { return locales.WriteQueries(cx) }, func(t Traffic) Series { return t.WriteQueries }),
		{ID: "latency", Title: func(cx *core.Scope) string { return locales.Latency(cx) }, Text: milliseconds, Color: core.ColorAccent,
			Total: kit.TotalOf(m.traffic, func(t Traffic) (float64, bool) { return t.Latency.Total, t.ReadQueries.Total+t.WriteQueries.Total > 0 }),
			Body:  kit.BodyOf(m.traffic, func(t Traffic) (kit.Series, bool) { return t.Latency.plot(), t.Latency.Total > 0 })},
		{ID: "storage", Title: func(cx *core.Scope) string { return locales.Size(cx) }, Text: func(cx *core.Scope, v float64) string { return kit.Bytes(cx, v) }, Bytes: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.storage, func(s Storage) (float64, bool) { return s.Bytes.Total, s.Measured }),
			Body:  kit.BodyOf(m.storage, func(s Storage) (kit.Series, bool) { return s.Bytes.plot(), s.Measured })},
	}
	return m
}

func (m *metrics) loading() bool {
	return m.traffic.Loading() || m.storage.Loading() || m.insights.loading()
}

func (m *metrics) refetch() {
	m.traffic.Refetch()
	m.storage.Refetch()
	m.insights.refetch()
}

// view is the tab of the numbers, with the statements behind them.
func (m *metrics) view(cx *core.Scope) core.Node {
	// Without the numbers the statements would fail for the same reason, and say it again.
	some := core.NewMemo(cx, func() bool {
		t, ok := m.traffic.Get()
		return ok && m.traffic.State() != core.ResourceErrored && t.ReadQueries.Total+t.WriteQueries.Total > 0
	})
	return kit.Scroll(m.insights.recommended(cx), m.Metrics, core.Show{When: some.Get, Then: m.insights.statements})
}
