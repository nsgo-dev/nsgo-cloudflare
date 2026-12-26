package r2

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2/locales"
)

// metrics is the numbers of a bucket.
type metrics struct {
	*kit.Metrics
	operations *core.Resource[Operations]
	held       *core.Resource[Held]
	bandwidth  *core.Resource[Bandwidth]
}

// plot is s for the chart.
func (s Series) plot() kit.Series {
	return kit.Series{Hourly: s.Period == Last24Hours, Times: s.Times, Values: s.Values}
}

// newMetrics loads nothing until wanted holds.
func (v *view) newMetrics(cx *core.Scope, b Ref, wanted func() bool) *metrics {
	m := &metrics{Metrics: kit.NewMetrics(cx)}
	m.Untitled = true
	period := func() (Period, bool) { return Period(m.Period.Get()), wanted() }
	m.operations = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Operations, error) {
		return v.client.Operations(ctx, v.AccountID, b, at)
	})
	m.held = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Held, error) {
		return v.client.Held(ctx, v.AccountID, b, at)
	})
	m.bandwidth = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Bandwidth, error) {
		return v.client.Bandwidth(ctx, v.AccountID, b, at)
	})
	count := func(cx *core.Scope, n float64) string { return kit.Count(cx, n) }
	bytes := func(cx *core.Scope, n float64) string { return kit.Bytes(cx, n) }
	m.All = []kit.Metric{
		{ID: "class-a", Title: func(cx *core.Scope) string { return locales.ClassA(cx) }, Text: count, Whole: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.operations, func(o Operations) (float64, bool) { return o.ClassA.Total, true }), Body: kit.BodyOf(m.operations, func(o Operations) (kit.Series, bool) { return o.ClassA.plot(), o.ClassA.Total > 0 })},
		{ID: "class-b", Title: func(cx *core.Scope) string { return locales.ClassB(cx) }, Text: count, Whole: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.operations, func(o Operations) (float64, bool) { return o.ClassB.Total, true }), Body: kit.BodyOf(m.operations, func(o Operations) (kit.Series, bool) { return o.ClassB.plot(), o.ClassB.Total > 0 })},
		{ID: "size", Title: func(cx *core.Scope) string { return locales.Size(cx) }, Text: bytes, Bytes: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.held, func(h Held) (float64, bool) { return h.Size.latest(), h.Measured }), Body: kit.BodyOf(m.held, func(h Held) (kit.Series, bool) { return h.Size.plot(), h.Measured })},
		{ID: "objects", Title: func(cx *core.Scope) string { return locales.Objects(cx) }, Text: count, Whole: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.held, func(h Held) (float64, bool) { return h.Objects.latest(), h.Measured }), Body: kit.BodyOf(m.held, func(h Held) (kit.Series, bool) { return h.Objects.plot(), h.Measured })},
		{ID: "downloaded", Title: func(cx *core.Scope) string { return locales.BytesDown(cx) }, Text: bytes, Bytes: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.bandwidth, func(b Bandwidth) (float64, bool) { return b.Downloaded.Total, true }), Body: kit.BodyOf(m.bandwidth, func(b Bandwidth) (kit.Series, bool) { return b.Downloaded.plot(), b.Downloaded.Total > 0 })},
		{ID: "uploaded", Title: func(cx *core.Scope) string { return locales.BytesUp(cx) }, Text: bytes, Bytes: true, Color: core.ColorAccent,
			Total: kit.TotalOf(m.bandwidth, func(b Bandwidth) (float64, bool) { return b.Uploaded.Total, true }), Body: kit.BodyOf(m.bandwidth, func(b Bandwidth) (kit.Series, bool) { return b.Uploaded.plot(), b.Uploaded.Total > 0 })},
	}
	return m
}

func (m *metrics) loading() bool {
	return m.operations.Loading() || m.held.Loading() || m.bandwidth.Loading()
}

func (m *metrics) refetch() {
	m.operations.Refetch()
	m.held.Refetch()
	m.bandwidth.Refetch()
}

// tab is the metrics' part of the bucket's page.
func (m *metrics) tab(cx *core.Scope) core.Node {
	return kit.Scroll(m, core.Text{Content: locales.BandwidthNote(cx, kit.Bytes(cx, 100<<10)), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Symmetric(0, 12)}), TestID: "bandwidth-note"})
}
