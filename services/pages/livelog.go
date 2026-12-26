package pages

import (
	"context"
	"iter"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages/locales"
)

// failedOnly is the filter for runs that went wrong, beside "2" to "5" for the classes of statuses.
const failedOnly = "failed"

// liveLog is the page that follows the runs of a deployment's Functions while it is open.
func (s *service) liveLog(cx *core.Scope, r route) base.NavPage {
	l := kit.NewLive[Run](cx)
	l.Follow(cx, func() kit.Stream[Run] {
		return func(ctx context.Context, state func(socket.State)) iter.Seq2[Run, error] {
			return s.client.Tail(ctx, s.AccountID, r.Project, r.Deployment, func(t TailState) { state(socket.State(t)) })
		}
	})
	query, status := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	open, chosen := core.NewSignal(cx, false), core.NewSignalFunc(cx, Run{}, nil)
	// The list asks for the key of every row, and each row for its run: one filtering serves them all.
	shown := core.NewMemoFunc(cx, func() []kit.LiveItem[Run] {
		q, want := query.Get(), status.Get()
		all := l.Items.Get()
		if q == "" && want == "" {
			return all
		}
		return slices.DeleteFunc(slices.Clone(all), func(i kit.LiveItem[Run]) bool { return !i.Value.matches(q, want) })
	}, nil).Get
	blank := core.Dynamic(func(cx *core.Scope) core.Node {
		switch {
		case len(l.Items.Get()) > 0:
			return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
		case l.Err.Get() != nil:
			return kit.Failure(cx, l.Err.Get, l.Again)
		case l.State.Get() == socket.Live:
			return kit.Blank{Icon: lucide.Radio, Title: locales.WaitingForRequests(cx), TestID: "waiting"}
		}
		return core.VStack(core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, ui.Spinner{Label: locales.Connecting(cx)})
	})
	list := core.List{TestID: "live-log", Style: ui.FillRest, EstimatedSize: 44, Count: func() int { return len(shown()) }, Key: func(i int) any { return shown()[i].ID }, Empty: blank,
		// New runs come at the end, which stays in view until the reader scrolls away from it.
		MaintainVisibleContentPosition: &core.VisibleContentPosition{AutoscrollToBottomThreshold: 48},
		Row: func(cx *core.Scope, row core.ListRow) core.Node {
			return runRow(cx, func() Run {
				if all, i := shown(), row.Index(); i < len(all) {
					return all[i].Value
				}
				return Run{}
			}, func(r Run) {
				chosen.Set(r)
				open.Set(true)
			})
		}}
	body := core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, query, locales.SearchLogs(cx)),
			ui.Select[string]{Label: locales.Status(cx), Value: status.Get, OnChange: status.Set, TestID: "status-filter", Style: core.Style{Width: core.Pt(112), FlexShrink: core.NoShrink},
				Options: []ui.Option[string]{{Label: locales.AllStatuses(cx)}, {Value: failedOnly, Label: locales.Failed(cx)}, {Value: "2", Label: "2xx"}, {Value: "3", Label: "3xx"}, {Value: "4", Label: "4xx"}, {Value: "5", Label: "5xx"}}}),
		core.HStack(core.Style{Gap: 8, Padding: core.Edges{Left: kit.Gutter, Right: kit.Gutter, Bottom: 8}, FlexShrink: core.NoShrink}, liveBadge(cx, l), core.Spacer(),
			ui.IconButton{LabelFunc: func() string {
				if l.Paused.Get() {
					return locales.Resume(cx)
				}
				return locales.Pause(cx)
			}, Icon: lucide.Pause, Selected: l.Paused.Get, OnPress: func() { l.Pause(!l.Paused.GetUntracked()) }, TestID: "pause"},
			ui.IconButton{Icon: lucide.Eraser, Label: locales.Clear(cx), Disabled: func() bool { return len(l.Items.Get())+len(l.Held.Get()) == 0 }, OnPress: l.Clear, TestID: "clear"}),
		core.Show{When: func() bool { return len(l.Items.Get()) > 0 }, Then: func(cx *core.Scope) core.Node { return kit.Trouble(cx, l.Err.Get, l.Again) }},
		list)
	details := core.Dynamic(func(cx *core.Scope) core.Node { return runDialog(cx, open, chosen.Get()) })
	return kit.Page{Title: locales.LiveLog(cx), Back: s.back, TestID: "live-page", Body: core.Group{body, details}}.Screen(cx)
}

