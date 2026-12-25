package durableobjects

import (
	"context"
	"math"
	"time"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/plot"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/durableobjects/locales"
)

// metrics is the numbers of a namespace, or of one object: a total for each, and a chart of the one selected. Each dataset is a load of its own, so that one the account lacks says so in its own place.
type metrics struct {
	period   *core.Signal[Period]
	traffic  *core.Resource[Traffic]
	duration *core.Resource[Series]
	// storage is nil for an object, which Cloudflare does not measure.
	storage *core.Resource[Storage]
	// metric is the index of the selected one, and hover the point under the pointer, -1 for none.
	metric, hover *core.Signal[int]
	width         *core.Signal[core.Points]
	all           []metric
}

// metric is one of the numbers.
type metric struct {
	id string
	// title is what it is, and total its number, false while there is none.
	title func(cx *core.Scope) string
	total func() (float64, bool)
	text  func(cx *core.Scope, v float64) string
	// short writes a number where the title has its unit, as text does when it is nil.
	short func(cx *core.Scope, v float64) string
	// body shows then over the metric's own data, or why there is none.
	body func(cx *core.Scope, then func(cx *core.Scope, get func() Series) core.Node) core.Node
	// bytes and whole say how its axis is parted.
	bytes, whole bool
	color        core.Color
}

func newMetrics(cx *core.Scope, p *page, ns Namespace, object Target) *metrics {
	m := &metrics{period: core.NewSignal(cx, Last24Hours), metric: core.NewSignal(cx, 0), hover: core.NewSignal(cx, -1), width: core.NewSignal(cx, core.Points(0))}
	period := func() (Period, bool) { return m.period.Get(), true }
	m.traffic = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Traffic, error) {
		return p.client.Traffic(ctx, p.AccountID, ns.ID, object, at)
	})
	m.duration = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Series, error) {
		return p.client.Duration(ctx, p.AccountID, ns.ID, object, at)
	})
	count := func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }
	m.all = []metric{
		{id: "requests", title: func(cx *core.Scope) string { return locales.Requests(cx) }, text: count, whole: true, color: core.ColorAccent,
			total: totalOf(m.traffic, func(t Traffic) (float64, bool) { return t.Requests.Total, true }), body: bodyOf(m.traffic, func(t Traffic) (Series, bool) { return t.Requests, t.Requests.Total > 0 })},
		{id: "errors", title: func(cx *core.Scope) string { return locales.Errors(cx) }, text: count, whole: true, color: core.ColorDanger,
			total: totalOf(m.traffic, func(t Traffic) (float64, bool) { return t.Errors.Total, true }), body: bodyOf(m.traffic, func(t Traffic) (Series, bool) { return t.Errors, t.Errors.Total > 0 })},
		{id: "duration", title: func(cx *core.Scope) string { return locales.Duration(cx) }, text: func(cx *core.Scope, v float64) string { return locales.GigabyteSeconds(cx, decimal(cx, v)) }, short: decimal, color: core.ColorAccent,
			total: totalOf(m.duration, func(s Series) (float64, bool) { return s.Total, true }), body: bodyOf(m.duration, func(s Series) (Series, bool) { return s, s.Total > 0 })},
	}
	if object != (Target{}) {
		return m
	}
	m.storage = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Storage, error) {
		return p.client.Storage(ctx, p.AccountID, ns, at)
	})
	m.all = append(m.all, metric{id: "storage", text: func(cx *core.Scope, v float64) string { return kit.Bytes(cx, v) }, bytes: true, color: core.ColorAccent,
		title: func(cx *core.Scope) string {
			if s, ok := m.storage.Get(); ok && s.Namespaces > 1 {
				return locales.StorageOf(cx, s.Namespaces)
			}
			return locales.Storage(cx)
		},
		total: totalOf(m.storage, func(s Storage) (float64, bool) { return s.Latest, s.Measured }), body: bodyOf(m.storage, func(s Storage) (Series, bool) { return s.Bytes, s.Measured })})
	return m
}

