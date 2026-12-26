package workers

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// lastRun says when the trigger cron last ran and how that ended, or nothing while that is not known.
func (s *scriptPage) lastRun(cx *core.Scope, cron string) string {
	runs, _ := s.runs.Get()
	i := slices.IndexFunc(runs, func(r CronRun) bool { return r.Cron == cron })
	if i < 0 || s.runs.Err() != nil {
		return ""
	}
	return locales.LastRun(cx, kit.Ago(cx, runs[i].Started), runs[i].result(cx))
}

// result is how the run ended, in words, or Cloudflare's own for one this package does not know.
func (r CronRun) result(cx *core.Scope) string {
	switch r.Status {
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
	return r.Status
}

// pastRuns is the dialog of the latest runs of all the script's cron triggers.
func (s *scriptPage) pastRuns(cx *core.Scope, open *core.Signal[bool]) core.Node {
	return kit.Info{Open: open, Title: locales.PastRuns(cx), TestID: "past-runs", Children: []core.Node{
		kit.Async[[]CronRun]{Resource: s.runs, Style: core.Style{MinHeight: core.Pt(200)}, IsEmpty: func(runs []CronRun) bool { return len(runs) == 0 },
			Empty: core.View{Style: core.Style{MinHeight: core.Pt(200)}, Children: []core.Node{kit.Blank{Icon: lucide.CalendarClock, Title: locales.NoRuns(cx, cronWeeks), TestID: "no-runs"}}},
			Then: func(cx *core.Scope, get func() []CronRun) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					rows := core.Group{}
					for _, r := range get() {
						color := core.ColorTextMuted
						if r.Failed() {
							color = core.ColorDanger
						}
						rows = append(rows, ui.FormRow{Title: kit.Time(cx, r.Scheduled), Detail: r.Cron + " · " + locales.CpuTime(cx) + " " + millis(cx, r.CPU), TestID: "past-run",
							Control: core.Text{Content: r.result(cx), MaxLines: 1, Style: core.Style{FontSize: 13, Color: color}}})
					}
					return scrolled(ui.FormSection{Children: rows})
				})
			}},
	}}
}
