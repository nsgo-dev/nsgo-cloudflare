package workers

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base/plot"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// overview is the script's numbers, what takes its traffic and what it runs with.
func (s *scriptPage) overview(cx *core.Scope) core.Node {
	binding := core.NewSignal(cx, Binding{})
	open := core.NewSignal(cx, false)
	observability, sampling := s.observability(cx)
	return core.Group{
		kit.Scroll(
			ui.FormSection{Title: locales.LastDay(cx), TestID: "metrics", Children: []core.Node{
				kit.Async[Metrics]{Resource: s.metrics, Then: s.numbers, Style: core.Style{MinHeight: core.Pt(236)}}}},
			ui.FormSection{Title: locales.ActiveDeployment(cx), TestID: "active", Children: []core.Node{
				kit.Async[chunk[Deployment]]{Resource: s.deployments.first, IsEmpty: func(c chunk[Deployment]) bool { return len(c.items) == 0 },
					Empty: ui.FormRow{Title: locales.NotDeployed(cx)}, Then: s.active, Style: core.Style{MinHeight: core.Pt(80)}}.Render(cx)}},
			ui.FormSection{Title: locales.Runtime(cx), TestID: "runtime", Children: []core.Node{
				kit.Async[Settings]{Resource: s.settings, Then: s.runtime, Style: core.Style{MinHeight: core.Pt(80)}}.Render(cx)}},
			observability,
			// The settings' failure shows once, above.
			core.Show{When: func() bool { v, ok := s.settings.Get(); return ok && s.settings.Err() == nil && len(v.Bindings) > 0 }, Then: func(cx *core.Scope) core.Node {
				return ui.FormSection{Title: locales.Bindings(cx), TestID: "bindings", Children: []core.Node{
					core.Dynamic(func(cx *core.Scope) core.Node {
						v, _ := s.settings.Get()
						return bindingRows(cx, v.Bindings, func(b Binding) {
							binding.Set(b)
							open.Set(true)
						})
					}),
				}}
			}},
		),
		core.Dynamic(func(cx *core.Scope) core.Node {
			b := binding.Get()
			return kit.Info{Open: open, Title: b.Name, Text: typeName(cx, b.Type), TestID: "binding", Children: []core.Node{scrolled(
				core.HStack(core.Style{Gap: 8, AlignItems: core.AlignStart},
					core.Text{Content: b.Target, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
					kit.CopyButton(cx, b.Name, func() string { return b.Target })))}}
		}),
		sampling,
	}
}

// bindingRows lists bindings by type, then name. Those that lead to something open it, as an ID or a JSON text seldom fits its row.
func bindingRows(cx *core.Scope, all []Binding, show func(Binding)) core.Node {
	all = slices.Clone(all)
	slices.SortStableFunc(all, func(a, b Binding) int { return strings.Compare(typeName(cx, a.Type), typeName(cx, b.Type)) })
	rows := make(core.Group, len(all))
	for i, b := range all {
		row := ui.FormRow{Title: b.Name, TitleMaxLines: 1, TitleStyle: core.Style{FontFamily: ui.Mono, FontSize: 12}, Detail: typeName(cx, b.Type), TestID: "binding-" + b.Name}
		if b.Target != "" {
			row.Value = func() string { return b.Target }
			if show != nil {
				row.OnPress = func() { show(b) }
				row = kit.Row(row)
			}
		}
		rows[i] = row
	}
	return rows
}

// typeName is a binding's type in words, or the API's own for one this package does not know.
func typeName(cx *core.Scope, typ string) string {
	switch typ {
	case "kv_namespace":
		return locales.TypeKv(cx)
	case "d1":
		return locales.TypeD1(cx)
	case "r2_bucket":
		return locales.TypeR2(cx)
	case "queue":
		return locales.TypeQueue(cx)
	case "service":
		return locales.TypeService(cx)
	case "durable_object_namespace":
		return locales.TypeDurableObject(cx)
	case "workflow":
		return locales.TypeWorkflow(cx)
	case "ai":
		return locales.TypeAi(cx)
	case "vectorize":
		return locales.TypeVectorize(cx)
	case "hyperdrive":
		return locales.TypeHyperdrive(cx)
	case "analytics_engine":
		return locales.TypeAnalytics(cx)
	case "browser":
		return locales.TypeBrowser(cx)
	case "images":
		return locales.TypeImages(cx)
	case "assets":
		return locales.TypeAssets(cx)
	case "send_email":
		return locales.TypeEmail(cx)
	case "mtls_certificate":
		return locales.TypeCertificate(cx)
	case "plain_text", "text_blob":
		return locales.TypeText(cx)
	case "json":
		return locales.TypeJson(cx)
	case "secret_text", "secrets_store_secret":
		return locales.TypeSecret(cx)
	case "secret_key":
		return locales.TypeKey(cx)
	case "wasm_module":
		return locales.TypeWasm(cx)
	case "version_metadata":
		return locales.TypeVersion(cx)
	case "ai_search":
		return locales.TypeAiSearch(cx)
	case "ai_search_namespace":
		return locales.TypeAiSearchNamespace(cx)
	case "artifacts":
		return locales.TypeArtifacts(cx)
	case "dispatch_namespace":
		return locales.TypeDispatch(cx)
	case "federated_credential":
		return locales.TypeCredential(cx)
	case "flagship":
		return locales.TypeFlagship(cx)
	case "k2":
		return locales.TypeK2(cx)
	case "media":
		return locales.TypeMedia(cx)
	case "messaging":
		return locales.TypeMessaging(cx)
	case "oidc_token":
		return locales.TypeToken(cx)
	case "pipelines":
		return locales.TypePipeline(cx)
	case "ratelimit":
		return locales.TypeRateLimit(cx)
	case "vpc_network":
		return locales.TypeVpcNetwork(cx)
	case "vpc_service":
		return locales.TypeVpcService(cx)
	case "worker_loader":
		return locales.TypeLoader(cx)
	case "data_blob":
		return locales.TypeData(cx)
	}
	return typ
}

// active is the versions that take the traffic, and who put them there.
func (s *scriptPage) active(cx *core.Scope, get func() chunk[Deployment]) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		d := get().items[0]
		rows := core.Group{}
		for _, share := range d.Shares {
			rows = append(rows, ui.FormRow{TitleFunc: func() string { return s.versionName(share.VersionID) }, DetailFunc: func() string { return s.versionMessage(share.VersionID) },
				Control: kit.Aside(func() string { return percent(cx, share.Percentage) })})
		}
		rows = append(rows, ui.FormRow{Title: locales.Deployed(cx), Value: func() string { return kit.Time(cx, d.Created) }})
		if d.Author != "" {
			rows = append(rows, ui.FormRow{Title: locales.Author(cx), Value: func() string { return d.Author }})
		}
		return rows
	})
}