// totalOf is a metric's number out of what r loaded, which a failure may have left out of date.
func totalOf[T any](r *core.Resource[T], total func(T) (float64, bool)) func() (float64, bool) {
	return func() (float64, bool) {
		v, ok := r.Get()
		if !ok || r.State() == core.ResourceErrored {
			return 0, false
		}
		return total(v)
	}
}

func bodyOf[T any](r *core.Resource[T], series func(T) (Series, bool)) func(cx *core.Scope, then func(cx *core.Scope, get func() Series) core.Node) core.Node {
	return func(cx *core.Scope, then func(cx *core.Scope, get func() Series) core.Node) core.Node {
		return kit.Async[T]{Resource: r, IsEmpty: func(v T) bool { _, some := series(v); return !some },
			Empty: kit.Blank{Icon: lucide.ChartColumn, Title: locales.NoData(cx), TestID: "no-data"},
			Then: func(cx *core.Scope, get func() T) core.Node {
				return then(cx, func() Series { s, _ := series(get()); return s })
			}}
	}
}

// decimal writes a number as exactly as its size needs.
func decimal(cx *core.Scope, v float64) string {
	if v >= 100 {
		return kit.Count(cx, math.Round(v))
	}
	return i18n.FormatNumberWith(cx.Env().Language(), v, i18n.NumberOptions{MaxFraction: 2, MaxSignificant: 2, RoundingPriority: i18n.RoundingMorePrecision})
}

