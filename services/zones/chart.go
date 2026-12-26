package zones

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

// traffic is the overview's analytics: a total for each metric, and a chart of the one selected.
type traffic struct {
	client *Client
	zoneID string
	data   *core.Resource[Traffic]
	period *core.Signal[Period]
	// metric is the index of the selected one, and hover the point under the pointer, -1 for none.
	metric, hover *core.Signal[int]
	width         *core.Signal[core.Points]
	// refreshes is how often the user asked for the breakdown again.
	refreshes *core.Signal[int]
}

// trafficSource is what a load of analytics depends on.
type trafficSource struct{ period Period }

// newTraffic loads the analytics of the zone while live holds.
func newTraffic(cx *core.Scope, client *Client, zoneID string, live func() bool) *traffic {
	t := &traffic{client: client, zoneID: zoneID, refreshes: core.NewSignal(cx, 0), period: core.NewSignal(cx, Last24Hours), metric: core.NewSignal(cx, 0), hover: core.NewSignal(cx, -1), width: core.NewSignal(cx, core.Points(0))}
	t.data = core.NewResource(cx, func() (trafficSource, bool) { return trafficSource{t.period.Get()}, live() }, func(ctx context.Context, s trafficSource, _ core.ResourceInfo) (Traffic, error) {
		return client.Traffic(ctx, zoneID, s.period)
	})
	return t
}

func (t *traffic) refresh() {
	t.data.Refetch()
	t.refreshes.Set(t.refreshes.GetUntracked() + 1)
}

// metric is one of the numbers a zone's traffic has.
type metric struct {
	id     string
	title  func(cx *core.Scope) string
	value  func(Sums) float64
	cached func(Sums) float64
	bytes  bool
}

var metrics = []metric{
	{id: "requests", title: func(cx *core.Scope) string { return locales.Requests(cx) }, value: func(s Sums) float64 { return float64(s.Requests) }, cached: func(s Sums) float64 { return float64(s.CachedRequests) }},
	{id: "bandwidth", title: func(cx *core.Scope) string { return locales.Bandwidth(cx) }, value: func(s Sums) float64 { return float64(s.Bytes) }, cached: func(s Sums) float64 { return float64(s.CachedBytes) }, bytes: true},
	{id: "visitors", title: func(cx *core.Scope) string { return locales.Visitors(cx) }, value: func(s Sums) float64 { return float64(s.Visitors) }},
	{id: "threats", title: func(cx *core.Scope) string { return locales.Threats(cx) }, value: func(s Sums) float64 { return float64(s.Threats) }},
}

func (m metric) text(cx *core.Scope, v float64) string {
	if m.bytes && v != 0 {
		return kit.Bytes(cx, v)
	}
	return kit.Count(cx, v)
}

// chartHeight and chartFoot are the plot's height and the room for the times under it; trafficHeight is all below the section's title, held while it loads.
const (
	chartHeight   core.Points = 180
	chartFoot     core.Points = 20
	trafficHeight core.Points = 300
	// narrow is the width below which the totals take two rows.
	narrow core.Points = 560
)

