package workflows

import (
	"context"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows/locales"
)

// metrics is what became of a workflow's instances over a period.
type metrics struct {
	*kit.Metrics
	runs *core.Resource[Runs]
}

// plot is s for the chart, with its values in units of size.
func (s Series) plot(size float64) (kit.Series, bool) {
	values := slices.Clone(s.Values)
	for i := range values {
		values[i] /= size
	}
	return kit.Series{Hourly: s.Period == Last24Hours, Times: s.Times, Values: values}, s.Total > 0
}

// lengthUnit is the unit, in seconds, in which the durations of a period have few digits.
func (s Series) lengthUnit() float64 {
	longest := s.Total
	for _, v := range s.Values {
		longest = max(longest, v)
	}
	unit := 1.0
	for _, larger := range []time.Duration{time.Minute, time.Hour, 24 * time.Hour} {
		if longest >= 2*larger.Seconds() {
			unit = larger.Seconds()
		}
	}
	return unit
}

// newMetrics asks for nothing until needed says that somebody looks.
func newMetrics(cx *core.Scope, w *workflowPage, needed func() bool) *metrics {
	m := &metrics{Metrics: kit.NewMetrics(cx)}
	m.Untitled = true
	m.runs = core.NewResource(cx, func() (Period, bool) { return Period(m.Period.Get()), needed() }, func(ctx context.Context, at Period, _ core.ResourceInfo) (Runs, error) {
		return w.client.Runs(ctx, w.AccountID, w.name, at)
	})
	count := func(id string, color core.Color, title func(cx *core.Scope) string, of func(Runs) Series) kit.Metric {
		return kit.Metric{ID: id, Title: title, Text: func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }, Whole: true, Color: color,
			Total: kit.TotalOf(m.runs, func(r Runs) (float64, bool) { return of(r).Total, true }), Body: kit.BodyOf(m.runs, func(r Runs) (kit.Series, bool) { return of(r).plot(1) })}
	}
	unit := func() float64 { r, _ := m.runs.Get(); return r.Duration.lengthUnit() }
	m.All = []kit.Metric{
		count("started", core.ColorAccent, func(cx *core.Scope) string { return locales.StartedRuns(cx) }, func(r Runs) Series { return r.Started }),
		count("complete", core.ColorSuccess, func(cx *core.Scope) string { return locales.Complete(cx) }, func(r Runs) Series { return r.Completed }),
		count("errored", core.ColorDanger, func(cx *core.Scope) string { return locales.Errored(cx) }, func(r Runs) Series { return r.Errored }),
		count("terminated", core.ColorWarning, func(cx *core.Scope) string { return locales.Terminated(cx) }, func(r Runs) Series { return r.Terminated }),
		{ID: "error-rate", Title: func(cx *core.Scope) string { return locales.ErrorRate(cx) }, Color: core.ColorDanger,
			Text: func(cx *core.Scope, v float64) string {
				return i18n.FormatNumberWith(cx.Env().Language(), v, i18n.NumberOptions{Percent: true, MaxFraction: 1})
			},
			Total: kit.TotalOf(m.runs, func(r Runs) (float64, bool) { return r.ErrorRate.Total, r.Ended > 0 }), Body: kit.BodyOf(m.runs, func(r Runs) (kit.Series, bool) { return r.ErrorRate.plot(1) })},
		{ID: "duration", Color: core.ColorAccent, Short: kit.Decimal,
			Title: func(cx *core.Scope) string {
				switch unit() {
				case time.Minute.Seconds():
					return locales.AverageMinutes(cx)
				case time.Hour.Seconds():
					return locales.AverageHours(cx)
				case 24 * time.Hour.Seconds():
					return locales.AverageDays(cx)
				}
				return locales.AverageSeconds(cx)
			},
			Text: func(cx *core.Scope, v float64) string {
				return took(cx, time.Duration(v*unit()*float64(time.Second)))
			},
			Total: kit.TotalOf(m.runs, func(r Runs) (float64, bool) { return r.Duration.Total / r.Duration.lengthUnit(), r.Ended > 0 }),
			Body:  kit.BodyOf(m.runs, func(r Runs) (kit.Series, bool) { return r.Duration.plot(r.Duration.lengthUnit()) })},
	}
	return m
}