// brief writes v for the tile and the axis.
func (m metric) brief(cx *core.Scope, v float64) string {
	if m.short != nil {
		return m.short(cx, v)
	}
	return m.text(cx, v)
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

// chartHeight and chartFoot are the plot's height and the room for the times under it; bodyHeight is both, held while it loads.
const (
	chartHeight core.Points = 180
	chartFoot   core.Points = 20
	bodyHeight  core.Points = chartHeight + chartFoot + 8
)

func (m *metrics) narrow() bool { return m.width.Get() < kit.CompactWidth }

func (m *metrics) section(cx *core.Scope) core.Node {
	return core.VStack(core.Style{Gap: 8},
		core.HStack(core.Style{Padding: core.Edges{Left: 12}, JustifyContent: core.JustifySpaceBetween},
			core.Text{Content: locales.Metrics(cx), Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
			ui.Tabs[Period]{Size: ui.SizeSmall, Label: locales.PeriodLabel(cx), Value: m.period.Get, OnChange: m.period.Set, Options: []ui.Option[Period]{
				{Value: Last24Hours, Label: locales.Hours24(cx), TestID: "period-day"}, {Value: Last7Days, Label: locales.Days7(cx), TestID: "period-week"}, {Value: Last30Days, Label: locales.Days30(cx), TestID: "period-month"}}}),
		core.View{Style: core.Style{Gap: 14}, OnLayout: func(b core.Bounds) { m.width.Set(b.Size.Width) }, Children: []core.Node{
			m.totals(cx),
			core.Dynamic(func(cx *core.Scope) core.Node {
				one := m.all[m.metric.Get()]
				return core.View{Style: core.Style{MinHeight: core.Pt(bodyHeight)}, Children: []core.Node{one.body(cx, func(cx *core.Scope, get func() Series) core.Node { return m.chart(cx, one, get) })}}
			}),
		}})
}

// totals are the metrics' numbers, which choose what the chart shows.
func (m *metrics) totals(cx *core.Scope) core.Node {
	var tabs []core.Node
	for i, one := range m.all {
		value := func() string {
			if v, ok := one.total(); ok {
				return one.brief(cx, v)
			}
			return "—"
		}
		tabs = append(tabs, base.Tab{Selected: func() bool { return m.metric.Get() == i }, OnPress: func(core.PressEvent) { m.metric.Set(i) }, LabelFunc: func() string { return one.title(cx) + ", " + value() }, TestID: "metric-" + one.id,
			Style: core.Style{Gap: 2, Padding: core.Symmetric(10, 12), MinWidth: core.Pt(0), CornerRadius: ui.RadiusCard, BorderCurve: core.BorderCurveContinuous, BorderWidth: 1, BorderColor: ui.ColorLine,
				Selected: &core.Style{BorderColor: core.ColorAccent}, FocusVisible: ui.FocusRing(2)},
			Children: []core.Node{
				core.Text{ContentFunc: func() string { return one.title(cx) }, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
				core.Text{ContentFunc: value, MaxLines: 1, Style: ui.TypeHeading.Merge(core.Style{Color: core.ColorText, FontVariant: core.FontTabularNums})},
			}})
	}
	return base.Tabs{Axis: new(base.Horizontal), Label: locales.Metrics(cx), TestID: "metrics", Children: tabs, Style: core.Style{Display: core.DisplayGrid, Gap: 8}, StyleFunc: func() core.Style {
		switch {
		case len(m.all) == 3 && m.narrow():
			// The last one's title has a unit.
			return core.Style{GridTemplateColumns: "minmax(0, 4fr) minmax(0, 4fr) minmax(0, 5fr)"}
		case len(m.all) == 3:
			return core.Style{GridTemplateColumns: "repeat(3, minmax(0, 1fr))"}
		case m.narrow():
			return core.Style{GridTemplateColumns: "repeat(2, minmax(0, 1fr))"}
		}
		return core.Style{GridTemplateColumns: "repeat(4, minmax(0, 1fr))"}
	}}
}

func (m *metrics) chart(cx *core.Scope, one metric, get func() Series) core.Node {
	peak := func() (i int, most float64) {
		for j, v := range get().Values {
			if v > most {
				i, most = j, v
			}
		}
		return i, most
	}
	ticks := core.NewMemoFunc(cx, func() []float64 { _, most := peak(); return ticksTo(most, one.bytes, one.whole) }, nil)
	gutter := core.NewMemo(cx, func() core.Points {
		longest := 0
		for _, v := range ticks.Get() {
			longest = max(longest, utf8.RuneCountInString(one.brief(cx, v)))
		}
		return core.Points(longest)*6.5 + 10
	})
	// reading is point i in words.
	reading := func(i int) string {
		s := get()
		if i < 0 || i >= len(s.Times) {
			return ""
		}
		return pointTime(cx, s.Period, s.Times[i], true) + ": " + one.text(cx, s.Values[i])
	}
	axis := core.Style{FontSize: 10.5, LineHeight: 13, FontFamily: ui.Mono, FontVariant: core.FontTabularNums, Color: core.ColorTextMuted}
	return plot.Plot{TestID: "chart",
		Count: func() int { return len(get().Values) },
		XScale: func() plot.Scale {
			return plot.BandScale(plot.Band{PaddingInner: 0.25, PaddingOuter: 0.12, MaxBandWidth: 48})
		},
		YScale:             func() plot.Scale { all := ticks.Get(); return plot.LinearScale(0, all[len(all)-1]) },
		LabelFunc:          func() string { i, _ := peak(); return locales.ChartLabel(cx, one.title(cx), reading(i)) },
		AccessibilityValue: func() core.AccessibilityValue { return core.AccessibilityValue{Text: reading(m.hover.Get())} },
		OnHoverChange:      m.hover.Set,
		CrossLineStyle:     core.Style{Width: core.Pct(100), Height: core.Pct(100), Background: core.ColorText.Faded(0.05)},
		Tooltip:            m.tooltip(cx, one, get), TooltipPlacement: plot.TooltipPointer, TooltipOffset: 12,
		Style: core.Style{Height: core.Pt(chartHeight), FocusVisible: ui.FocusRing(2)},
		StyleFunc: func() core.Style {
			return core.Style{Margin: core.Edges{Top: 6, Left: gutter.Get(), Bottom: chartFoot}}
		},
		Children: []core.Node{
			plot.Grid{Y: ticks.Get, Style: core.Style{Stroke: core.PaintColor(ui.ColorLine)}},
			plot.Bar{Value: func() []float64 { return get().Values }, Corners: plot.Corners{TopLeft: 2, TopRight: 2}, HoverDim: 0.5, Style: core.Style{Fill: core.PaintColor(one.color)}},
			plot.Axis{Placement: plot.AxisLeft, TickValues: ticks.Get, Format: func(v float64, _ int) string { return one.brief(cx, v) }, LabelStyleFunc: func() core.Style {
				return axis.Merge(core.Style{Width: core.Pt(gutter.Get()), Padding: core.Edges{Right: 8}, TextAlign: core.TextAlignEnd})
			}},
			plot.Axis{TickValues: func() []float64 { return timeTicks(len(get().Times), m.narrow()) }, Format: func(v float64, _ int) string {
				if s := get(); int(v) < len(s.Times) {
					return pointTime(cx, s.Period, s.Times[int(v)], false)
				}
				return ""
			}, LabelStyle: axis.Merge(core.Style{Padding: core.Edges{Top: 7}})},
		}}
}

func (m *metrics) tooltip(cx *core.Scope, one metric, get func() Series) core.Node {
	// The last point keeps its words while the card fades out.
	last := 0
	at := func() int {
		if i := m.hover.Get(); i >= 0 {
			last = i
		}
		return min(last, len(get().Times)-1)
	}
	fin := ui.FinOf(cx)
	return core.View{Style: core.Style{CornerRadius: 10, Padding: core.Symmetric(8, 10), Gap: 4, BorderWidth: 1}, StyleFunc: func() core.Style { return fin.Menu().Style() }, Children: []core.Node{
		core.Text{ContentFunc: func() string { s := get(); return pointTime(cx, s.Period, s.Times[at()], true) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		core.Text{ContentFunc: func() string { return one.text(cx, get().Values[at()]) }, Style: ui.TypeLabel.Merge(core.Style{Color: core.ColorText, FontVariant: core.FontTabularNums}), TestID: "reading"},
	}}
}

// pointTime writes the hour in the user's zone, or the day in UTC, which Cloudflare counts days in; long adds the day to an hour, and says that a day is not the user's own.
func pointTime(cx *core.Scope, p Period, t time.Time, long bool) string {
	skeleton := "MMMd"
	switch {
	case p == Last24Hours && long:
		t, skeleton = t.Local(), "MMMdj"
	case p == Last24Hours:
		t, skeleton = t.Local(), "j"
	case long:
		return kit.Date(cx, t, "MMMEd") + " UTC"
	}
	return kit.Date(cx, t, skeleton)
}

// timeTicks are the points out of n whose times are written, evenly apart and the latest among them.
func timeTicks(n int, few bool) []float64 {
	most := 7
	if few {
		most = 4
	}
	step := 1
	for (n-1)/step >= most {
		step++
	}
	var out []float64
	for i := (n - 1) % step; i < n; i += step {
		out = append(out, float64(i))
	}
	return out
}

// ticksTo is three or four round values from 0 up to one not below most: whole ones, or for bytes round in the unit they show in.
func ticksTo(most float64, bytes, whole bool) []float64 {
	unit := 1.0
	for bytes && most >= unit*1024 {
		unit *= 1024
	}
	raw := max(most/unit/3, 1e-9)
	power := math.Pow(10, math.Floor(math.Log10(raw)))
	step := 10 * power
	for _, f := range []float64{1, 2, 5} {
		if f*power >= raw {
			step = f * power
			break
		}
	}
	if whole || bytes && unit == 1 {
		step = max(step, 1)
	}
	out := []float64{0}
	for i := 1; ; i++ {
		v := float64(i) * step * unit
		out = append(out, v)
		if v >= most {
			return out
		}
	}
}
