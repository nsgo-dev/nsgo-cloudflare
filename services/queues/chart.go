package queues

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues/locales"
)

// history is what a queue did over a period.
type history struct {
	*kit.Metrics
	backlog, concurrency *core.Resource[Series]
	outcomes             *core.Resource[Outcomes]
}

// plot is s for the chart, which has nothing to draw of a period of zeros.
func (s Series) plot() (kit.Series, bool) {
	return kit.Series{Hourly: s.Period == Last24Hours, Times: s.Times, Values: s.Values}, s.Total > 0
}

func newHistory(cx *core.Scope, p *page, queueID string) *history {
	h := &history{Metrics: kit.NewMetrics(cx)}
	period := func() (Period, bool) { return Period(h.Period.Get()), true }
	h.backlog = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Series, error) {
		return p.client.Backlog(ctx, p.AccountID, queueID, at)
	})
	h.concurrency = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Series, error) {
		return p.client.Concurrency(ctx, p.AccountID, queueID, at)
	})
	h.outcomes = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Outcomes, error) {
		return p.client.Outcomes(ctx, p.AccountID, queueID, at)
	})
	count := func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }
	average := func(m kit.Metric, r *core.Resource[Series]) kit.Metric {
		m.Text = kit.Decimal
		m.Total = kit.TotalOf(r, func(s Series) (float64, bool) { return s.Total, s.Measured })
		m.Body = kit.BodyOf(r, Series.plot)
		return m
	}
	outcome := func(m kit.Metric, of func(Outcomes) Series) kit.Metric {
		m.Total = kit.TotalOf(h.outcomes, func(o Outcomes) (float64, bool) { s := of(o); return s.Total, s.Measured })
		m.Body = kit.BodyOf(h.outcomes, func(o Outcomes) (kit.Series, bool) { return of(o).plot() })
		return m
	}
	h.All = []kit.Metric{
		average(kit.Metric{ID: "backlog", Title: func(cx *core.Scope) string { return locales.AverageBacklog(cx) }, Color: core.ColorAccent}, h.backlog),
		outcome(kit.Metric{ID: "delivered", Title: func(cx *core.Scope) string { return locales.Delivered(cx) }, Text: count, Whole: true, Color: core.ColorAccent}, func(o Outcomes) Series { return o.Delivered }),
		outcome(kit.Metric{ID: "dead", Title: func(cx *core.Scope) string { return locales.DeadLettered(cx) }, Text: count, Whole: true, Color: core.ColorWarning}, func(o Outcomes) Series { return o.DeadLettered }),
		outcome(kit.Metric{ID: "failed", Title: func(cx *core.Scope) string { return locales.Failed(cx) }, Text: count, Whole: true, Color: core.ColorDanger}, func(o Outcomes) Series { return o.Failed }),
		outcome(kit.Metric{ID: "retries", Title: func(cx *core.Scope) string { return locales.RetriesEach(cx) }, Text: kit.Decimal, Color: core.ColorAccent}, func(o Outcomes) Series { return o.Retries }),
		average(kit.Metric{ID: "concurrency", Title: func(cx *core.Scope) string { return locales.AverageConcurrency(cx) }, Color: core.ColorAccent}, h.concurrency),
	}
	return h
}

func (h *history) loading() bool {
	return h.backlog.Loading() || h.concurrency.Loading() || h.outcomes.Loading()
}

func (h *history) refetch() {
	h.backlog.Refetch()
	h.concurrency.Refetch()
	h.outcomes.Refetch()
}