func (t *traffic) section(cx *core.Scope) core.Node {
	return core.VStack(core.Style{Gap: 8},
		core.HStack(core.Style{Padding: core.Edges{Left: 12}, JustifyContent: core.JustifySpaceBetween},
			core.Text{Content: locales.Traffic(cx), Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
			ui.Tabs[Period]{Size: ui.SizeSmall, Label: locales.PeriodLabel(cx), Value: t.period.Get, OnChange: t.period.Set, Options: []ui.Option[Period]{
				{Value: Last24Hours, Label: locales.Hours24(cx), TestID: "period-day"}, {Value: Last7Days, Label: locales.Days7(cx), TestID: "period-week"}, {Value: Last30Days, Label: locales.Days30(cx), TestID: "period-month"}}}),
		core.View{Style: core.Style{MinHeight: core.Pt(trafficHeight)}, OnLayout: func(b core.Bounds) { t.width.Set(b.Size.Width) }, Children: []core.Node{
			kit.Async[Traffic]{Resource: t.data, IsEmpty: func(d Traffic) bool { return d.Total.Requests == 0 },
				Empty: kit.Blank{Icon: lucide.ChartColumn, Title: locales.NoTraffic(cx), TestID: "no-traffic"},
				Then: func(cx *core.Scope, get func() Traffic) core.Node {
					return core.VStack(core.Style{Gap: 14}, t.totals(cx, get), core.Dynamic(func(cx *core.Scope) core.Node {
						m := metrics[t.metric.Get()]
						return t.chart(cx, m, get)
					}))
				}},
		}},
		// A refusal of the chart is one of the breakdown too, and without a request there is nothing to divide.
		core.Show{When: func() bool {
			d, ok := t.data.Get()
			return t.data.State() != core.ResourceErrored && (!ok || d.Total.Requests > 0)
		}, Then: t.breakdown})
}

// totals are the metrics' sums, which choose what the chart shows.
func (t *traffic) totals(cx *core.Scope, get func() Traffic) core.Node {
	var tabs []core.Node
	for i, m := range metrics {
		selected := func() bool { return t.metric.Get() == i }
		value := func() string { return m.text(cx, m.value(get().Total)) }
		tabs = append(tabs, base.Tab{Selected: selected, OnPress: func(core.PressEvent) { t.metric.Set(i) }, LabelFunc: func() string { return m.title(cx) + ", " + value() }, TestID: "metric-" + m.id,
			Style: core.Style{Gap: 2, Padding: core.Symmetric(10, 12), MinWidth: core.Pt(0), CornerRadius: ui.RadiusCard, BorderCurve: core.BorderCurveContinuous, BorderWidth: 1, BorderColor: ui.ColorLine,
				Selected: &core.Style{BorderColor: core.ColorAccent}, FocusVisible: ui.FocusRing(2)},
			Children: []core.Node{
				core.Text{Content: m.title(cx), MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
				core.Text{ContentFunc: value, MaxLines: 1, Style: ui.TypeHeading.Merge(core.Style{Color: core.ColorText, FontVariant: core.FontTabularNums})},
			}})
	}
	return base.Tabs{Axis: new(base.Horizontal), Label: locales.Traffic(cx), TestID: "metrics", Children: tabs, Style: core.Style{Display: core.DisplayGrid, Gap: 8}, StyleFunc: func() core.Style {
		if t.width.Get() < narrow {
			return core.Style{GridTemplateColumns: "repeat(2, minmax(0, 1fr))"}
		}
		return core.Style{GridTemplateColumns: "repeat(4, minmax(0, 1fr))"}
	}}
}

// uncached is the color of what the origin answered, quieter than the accent of what the cache did.
var uncached = ui.Mix(core.ColorBackground, core.ColorText, 0.28)

func (t *traffic) chart(cx *core.Scope, m metric, get func() Traffic) core.Node {
	column := func(f func(Sums) float64) func() []float64 {
		return func() []float64 {
			points := get().Points
			out := make([]float64, len(points))
			for i, p := range points {
				out[i] = f(p.Sums)
			}
			return out
		}
	}
	peak := func() (i int, most float64) {
		for j, p := range get().Points {
			if v := m.value(p.Sums); v > most {
				i, most = j, v
			}
		}
		return i, most
	}
	ticks := core.NewMemoFunc(cx, func() []float64 { _, most := peak(); return ticksTo(most, m.bytes) }, nil)
	gutter := core.NewMemo(cx, func() core.Points {
		longest := 0
		for _, v := range ticks.Get() {
			longest = max(longest, utf8.RuneCountInString(m.text(cx, v)))
		}
		return core.Points(longest)*6.5 + 10
	})
	when := func(i int) string {
		d := get()
		if i < 0 || i >= len(d.Points) {
			return ""
		}
		return pointTime(cx, d.Period, d.Points[i].Time, true)
	}
	parts := func(s Sums) string {
		if m.cached == nil {
			return m.text(cx, m.value(s))
		}
		return locales.OfWhichCached(cx, m.text(cx, m.value(s)), m.text(cx, m.cached(s)))
	}
	axis := core.Style{FontSize: 10.5, LineHeight: 13, FontFamily: ui.Mono, FontVariant: core.FontTabularNums, Color: core.ColorTextMuted}
	tip := plot.Corners{TopLeft: 2, TopRight: 2}
	bars := []core.Node{plot.Bar{Value: column(m.value), Corners: tip, HoverDim: 0.5, Style: core.Style{Fill: core.PaintColor(core.ColorAccent)}}}
	if m.cached != nil {
		bars = []core.Node{
			plot.Bar{Value: column(m.cached), Stack: "all", HoverDim: 0.5, Style: core.Style{Fill: core.PaintColor(core.ColorAccent)}},
			plot.Bar{Value: column(func(s Sums) float64 { return m.value(s) - m.cached(s) }), Stack: "all", Corners: tip, HoverDim: 0.5, Style: core.Style{Fill: core.PaintColor(uncached)}},
		}
	}
	children := []core.Node{plot.Grid{Y: ticks.Get, Style: core.Style{Stroke: core.PaintColor(ui.ColorLine)}}}
	children = append(children, bars...)
	children = append(children,
		plot.Axis{Placement: plot.AxisLeft, TickValues: ticks.Get, Format: func(v float64, _ int) string { return m.text(cx, v) }, LabelStyleFunc: func() core.Style {
			return axis.Merge(core.Style{Width: core.Pt(gutter.Get()), Padding: core.Edges{Right: 8}, TextAlign: core.TextAlignEnd})
		}},
		plot.Axis{TickValues: func() []float64 { return timeTicks(len(get().Points), t.width.Get() < narrow) }, Format: func(v float64, _ int) string {
			d := get()
			if i := int(v); i < len(d.Points) {
				return pointTime(cx, d.Period, d.Points[i].Time, false)
			}
			return ""
		}, LabelStyle: axis.Merge(core.Style{Padding: core.Edges{Top: 7}})})
	return core.VStack(core.Style{Gap: 10}, t.legend(cx, m, get), plot.Plot{TestID: "chart",
		Count: func() int { return len(get().Points) },
		XScale: func() plot.Scale {
			return plot.BandScale(plot.Band{PaddingInner: 0.25, PaddingOuter: 0.12, MaxBandWidth: 48})
		},
		YScale: func() plot.Scale { all := ticks.Get(); return plot.LinearScale(0, all[len(all)-1]) },
		LabelFunc: func() string {
			i, _ := peak()
			d := get()
			return locales.ChartLabel(cx, m.title(cx), parts(d.Total), when(i), parts(d.Points[i].Sums))
		},
		AccessibilityValue: func() core.AccessibilityValue {
			if i := t.hover.Get(); i >= 0 && i < len(get().Points) {
				return core.AccessibilityValue{Text: when(i) + ": " + parts(get().Points[i].Sums)}
			}
			return core.AccessibilityValue{}
		},
		OnHoverChange:    t.hover.Set,
		CrossLineStyle:   core.Style{Width: core.Pct(100), Height: core.Pct(100), Background: core.ColorText.Faded(0.05)},
		Tooltip:          t.tooltip(cx, m, get, when),
		TooltipPlacement: plot.TooltipPointer, TooltipOffset: 12,
		Style:     core.Style{Height: core.Pt(chartHeight), FocusVisible: ui.FocusRing(2)},
		StyleFunc: func() core.Style { return core.Style{Margin: core.Edges{Left: gutter.Get(), Bottom: chartFoot}} },
		Children:  children})
}

// key is a series' color beside its name and value.
func key(color core.Color, name string, value func() string) core.Node {
	return core.HStack(core.Style{Gap: 6},
		core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 2, Background: color}},
		core.Text{Content: name, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		core.Text{ContentFunc: value, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorText, FontVariant: core.FontTabularNums})})
}