// versionName is what people call a version: its number where the list of versions has it, else the start of its ID.
func (s *scriptPage) versionName(id string) string {
	for _, v := range s.versions.items() {
		if v.ID == id {
			return locales.VersionNumber(s.cx, strconv.Itoa(v.Number))
		}
	}
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func (s *scriptPage) versionMessage(id string) string {
	for _, v := range s.versions.items() {
		if v.ID == id {
			return v.Message
		}
	}
	return ""
}

func percent(cx *core.Scope, n float64) string {
	return i18n.FormatNumberWith(cx.Env().Language(), n/100, i18n.NumberOptions{Percent: true, MaxFraction: 2})
}

func (s *scriptPage) runtime(cx *core.Scope, get func() Settings) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		v := get()
		rows := core.Group{}
		for _, row := range [][2]string{{locales.CompatibilityDate(cx), v.CompatibilityDate}, {locales.CompatibilityFlags(cx), strings.Join(v.CompatibilityFlags, ", ")},
			{locales.UsageModel(cx), s.usageModel(v.UsageModel)}, {locales.Placement(cx), placementName(cx, v.Placement)}} {
			if row[1] != "" {
				rows = append(rows, ui.FormRow{Title: row[0], Value: func() string { return row[1] }})
			}
		}
		if len(rows) == 0 {
			return ui.FormRow{Title: locales.CompatibilityDate(cx), Value: func() string { return "—" }}
		}
		return rows
	})
}

func placementName(cx *core.Scope, mode string) string {
	if mode == "smart" {
		return locales.Smart(cx)
	}
	return mode
}

