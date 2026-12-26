package durableobjects

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects/locales"
)

// metrics is the numbers of a namespace, or of one object.
type metrics struct {
	*kit.Metrics
	traffic  *core.Resource[Traffic]
	duration *core.Resource[Series]
	// storage is nil for an object, which Cloudflare does not measure.
	storage *core.Resource[Storage]
}

// plot is s for the chart.
func (s Series) plot() kit.Series {
	return kit.Series{Hourly: s.Period == Last24Hours, Times: s.Times, Values: s.Values}
}

func newMetrics(cx *core.Scope, p *page, ns Namespace, object Target) *metrics {
	m := &metrics{Metrics: kit.NewMetrics(cx)}
	period := func() (Period, bool) { return Period(m.Period.Get()), true }
	m.traffic = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Traffic, error) {
		return p.client.Traffic(ctx, p.AccountID, ns.ID, object, at)
	})
	m.duration = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Series, error) {
		return p.client.Duration(ctx, p.AccountID, ns.ID, object, at)
	})
	count := func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }
	m.All = []kit.Metric{
		{ID: "requests", Title: func(cx *core.Scope) string { return locales.Requests(cx) }, Text: count, Whole: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.traffic, func(t Traffic) (float64, bool) { return t.Requests.Total, true }), Body: kit.BodyOf(m.traffic, func(t Traffic) (kit.Series, bool) { return t.Requests.plot(), t.Requests.Total > 0 })},
		{ID: "errors", Title: func(cx *core.Scope) string { return locales.Errors(cx) }, Text: count, Whole: true, Color: core.ColorDanger,
			Total: kit.TotalOf(m.traffic, func(t Traffic) (float64, bool) { return t.Errors.Total, true }), Body: kit.BodyOf(m.traffic, func(t Traffic) (kit.Series, bool) { return t.Errors.plot(), t.Errors.Total > 0 })},
		{ID: "duration", Title: func(cx *core.Scope) string { return locales.Duration(cx) }, Text: func(cx *core.Scope, v float64) string { return locales.GigabyteSeconds(cx, kit.Decimal(cx, v)) }, Short: kit.Decimal, Color: core.ColorAccent,
			Total: kit.TotalOf(m.duration, func(s Series) (float64, bool) { return s.Total, true }), Body: kit.BodyOf(m.duration, func(s Series) (kit.Series, bool) { return s.plot(), s.Total > 0 })},
	}
	if object != (Target{}) {
		return m
	}
	m.storage = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Storage, error) {
		return p.client.Storage(ctx, p.AccountID, ns, at)
	})
	m.All = append(m.All, kit.Metric{ID: "storage", Text: func(cx *core.Scope, v float64) string { return kit.Bytes(cx, v) }, Bytes: true, Color: core.ColorAccent,
		Title: func(cx *core.Scope) string {
			if s, ok := m.storage.Get(); ok && s.Namespaces > 1 {
				return locales.StorageOf(cx, s.Namespaces)
			}
			return locales.Storage(cx)
		},
		Total: kit.TotalOf(m.storage, func(s Storage) (float64, bool) { return s.Latest, s.Measured }), Body: kit.BodyOf(m.storage, func(s Storage) (kit.Series, bool) { return s.Bytes.plot(), s.Measured })})
	return m
}

func (m *metrics) loading() bool {
	return m.traffic.Loading() || m.duration.Loading() || m.storage != nil && m.storage.Loading()
}

func (m *metrics) refetch() {
	m.traffic.Refetch()
	m.duration.Refetch()
	if m.storage != nil {
		m.storage.Refetch()
	}
}
