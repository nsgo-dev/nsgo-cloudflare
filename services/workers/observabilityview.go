package workers

import (
	"context"
	"math"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// observability is what is recorded of the script's runs, and the dialog that sets how many of them.
func (s *scriptPage) observability(cx *core.Scope) (section, dialog core.Node) {
	open, traces, rate := core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, "")
	section = ui.FormSection{Title: locales.Observability(cx), TestID: "observability", Children: []core.Node{
		kit.Async[Observability]{Resource: s.observed, Style: core.Style{MinHeight: core.Pt(80)}, Then: func(cx *core.Scope, get func() Observability) core.Node {
			flip := func(id, label string, on func(*Observability) *bool, detail func() string) core.Node {
				return ui.FormRow{Title: label, DetailFunc: detail, Control: ui.Switch{Label: label, TestID: id, Disabled: s.task.Busy,
					Checked:  func() bool { o := get(); return *on(&o) },
					OnChange: func(v bool) { s.observe(func(o *Observability) { *on(o) = v }) }}}
			}
			sampling := func(id, label string, of func(Observability) Recording, isTraces bool) core.Node {
				return core.Show{When: func() bool { return of(get()).Enabled }, Then: func(cx *core.Scope) core.Node {
					value := func() string { return share(cx, of(get()).Rate) }
					return kit.Row(ui.FormRow{Title: label, Value: value, TestID: id, OnPress: func() {
						traces.Set(isTraces)
						rate.Set(percentage(of(get()).Rate))
						open.Set(true)
					}})
				}}
			}
			// What is only sent elsewhere is not found here, which the switch alone would promise.
			elsewhere := func(of func(Observability) Recording) func() string {
				return func() string {
					if r := of(get()); r.Enabled && !r.Stored {
						return exported(cx, r)
					}
					return ""
				}
			}
			logs, spans := func(o Observability) Recording { return o.Logs }, func(o Observability) Recording { return o.Traces }
			return core.Group{
				flip("observe-logs", locales.WorkersLogs(cx), func(o *Observability) *bool { return &o.Logs.Enabled }, elsewhere(logs)),
				sampling("log-sampling", locales.LogSampling(cx), logs, false),
				core.Show{When: func() bool { return get().Logs.Enabled }, Then: func(cx *core.Scope) core.Node {
					return flip("observe-invocations", locales.InvocationLogs(cx), func(o *Observability) *bool { return &o.Invocations }, nil)
				}},
				flip("observe-traces", locales.Traces(cx), func(o *Observability) *bool { return &o.Traces.Enabled }, elsewhere(spans)),
				sampling("trace-sampling", locales.TraceSampling(cx), spans, true),
			}
		}}.Render(cx)}}
	dialog = core.Dynamic(func(cx *core.Scope) core.Node {
		title, isTraces := locales.LogSampling(cx), traces.Get()
		if isTraces {
			title = locales.TraceSampling(cx)
		}
		wrong := func() bool { _, ok := rateOf(rate.Get()); return !ok }
		field := kit.TextField(locales.SamplingRate(cx), rate, ui.Input{KeyboardType: core.KeyboardDecimal, AutoFocus: true, TestID: "sampling-rate", Invalid: func() bool { return rate.Get() != "" && wrong() }})
		field.Rule = locales.SamplingRule(cx)
		return kit.Form{Open: open, Title: title, TestID: "sampling", Fields: []core.Node{field},
			// Each change sends all of the settings, so one made while a switch is on its way would take that back.
			Valid: func() bool { return !wrong() && !s.task.Busy() },
			Submit: func() func(ctx context.Context) error {
				v, _ := rateOf(rate.GetUntracked())
				return func(ctx context.Context) error {
					_, err := s.client.SetObservability(ctx, s.AccountID, s.name, func(o *Observability) {
						if isTraces {
							o.Traces.Rate = v
						} else {
							o.Logs.Rate = v
						}
					})
					return err
				}
			}, Done: s.observed.Refetch, Reload: s.observed.Refetch}
	})
	return section, dialog
}

// exported is where a recording goes that Cloudflare does not store.
func exported(cx *core.Scope, r Recording) string {
	if len(r.Destinations) == 0 {
		return locales.NotStored(cx)
	}
	return locales.OnlyExported(cx, strings.Join(r.Destinations, ", "))
}

// observe changes what is recorded.
func (s *scriptPage) observe(change func(*Observability)) {
	var now Observability
	s.task.Run(func(ctx context.Context) (err error) {
		now, err = s.client.SetObservability(ctx, s.AccountID, s.name, change)
		return err
	}, func() { kit.Settle(s.cx, s.observed, now) })
}

// share writes a sampling rate, which may be a small part of a percent.
func share(cx *core.Scope, rate float64) string {
	return i18n.FormatNumberWith(cx.Env().Language(), rate, i18n.NumberOptions{Percent: true, MaxFraction: 4})
}

// percentage is a rate as the field has it: in percent, without the digits that multiplying adds.
func percentage(rate float64) string {
	return strconv.FormatFloat(math.Round(rate*1e8)/1e6, 'f', -1, 64)
}

// rateOf reads a percentage as typed, with either decimal sign.
func rateOf(text string) (float64, bool) {
	text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(input.Narrow(text)), "%"))
	n, err := strconv.ParseFloat(strings.Replace(text, ",", ".", 1), 64)
	return n / 100, err == nil && n >= 0 && n <= 100
}