// matches reports whether the run has query somewhere in it and the status wanted.
func (r Run) matches(query, status string) bool {
	switch status {
	case "":
	case failedOnly:
		if !r.Failed() && r.Status < 500 {
			return false
		}
	default:
		if r.Status == 0 || strconv.Itoa(r.Status/100) != status {
			return false
		}
	}
	fields := []string{r.Method + " " + r.URL, r.Notice, r.Outcome, strconv.Itoa(r.Status)}
	for _, line := range r.lines() {
		fields = append(fields, line.Text)
	}
	return kit.Matches(query, fields...)
}

// liveBadge says whether the log is live, and how many runs wait while it is paused.
func liveBadge(cx *core.Scope, l *kit.Live[Run]) core.Node {
	return ui.Badge{TestID: "log-state", TextFunc: func() string {
		switch {
		case l.Err.Get() != nil:
			return locales.Disconnected(cx)
		case l.State.Get() == socket.Connecting:
			return locales.Connecting(cx)
		case l.State.Get() == socket.Reconnecting:
			return locales.Reconnecting(cx)
		case l.Paused.Get():
			if n := len(l.Held.Get()); n > 0 {
				return locales.PausedWith(cx, n)
			}
			return locales.Paused(cx)
		}
		return locales.LiveNow(cx)
	}, VariantFunc: func() ui.BadgeVariant {
		switch {
		case l.Err.Get() != nil:
			return ui.BadgeDanger
		case l.State.Get() == socket.Reconnecting:
			return ui.BadgeWarn
		case l.State.Get() == socket.Live && !l.Paused.Get():
			return ui.BadgeSuccess
		}
		return ui.BadgeNeutral
	}}
}

// maxLines is how many console lines and exceptions a row shows; the dialog has all.
const maxLines = 4

// runRow is a run: its time, result and request, with its console below.
func runRow(cx *core.Scope, get func() Run, show func(Run)) core.Node {
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12, LineHeight: 17}
	muted := mono.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink})
	lines := func() []ConsoleLine {
		all := get().lines()
		if len(all) > maxLines {
			all = append(all[:maxLines-1:maxLines-1], ConsoleLine{Text: locales.MoreLines(cx, len(all)-maxLines+1)})
		}
		return all
	}
	// A reader takes the row as one thing, so its name is all that shows in it.
	spoken := func() string {
		r := get()
		parts := []string{clockTime(cx, r.Time), r.result(cx), r.title(cx)}
		for _, line := range lines() {
			parts = append(parts, line.Text)
		}
		return strings.Join(parts, ", ")
	}
	return core.View{Role: core.RoleButton, TestID: "run", LabelFunc: spoken, OnPress: func(core.PressEvent) { show(get()) },
		Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Gap: 2, Padding: core.Symmetric(7, kit.Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine,
			Active: &core.Style{Background: ui.Alpha(core.ColorText, 0.05)}, FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: core.ColorFocus, OutlineOffset: -2}},
		Children: []core.Node{
			core.HStack(core.Style{Gap: 10, MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
				core.Text{ContentFunc: func() string { return clockTime(cx, get().Time) }, MaxLines: 1, Style: muted.Merge(core.Style{MinWidth: core.Pt(80)})},
				core.Text{ContentFunc: func() string { return get().result(cx) }, MaxLines: 1, Style: mono.Merge(core.Style{FlexShrink: core.NoShrink, FontWeight: ui.Medium, MinWidth: core.Pt(28)}),
					StyleFunc: func() core.Style { return core.Style{Color: get().color()} }},
				core.Text{ContentFunc: func() string { return get().title(cx) }, MaxLines: 1, Style: mono.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			),
			core.Dynamic(func(cx *core.Scope) core.Node {
				rows := core.Group{}
				for _, line := range lines() {
					rows = append(rows, core.Text{Content: line.Text, MaxLines: 1, Style: mono.Merge(core.Style{Color: levelColor(line.Level), Padding: core.Edges{Left: 90}})})
				}
				return rows
			}),
		}}
}

func levelColor(level string) core.Color {
	switch level {
	case "error":
		return core.ColorDanger
	case "warn":
		return core.ColorWarning
	}
	return core.ColorTextMuted
}

// lines are the run's console with its exceptions at the end.
func (r Run) lines() []ConsoleLine {
	all := slices.Clone(r.Console)
	for _, x := range r.Exceptions {
		all = append(all, ConsoleLine{Time: x.Time, Level: "error", Text: x.text()})
	}
	return all
}

func (x Exception) text() string {
	if x.Name == "" {
		return x.Message
	}
	return x.Name + ": " + x.Message
}

