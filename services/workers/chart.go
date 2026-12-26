package workers

import (
	"context"
	"math"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// figures are the numbers of a script.
type figures struct {
	*kit.Metrics
	loaded *core.Resource[Metrics]
}

// newFigures loads the numbers once the overview shows.
func newFigures(s *scriptPage) *figures {
	f := &figures{Metrics: kit.NewMetrics(s.cx)}
	shown := s.opened([]tab{tabOverview})
	f.loaded = core.NewResource(s.cx, func() (Period, bool) { _, ok := shown(); return Period(f.Period.Get()), ok }, func(ctx context.Context, at Period, _ core.ResourceInfo) (Metrics, error) {
		return s.client.Metrics(ctx, s.AccountID, s.name, at)
	})
	metric := func(m kit.Metric, series func(Metrics) Series) kit.Metric {
		m.Total = kit.TotalOf(f.loaded, func(v Metrics) (float64, bool) { return series(v).Total, true })
		m.Body = kit.BodyOf(f.loaded, func(v Metrics) (kit.Series, bool) {
			s := series(v)
			return kit.Series{Hourly: s.Period == Last24Hours, Times: s.Times, Values: s.Values}, s.Total > 0
		})
		return m
	}
	count := func(id string, title func(cx *core.Scope) string, color core.Color, series func(Metrics) Series) kit.Metric {
		return metric(kit.Metric{ID: id, Title: title, Text: func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }, Whole: true, Color: color}, series)
	}
	// Without a run there is no time to tell.
	length := func(id string, title func(cx *core.Scope) string, series func(Metrics) Series) kit.Metric {
		m := metric(kit.Metric{ID: id, Title: title, Text: milliseconds, Color: core.ColorAccent}, series)
		m.Total = kit.TotalOf(f.loaded, func(v Metrics) (float64, bool) { return series(v).Total, v.Requests.Total > 0 })
		return m
	}
	rate := metric(kit.Metric{ID: "error-rate", Title: func(cx *core.Scope) string { return locales.ErrorRate(cx) }, Text: portion, Color: core.ColorDanger}, Metrics.errorRate)
	rate.Total = kit.TotalOf(f.loaded, func(v Metrics) (float64, bool) { return v.errorRate().Total, v.Requests.Total > 0 })
	f.All = []kit.Metric{
		count("requests", func(cx *core.Scope) string { return locales.Requests(cx) }, core.ColorAccent, func(m Metrics) Series { return m.Requests }),
		count("errors", func(cx *core.Scope) string { return locales.Errors(cx) }, core.ColorDanger, func(m Metrics) Series { return m.Errors }),
		rate,
		count("subrequests", func(cx *core.Scope) string { return locales.Subrequests(cx) }, core.ColorAccent, func(m Metrics) Series { return m.Subrequests }),
		length("cpu-p50", func(cx *core.Scope) string { return locales.CpuMedian(cx) }, func(m Metrics) Series { return m.CPUP50 }),
		length("cpu-p99", func(cx *core.Scope) string { return locales.CpuP99(cx) }, func(m Metrics) Series { return m.CPUP99 }),
		length("wall-p50", func(cx *core.Scope) string { return locales.WallMedian(cx) }, func(m Metrics) Series { return m.WallP50 }),
		length("wall-p99", func(cx *core.Scope) string { return locales.WallP99(cx) }, func(m Metrics) Series { return m.WallP99 }),
	}
	return f
}

func (f *figures) Loading() bool { return f.loaded.Loading() }

func (f *figures) Refetch() { f.loaded.Refetch() }

// errorRate is the part of the requests that failed.
func (m Metrics) errorRate() Series {
	s := Series{Period: m.Requests.Period, Times: m.Requests.Times, Values: make([]float64, len(m.Requests.Values))}
	of := func(failed, all float64) float64 {
		if all == 0 {
			return 0
		}
		return failed / all
	}
	for i, all := range m.Requests.Values {
		s.Values[i] = of(m.Errors.Values[i], all)
	}
	s.Total = of(m.Errors.Total, m.Requests.Total)
	return s
}

// outcomes is a row for each way the runs ended.
func (f *figures) outcomes(cx *core.Scope) core.Node {
	some := func() []Outcome {
		m, _ := f.loaded.Get()
		if f.loaded.State() == core.ResourceErrored {
			return nil
		}
		return m.Outcomes
	}
	return core.Show{When: func() bool { return len(some()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return ui.FormSection{Title: locales.Outcomes(cx), TestID: "outcomes", Children: []core.Node{core.Each(some, func(o Outcome) string { return o.Status }, func(cx *core.Scope, item func() Outcome, _ func() int) core.Node {
			return ui.FormRow{TitleFunc: func() string { return outcomeOf(cx, item().Status) }, TestID: "outcome", Value: func() string {
				all := 0
				for _, o := range some() {
					all += o.Runs
				}
				return kit.Count(cx, float64(item().Runs)) + " · " + portion(cx, float64(item().Runs)/float64(max(all, 1)))
			}}
		})}}
	}}
}

// outcomeOf is how a run ended, in words, or Cloudflare's own for one this package does not know.
func outcomeOf(cx *core.Scope, status string) string {
	switch status {
	case "success":
		return locales.Succeeded(cx)
	case "scriptThrewException":
		return locales.OutcomeException(cx)
	case "exceededResources":
		return locales.RunExceeded(cx)
	case "clientDisconnected":
		return locales.OutcomeCanceled(cx)
	case "internalError":
		return locales.RunInternal(cx)
	}
	return status
}

// portion writes a part of a whole. One too small for its digits is still not nothing.
func portion(cx *core.Scope, part float64) string {
	digits := 1
	if part > 0 && part < 0.001 {
		digits = 3
	}
	return i18n.FormatNumberWith(cx.Env().Language(), part, i18n.NumberOptions{Percent: true, MaxFraction: digits})
}

// millis writes a duration of computing: "2.1 ms".
func millis(cx *core.Scope, d time.Duration) string {
	return milliseconds(cx, float64(d)/float64(time.Millisecond))
}

func milliseconds(cx *core.Scope, ms float64) string {
	if ms < 100 {
		ms = math.Round(ms*10) / 10
	} else {
		ms = math.Round(ms)
	}
	return i18n.FormatUnit(cx.Env().Language(), ms, "millisecond", i18n.ShortWidth)
}
