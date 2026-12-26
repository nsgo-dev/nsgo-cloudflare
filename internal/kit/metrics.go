package kit

import (
	"math"
	"strconv"
	"time"
	"unicode"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/base/plot"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// Period is the time Metrics cover, up to now. The clients' own periods have the same values in the same order.
type Period uint8

const (
	Last24Hours Period = iota
	Last7Days
	Last30Days
)

// Series is a number over a period: one of Values from each of Times on, the oldest first and none left out. Hourly ones show in the user's zone, daily ones in UTC, which Cloudflare counts days in.
type Series struct {
	Hourly bool
	Times  []time.Time
	Values []float64
}

// Metric is one of the numbers of Metrics.
type Metric struct {
	ID    string
	Title func(cx *core.Scope) string
	// Total is its number, false while there is none.
	Total func() (float64, bool)
	Text  func(cx *core.Scope, v float64) string
	// Short writes a number where the title has its unit, as Text does when it is nil.
	Short func(cx *core.Scope, v float64) string
	// Body shows then over the metric's own data, or why there is none: BodyOf.
	Body func(cx *core.Scope, then func(cx *core.Scope, get func() Series) core.Node) core.Node
	// Bytes and Whole say how its axis is parted.
	Bytes, Whole bool
	Color        core.Color
}

// Metrics is a section of numbers over a period the user chooses: a total for each, and a chart of the one selected. Each Metric may come from a load of its own, so that one the account lacks says so in its own place.
type Metrics struct {
	Period *core.Signal[Period]
	All    []Metric
	// Untitled leaves the section's title out of sight, where a tab says it already.
	Untitled bool
	// metric is the index of the selected one, and hover the point under the pointer, -1 for none.
	metric, hover *core.Signal[int]
	width         *core.Signal[core.Points]
}

// NewMetrics returns metrics of the last day, for the page under cx to load by Period and to fill All.
func NewMetrics(cx *core.Scope) *Metrics {
	return &Metrics{Period: core.NewSignal(cx, Last24Hours), metric: core.NewSignal(cx, 0), hover: core.NewSignal(cx, -1), width: core.NewSignal(cx, core.Points(0))}
}

// TotalOf is a metric's number out of what r loaded, which a failure may have left out of date.
func TotalOf[T any](r *core.Resource[T], total func(T) (float64, bool)) func() (float64, bool) {
	return func() (float64, bool) {
		v, ok := r.Get()
		if !ok || r.State() == core.ResourceErrored {
			return 0, false
		}
		return total(v)
	}
}

// BodyOf is a metric's Body out of what r loads; series reports false where there is nothing to draw.
func BodyOf[T any](r *core.Resource[T], series func(T) (Series, bool)) func(cx *core.Scope, then func(cx *core.Scope, get func() Series) core.Node) core.Node {
	return func(cx *core.Scope, then func(cx *core.Scope, get func() Series) core.Node) core.Node {
		return Async[T]{Resource: r, IsEmpty: func(v T) bool { _, some := series(v); return !some },
			Empty: Blank{Icon: lucide.ChartColumn, Title: locales.NoData(cx), TestID: "no-data"},
			Then: func(cx *core.Scope, get func() T) core.Node {
				return then(cx, func() Series { s, _ := series(get()); return s })
			}}
	}
}

// Decimal writes a number as exactly as its size needs.
func Decimal(cx *core.Scope, v float64) string {
	if v >= 100 {
		return Count(cx, math.Round(v))
	}
	return i18n.FormatNumberWith(cx.Env().Language(), v, i18n.NumberOptions{MaxFraction: 2, MaxSignificant: 2, RoundingPriority: i18n.RoundingMorePrecision})
}

// brief writes v for the tile and the axis.
func (m Metric) brief(cx *core.Scope, v float64) string {
	if m.Short != nil {
		return m.Short(cx, v)
	}
	return m.Text(cx, v)
}

// chartHeight and chartFoot are the plot's height and the room for the times under it; bodyHeight is both, held while it loads.
const (
	chartHeight core.Points = 180
	chartFoot   core.Points = 20
	bodyHeight  core.Points = chartHeight + chartFoot + 8
)

// columns is a grid of n as wide as each other.
func columns(n int) core.GridTracks {
	return core.GridTracks("repeat(" + strconv.Itoa(n) + ", minmax(0, 1fr))")
}

func (m *Metrics) narrow() bool { return m.width.Get() < CompactWidth }

// Render implements core.Node.
func (m *Metrics) Render(cx *core.Scope) core.Node {
	var title core.Node = core.Text{Content: locales.Metrics(cx), Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}
	if m.Untitled {
		title = core.Spacer()
	}
	return core.VStack(core.Style{Gap: 8},
		core.HStack(core.Style{Padding: core.Edges{Left: 12}, JustifyContent: core.JustifySpaceBetween},
			title,
			ui.Tabs[Period]{Size: ui.SizeSmall, Label: locales.PeriodLabel(cx), Value: m.Period.Get, OnChange: m.Period.Set, Options: []ui.Option[Period]{
				{Value: Last24Hours, Label: locales.Hours24(cx), TestID: "period-day"}, {Value: Last7Days, Label: locales.Days7(cx), TestID: "period-week"}, {Value: Last30Days, Label: locales.Days30(cx), TestID: "period-month"}}}),
		core.View{Style: core.Style{Gap: 14}, OnLayout: func(b core.Bounds) { m.width.Set(b.Size.Width) }, Children: []core.Node{
			m.totals(cx),
			core.Dynamic(func(cx *core.Scope) core.Node {
				one := m.All[m.metric.Get()]
				return core.View{Style: core.Style{MinHeight: core.Pt(bodyHeight)}, Children: []core.Node{one.Body(cx, func(cx *core.Scope, get func() Series) core.Node { return m.chart(cx, one, get) })}}
			}),
		}})
}

// Chart draws one metric alone, for a page with periods of its own. Of one it uses all but ID, Total and Body.
func Chart(cx *core.Scope, one Metric, get func() Series) core.Node {
	m := NewMetrics(cx)
	return core.View{Style: core.Style{MinHeight: core.Pt(bodyHeight)}, OnLayout: func(b core.Bounds) { m.width.Set(b.Size.Width) }, Children: []core.Node{m.chart(cx, one, get)}}
}

// totals are the metrics' numbers, which choose what the chart shows.
func (m *Metrics) totals(cx *core.Scope) core.Node {
	var tabs []core.Node
	for i, one := range m.All {
		value := func() string {
			if v, ok := one.Total(); ok {
				return one.brief(cx, v)
			}
			return "—"
		}
		tabs = append(tabs, base.Tab{Selected: func() bool { return m.metric.Get() == i }, OnPress: func(core.PressEvent) { m.metric.Set(i) }, LabelFunc: func() string { return one.Title(cx) + ", " + value() }, TestID: "metric-" + one.ID,
			Style: core.Style{Gap: 2, Padding: core.Symmetric(10, 12), MinWidth: core.Pt(0), CornerRadius: ui.RadiusCard, BorderCurve: core.BorderCurveContinuous, BorderWidth: 1, BorderColor: ui.ColorLine,
				Selected: &core.Style{BorderColor: core.ColorAccent}, FocusVisible: ui.FocusRing(2)},
			StyleFunc: func() core.Style {
				if n := len(m.All); i == 0 && n%2 == 1 && m.narrow() {
					// The first of an odd number takes a row, so that the others stand in pairs.
					return core.Style{GridColumn: core.GridLines{Start: core.GridSpan(min(n, 2))}}
				}
				return core.Style{}
			},
			Children: []core.Node{
				core.Text{ContentFunc: func() string { return one.Title(cx) }, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
				core.Text{ContentFunc: value, MaxLines: 1, AdjustsFontSizeToFit: true, MinimumFontScale: 0.6, Style: ui.TypeHeading.Merge(core.Style{Color: core.ColorText, FontVariant: core.FontTabularNums})},
			}})
	}
	return base.Tabs{Axis: new(base.Horizontal), Label: locales.Metrics(cx), TestID: "metrics", Children: tabs, Style: core.Style{Display: core.DisplayGrid, Gap: 8}, StyleFunc: func() core.Style {
		switch n := len(m.All); {
		case m.narrow():
			return core.Style{GridTemplateColumns: columns(min(n, 2))}
		case n == 6:
			// Four would leave the second row half empty.
			return core.Style{GridTemplateColumns: columns(3)}
		case n == 5:
			// A last one alone under four would look left over.
			return core.Style{GridTemplateColumns: columns(n)}
		default:
			return core.Style{GridTemplateColumns: columns(min(n, 4))}
		}
	}}
}

// axisWidth is about how wide the axis writes s: a Chinese character takes a whole square, all else a little over half of one.
func axisWidth(s string) core.Points {
	w := core.Points(0)
	for _, r := range s {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			w += 10.5
		} else {
			w += 6.5
		}
	}
	return w
}

func (m *Metrics) chart(cx *core.Scope, one Metric, get func() Series) core.Node {
	peak := func() (i int, most float64) {
		for j, v := range get().Values {
			if v > most {
				i, most = j, v
			}
		}
		return i, most
	}
	ticks := core.NewMemoFunc(cx, func() []float64 { _, most := peak(); return ticksTo(most, one.Bytes, one.Whole) }, nil)
	gutter := core.NewMemo(cx, func() core.Points {
		longest := core.Points(0)
		for _, v := range ticks.Get() {
			longest = max(longest, axisWidth(one.brief(cx, v)))
		}
		return longest + 10
	})
	// reading is point i in words.
	reading := func(i int) string {
		s := get()
		if i < 0 || i >= len(s.Times) {
			return ""
		}
		return pointTime(cx, s.Hourly, s.Times[i], true) + ": " + one.Text(cx, s.Values[i])
	}
	axis := core.Style{FontSize: 10.5, LineHeight: 13, FontFamily: ui.Mono, FontVariant: core.FontTabularNums, Color: core.ColorTextMuted}
	return plot.Plot{TestID: "chart",
		Count: func() int { return len(get().Values) },
		XScale: func() plot.Scale {
			return plot.BandScale(plot.Band{PaddingInner: 0.25, PaddingOuter: 0.12, MaxBandWidth: 48})
		},
		YScale:             func() plot.Scale { all := ticks.Get(); return plot.LinearScale(0, all[len(all)-1]) },
		LabelFunc:          func() string { i, _ := peak(); return locales.ChartLabel(cx, one.Title(cx), reading(i)) },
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
			plot.Bar{Value: func() []float64 { return get().Values }, Corners: plot.Corners{TopLeft: 2, TopRight: 2}, HoverDim: 0.5, Style: core.Style{Fill: core.PaintColor(one.Color)}},
			plot.Axis{Placement: plot.AxisLeft, TickValues: ticks.Get, Format: func(v float64, _ int) string { return one.brief(cx, v) }, LabelStyleFunc: func() core.Style {
				return axis.Merge(core.Style{Width: core.Pt(gutter.Get()), Padding: core.Edges{Right: 8}, TextAlign: core.TextAlignEnd})
			}},
			plot.Axis{TickValues: func() []float64 { return timeTicks(len(get().Times), m.narrow()) }, Format: func(v float64, _ int) string {
				if s := get(); int(v) < len(s.Times) {
					return pointTime(cx, s.Hourly, s.Times[int(v)], false)
				}
				return ""
			}, LabelStyle: axis.Merge(core.Style{Padding: core.Edges{Top: 7}})},
		}}
}

func (m *Metrics) tooltip(cx *core.Scope, one Metric, get func() Series) core.Node {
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
		core.Text{ContentFunc: func() string { s := get(); return pointTime(cx, s.Hourly, s.Times[at()], true) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		core.Text{ContentFunc: func() string { return one.Text(cx, get().Values[at()]) }, Style: ui.TypeLabel.Merge(core.Style{Color: core.ColorText, FontVariant: core.FontTabularNums}), TestID: "reading"},
	}}
}

// pointTime writes the hour in the user's zone, or the day in UTC, which Cloudflare counts days in; long adds the day to an hour, and says that a day is not the user's own.
func pointTime(cx *core.Scope, hourly bool, t time.Time, long bool) string {
	skeleton := "MMMd"
	switch {
	case hourly && long:
		t, skeleton = t.Local(), "MMMdjmm"
	case hourly:
		t, skeleton = t.Local(), "jmm"
	case long:
		return Date(cx, t, "MMMEd") + " UTC"
	}
	return Date(cx, t, skeleton)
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