// title is the request's method and path: the host is the deployment's or one of its project's, which the dialog has.
func (r Run) title(cx *core.Scope) string {
	switch {
	case r.Notice != "":
		return r.Notice
	case r.URL == "":
		return locales.UnknownEvent(cx)
	}
	_, address, ok := strings.Cut(r.URL, "://")
	if !ok {
		address = r.URL
	}
	if i := strings.IndexByte(address, '/'); i >= 0 {
		address = address[i:]
	}
	return r.Method + " " + address
}

// result is the status the request got, or how the run ended where that says more.
func (r Run) result(cx *core.Scope) string {
	if r.Status != 0 && (r.Outcome == "ok" || r.Outcome == "exception") {
		return strconv.Itoa(r.Status)
	}
	return outcomeText(cx, r.Outcome)
}

func outcomeText(cx *core.Scope, outcome string) string {
	switch outcome {
	case "ok":
		return locales.OutcomeOk(cx)
	case "exception":
		return locales.OutcomeException(cx)
	case "exceededCpu":
		return locales.OutcomeCpu(cx)
	case "exceededMemory":
		return locales.OutcomeMemory(cx)
	case "canceled", "responseStreamDisconnected":
		return locales.OutcomeCanceled(cx)
	}
	return outcome
}

func (r Run) color() core.Color {
	switch {
	case r.Failed() || r.Status >= 500:
		return core.ColorDanger
	case r.Status >= 400:
		return core.ColorWarning
	case r.Outcome == "ok" && r.Status < 300:
		return core.ColorSuccess
	}
	return core.ColorTextMuted
}

func clockTime(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return kit.Date(cx, t.Local(), "jms")
}

// runDialog is all of a run: its request, its console and its exceptions.
func runDialog(cx *core.Scope, open *core.Signal[bool], r Run) core.Node {
	mono := ui.TypeCode.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
	children := []core.Node{}
	if r.URL != "" {
		children = append(children, core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter},
			core.Text{Content: r.URL, Selectable: core.SelectableOn, Style: mono.Merge(core.Style{FlexGrow: 1})}, kit.CopyButton(cx, locales.Url(cx), func() string { return r.URL })))
	}
	facts := []core.Node{}
	fact := func(label, value string) {
		if value != "" {
			facts = append(facts, ui.FormRow{Title: label, Value: func() string { return value }})
		}
	}
	fact(locales.Time(cx), kit.Time(cx, r.Time))
	if r.Status != 0 {
		fact(locales.Status(cx), strconv.Itoa(r.Status))
	}
	fact(locales.Outcome(cx), outcomeText(cx, r.Outcome))
	fact(locales.CpuTime(cx), millis(cx, r.CPU))
	fact(locales.WallTime(cx), millis(cx, r.Wall))
	children = append(children, ui.FormSection{Children: facts})
	block := func(at time.Time, level, text string) core.Node {
		return core.HStack(core.Style{Gap: 10, AlignItems: core.AlignStart, Padding: core.Symmetric(8, 12)},
			core.Text{Content: clockTime(cx, at), MaxLines: 1, Style: mono.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink})},
			core.Text{Content: text, Selectable: core.SelectableOn, Style: mono.Merge(core.Style{FlexGrow: 1, Color: levelColor(level)})})
	}
	if len(r.Console) > 0 {
		rows := []core.Node{}
		for _, l := range r.Console {
			rows = append(rows, block(l.Time, l.Level, l.Text))
		}
		children = append(children, ui.FormSection{Title: locales.Console(cx), Children: rows})
	}
	if len(r.Exceptions) > 0 {
		rows := []core.Node{}
		for _, x := range r.Exceptions {
			rows = append(rows, block(x.Time, "error", strings.TrimRight(x.text()+"\n"+x.Stack, "\n")))
		}
		children = append(children, ui.FormSection{Title: locales.Exceptions(cx), Children: rows})
	}
	title, _, _ := strings.Cut(r.title(cx), "?")
	return kit.Info{Open: open, Title: title, TestID: "run-info", Children: []core.Node{
		core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{core.VStack(core.Style{Gap: 16}, children...)}}}}
}

// millis is a duration in milliseconds, empty when Cloudflare did not tell it.
func millis(cx *core.Scope, d time.Duration) string {
	if d == 0 {
		return ""
	}
	return i18n.FormatUnit(cx.Env().Language(), math.Round(float64(d)/float64(time.Millisecond)*10)/10, "millisecond", i18n.ShortWidth)
}