// numbers are the day's figures over its hours. The pointer on an hour reads that hour.
func (s *scriptPage) numbers(cx *core.Scope, get func() Metrics) core.Node {
	hovered := core.NewSignal(cx, -1)
	figure := func(id, title string, value func() string) core.Node {
		return core.VStack(core.Style{Gap: 2, MinWidth: core.Pt(104)},
			core.Text{Content: title, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
			core.Text{ContentFunc: value, MaxLines: 1, TestID: id, Style: ui.TypeHeading.Merge(core.Style{FontVariant: core.FontTabularNums})})
	}
	count := func(n int) string { return kit.Count(cx, float64(n)) }
	cpu := func(d time.Duration) string {
		if get().Requests == 0 {
			return "—"
		}
		return millis(cx, d)
	}
	hours := func(value func(Hour) int) func() []float64 {
		return func() []float64 {
			all := get().Hours
			out := make([]float64, len(all))
			for i, h := range all {
				out[i] = float64(value(h))
			}
			return out
		}
	}
	top := func() float64 {
		most := 0
		for _, h := range get().Hours {
			most = max(most, h.Requests)
		}
		return niceTop(float64(most))
	}
	clock := func(t time.Time, skeleton string) string {
		return kit.Date(cx, t.Local(), skeleton)
	}
	reading := func() string {
		if i, all := hovered.Get(), get().Hours; i >= 0 && i < len(all) {
			return clock(all[i].Start, "jm") + " · " + locales.HourNumbers(cx, all[i].Requests, all[i].Errors)
		}
		return ""
	}
	label := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.All(4)})
	square := func(color core.Color, name string) core.Node {
		return core.HStack(core.Style{Gap: 5, AlignItems: core.AlignCenter}, core.View{Style: core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 2, Background: color}},
			core.Text{Content: name, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
	}
	return core.VStack(core.Style{Gap: 14, Padding: core.All(kit.Gutter)},
		core.HStack(core.Style{ColumnGap: 28, RowGap: 12, Wrap: core.Wrap, AlignItems: core.AlignStart},
			figure("requests", locales.Requests(cx), func() string { return count(get().Requests) }),
			figure("errors", locales.Errors(cx), func() string {
				m := get()
				if m.Requests == 0 || m.Errors == 0 {
					return count(m.Errors)
				}
				return count(m.Errors) + " (" + i18n.FormatNumberWith(cx.Env().Language(), float64(m.Errors)/float64(m.Requests), i18n.NumberOptions{Percent: true, MaxFraction: 1}) + ")"
			}),
			figure("cpu-p50", locales.CpuMedian(cx), func() string { return cpu(get().CPUP50) }),
			figure("cpu-p99", locales.CpuP99(cx), func() string { return cpu(get().CPUP99) }),
		),
		core.VStack(core.Style{Gap: 6},
			core.HStack(core.Style{Gap: 14}, square(core.ColorAccent, locales.Succeeded(cx)), square(core.ColorDanger, locales.Failed(cx)), core.Spacer(),
				core.Text{ContentFunc: reading, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}),
			plot.Plot{Count: func() int { return len(get().Hours) }, Style: core.Style{Height: core.Pt(140), Margin: core.Edges{Bottom: 20}}, TestID: "chart",
				// The axes' labels go beside the plot, as wide as the longest number.
				StyleFunc: func() core.Style {
					return core.Style{Margin: core.Edges{Bottom: 20, Right: 8 + 7*core.Points(len(count(int(top()))))}}
				},
				XScale:             func() plot.Scale { return plot.BandScale(plot.Band{PaddingInner: 0.25, PaddingOuter: 0.1}) },
				YScale:             func() plot.Scale { return plot.LinearScale(0, top()) },
				LabelFunc:          func() string { return locales.HourNumbers(cx, get().Requests, get().Errors) },
				AccessibilityValue: func() core.AccessibilityValue { return core.AccessibilityValue{Text: reading()} },
				OnHoverChange:      hovered.Set,
				Children: []core.Node{
					plot.Grid{Y: func() []float64 { return []float64{0, top() / 2, top()} }, Style: core.Style{Stroke: core.PaintColor(ui.ColorLine), StrokeWidth: 1}},
					plot.Bar{Stack: "requests", Value: hours(func(h Hour) int { return h.Requests - h.Errors }), HoverDim: 0.5, Style: core.Style{Fill: core.PaintColor(core.ColorAccent)}},
					plot.Bar{Stack: "requests", Value: hours(func(h Hour) int { return h.Errors }), HoverDim: 0.5, Style: core.Style{Fill: core.PaintColor(core.ColorDanger)}},
					plot.Axis{TickValues: func() []float64 { return []float64{0, 6, 12, 18} }, LabelStyle: label, Format: func(v float64, _ int) string {
						if all := get().Hours; int(v) < len(all) {
							return clock(all[int(v)].Start, "j")
						}
						return ""
					}},
					plot.Axis{Placement: plot.AxisRight, TickValues: func() []float64 { return []float64{0, top() / 2, top()} }, LabelStyle: label, Format: func(v float64, _ int) string { return count(int(v)) }},
				}}),
	)
}

// niceTop is the least of 2, 4, 6, 8, 10, 20, 40 and so on at or above n: an even end for an axis, whose half is whole.
func niceTop(n float64) float64 {
	for unit := 1.0; ; unit *= 10 {
		for _, step := range []float64{2, 4, 6, 8, 10} {
			if n <= step*unit {
				return step * unit
			}
		}
	}
}

// millis writes a duration of computing: "2.1 ms".
func millis(cx *core.Scope, d time.Duration) string {
	ms := float64(d) / float64(time.Millisecond)
	if ms < 100 {
		ms = math.Round(ms*10) / 10
	} else {
		ms = math.Round(ms)
	}
	return i18n.FormatUnit(cx.Env().Language(), ms, "millisecond", i18n.ShortWidth)
}