// legend names a stacked chart's parts with their sums; its room stays for a chart of one, so that choosing another moves nothing.
func (t *traffic) legend(cx *core.Scope, m metric, get func() Traffic) core.Node {
	if m.cached == nil {
		return core.View{Style: core.Style{Height: core.Pt(16)}}
	}
	share := func(part func(Sums) float64) func() string {
		return func() string {
			total := get().Total
			return i18n.FormatPercent(cx.Env().Language(), part(total)/max(m.value(total), 1))
		}
	}
	return core.HStack(core.Style{Gap: 16, Height: core.Pt(16)},
		key(core.ColorAccent, locales.Cached(cx), share(m.cached)),
		key(uncached, locales.FromOrigin(cx), share(func(s Sums) float64 { return m.value(s) - m.cached(s) })))
}

func (t *traffic) tooltip(cx *core.Scope, m metric, get func() Traffic, when func(int) string) core.Node {
	// The last point keeps its words while the card fades out.
	last := 0
	at := func() int {
		if i := t.hover.Get(); i >= 0 {
			last = i
		}
		return min(last, len(get().Points)-1)
	}
	value := func(f func(Sums) float64) func() string {
		return func() string { return m.text(cx, f(get().Points[at()].Sums)) }
	}
	children := []core.Node{core.Text{ContentFunc: func() string { return when(at()) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		core.Text{ContentFunc: value(m.value), Style: ui.TypeLabel.Merge(core.Style{Color: core.ColorText, FontVariant: core.FontTabularNums})}}
	if m.cached != nil {
		children = append(children, key(core.ColorAccent, locales.Cached(cx), value(m.cached)),
			key(uncached, locales.FromOrigin(cx), value(func(s Sums) float64 { return m.value(s) - m.cached(s) })))
	}
	fin := ui.FinOf(cx)
	return core.View{Style: core.Style{CornerRadius: 10, Padding: core.Symmetric(8, 10), Gap: 4, BorderWidth: 1}, StyleFunc: func() core.Style { return fin.Menu().Style() }, Children: children}
}

// pointTime writes the hour in the user's zone, or the day in UTC, which Cloudflare counts days in; long adds the day to an hour, and says that a day is not the user's own.
func pointTime(cx *core.Scope, p Period, t time.Time, long bool) string {
	skeleton := "MMMd"
	switch {
	case p == Last24Hours && long:
		t, skeleton = t.Local(), "MMMdjmm"
	case p == Last24Hours:
		t, skeleton = t.Local(), "jmm"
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
	for _, step = range []int{1, 2, 3, 4, 5, 6, 7, 8, 10, 12, 14} {
		if (n-1)/step < most {
			break
		}
	}
	var out []float64
	for i := (n - 1) % step; i < n; i += step {
		out = append(out, float64(i))
	}
	return out
}

// ticksTo is three or four round values from 0 up to one not below most, whole ones, or for bytes round in the unit they show in.
func ticksTo(most float64, bytes bool) []float64 {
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
	if unit == 1 {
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
