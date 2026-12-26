package workers

import (
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// maxEntries bounds the live log: the oldest go as new ones come.
const maxEntries = 500

// entry is an event of the live log, numbered as they come.
type entry struct {
	id int
	Event
}

// log is a script's live log. It outlives its tab, so what came before is still there after a look elsewhere, while the connection does not.
type log struct {
	entries *core.Signal[[]entry] // the newest last
	// held came while paused.
	held   *core.Signal[[]entry]
	paused *core.Signal[bool]
	state  *core.Signal[TailState]
	err    *core.Signal[error]
	// retry connects again after the tail gave up.
	retry *core.Signal[int]
	next  int
}

func newLog(cx *core.Scope) *log {
	return &log{entries: core.NewSignalFunc[[]entry](cx, nil, nil), held: core.NewSignalFunc[[]entry](cx, nil, nil), paused: core.NewSignal(cx, false),
		state: core.NewSignal(cx, TailConnecting), err: core.NewSignal[error](cx, nil), retry: core.NewSignal(cx, 0)}
}

// add puts events at the end.
func (l *log) add(events []Event) {
	to := l.entries
	if l.paused.GetUntracked() {
		to = l.held
	}
	all := slices.Clone(to.GetUntracked())
	for _, e := range events {
		l.next++
		all = append(all, entry{l.next, e})
	}
	to.Set(newest(all))
}

func newest(all []entry) []entry { return all[max(len(all)-maxEntries, 0):] }

func (l *log) pause(on bool) {
	l.paused.Set(on)
	if !on {
		l.entries.Set(newest(slices.Concat(l.entries.GetUntracked(), l.held.GetUntracked())))
		l.held.Set(nil)
	}
}

func (l *log) clear() {
	l.entries.Set(nil)
	l.held.Set(nil)
}

// follow runs the tail while cx, the tab's scope, lives.
func (s *scriptPage) follow(cx *core.Scope) {
	l := s.log
	cx.Effect(func() {
		l.retry.Get()
		l.state.Set(TailConnecting)
		l.err.Set(nil)
		ctx := cx.Context()
		// post drops what a tail that was left still says.
		post := func(fn func()) {
			cx.Post(func() {
				if ctx.Err() == nil {
					fn()
				}
			})
		}
		go func() {
			// A busy script has hundreds of runs a second, which show together, a few times a second.
			var mu sync.Mutex
			var waiting []Event
			flush := func() {
				mu.Lock()
				events := waiting
				waiting = nil
				mu.Unlock()
				l.add(events)
			}
			for event, err := range s.client.Tail(ctx, s.AccountID, s.name, func(state TailState) { post(func() { l.state.Set(state) }) }) {
				if err != nil {
					post(func() { l.err.Set(err) })
					return
				}
				mu.Lock()
				waiting = append(waiting, event)
				first := len(waiting) == 1
				mu.Unlock()
				if first {
					time.AfterFunc(100*time.Millisecond, func() { post(flush) })
				}
			}
		}()
	})
}

// failedOnly is the filter for runs that went wrong, beside "2" to "5" for the classes of statuses.
const failedOnly = "failed"

// logs is the live log's tab.
func (s *scriptPage) logs(cx *core.Scope) core.Node {
	l := s.log
	s.follow(cx)
	query, status := core.NewSignal(cx, ""), core.NewSignal(cx, "")
	open, chosen := core.NewSignal(cx, false), core.NewSignalFunc(cx, entry{}, nil)
	// The list asks for the key of every row, and each row for its entry: one filtering serves them all.
	shown := core.NewMemoFunc(cx, func() []entry {
		q, want := query.Get(), status.Get()
		all := l.entries.Get()
		m := kit.NewMatcher(q)
		if m.Empty() && want == "" {
			return all
		}
		var out []entry
		for _, e := range all {
			if e.matches(m, want) {
				out = append(out, e)
			}
		}
		return out
	}, nil).Get
	blank := core.Dynamic(func(cx *core.Scope) core.Node {
		switch {
		case len(l.entries.Get()) > 0:
			return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
		case l.err.Get() != nil:
			return kit.Failure(cx, l.err.Get, l.again)
		case l.state.Get() == TailLive:
			return kit.Blank{Icon: lucide.Radio, Title: locales.WaitingForRequests(cx), TestID: "waiting"}
		}
		return core.VStack(core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, ui.Spinner{Label: locales.Connecting(cx)})
	})
	width := core.NewSignal(cx, core.Points(0))
	compact := core.NewMemo(cx, func() bool {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < kit.CompactWidth
	})
	bar := func(cx *core.Scope) core.Node {
		filters := []core.Node{kit.Search(cx, query, locales.SearchLogs(cx)),
			ui.Select[string]{Label: locales.Status(cx), Value: status.Get, OnChange: status.Set, TestID: "status-filter", Style: core.Style{Width: core.Pt(112), FlexShrink: core.NoShrink},
				Options: []ui.Option[string]{{Label: locales.AllStatuses(cx)}, {Value: failedOnly, Label: locales.Failed(cx)}, {Value: "2", Label: "2xx"}, {Value: "3", Label: "3xx"}, {Value: "4", Label: "4xx"}, {Value: "5", Label: "5xx"}}}}
		controls := []core.Node{s.stateBadge(cx),
			ui.IconButton{LabelFunc: func() string {
				if l.paused.Get() {
					return locales.Resume(cx)
				}
				return locales.Pause(cx)
			}, Icon: lucide.Pause, Selected: l.paused.Get, OnPress: func() { l.pause(!l.paused.GetUntracked()) }, TestID: "pause"},
			ui.IconButton{Icon: lucide.Eraser, Label: locales.Clear(cx), Disabled: func() bool { return len(l.entries.Get())+len(l.held.Get()) == 0 }, OnPress: l.clear, TestID: "clear"}}
		if compact.Get() {
			// On one line the badge's longer texts would leave no room to read what is searched for.
			return kit.Bar(core.VStack(core.Style{Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0)}, core.HStack(core.Style{Gap: 8}, filters...),
				core.HStack(core.Style{Gap: 8}, slices.Insert(controls, 1, core.Node(core.Spacer()))...)))
		}
		return kit.Bar(slices.Concat(filters, []core.Node{core.Spacer()}, controls)...)
	}
	return core.Group{
		core.View{Style: core.Style{FlexShrink: core.NoShrink}, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{core.Dynamic(bar)}},
		core.Show{When: func() bool { return len(l.entries.Get()) > 0 }, Then: func(cx *core.Scope) core.Node { return kit.Trouble(cx, l.err.Get, l.again) }},
		// New runs come at the end, which stays in view until the reader scrolls away from it.
		core.List{TestID: "log", Style: ui.FillRest, EstimatedSize: 44, Count: func() int { return len(shown()) }, Key: func(i int) any { return shown()[i].id }, Empty: blank,
			MaintainVisibleContentPosition: &core.VisibleContentPosition{AutoscrollToBottomThreshold: 48}, InitialScrollIndex: max(len(l.entries.GetUntracked())-1, 0),
			Row: func(cx *core.Scope, r core.ListRow) core.Node {
				return logRow(cx, func() entry {
					if all, i := shown(), r.Index(); i < len(all) {
						return all[i]
					}
					return entry{}
				}, func(e entry) {
					chosen.Set(e)
					open.Set(true)
				})
			}},
		core.Dynamic(func(cx *core.Scope) core.Node { return logDialog(cx, open, chosen.Get().Event) }),
	}
}

func (l *log) again() { l.retry.Set(l.retry.GetUntracked() + 1) }

// matches reports whether the entry has query somewhere in it and the status wanted.
func (e entry) matches(m kit.Matcher, status string) bool {
	switch status {
	case "":
	case failedOnly:
		if !e.Failed() && e.Status < 500 {
			return false
		}
	default:
		if e.Status == 0 || strconv.Itoa(e.Status/100) != status {
			return false
		}
	}
	if m.Empty() {
		return true
	}
	if m.MatchOne(e.Subject) || m.MatchOne(e.Outcome) || m.MatchOne(strconv.Itoa(e.Status)) || m.MatchOne(e.Method+" "+e.URL) {
		return true
	}
	for _, line := range e.Logs {
		if m.MatchOne(line.Text) {
			return true
		}
	}
	for _, x := range e.Exceptions {
		if m.MatchOne(x.Name + ": " + x.Message) {
			return true
		}
	}
	return false
}

// stateBadge says whether the log is live, and how many events wait while it is paused.
func (s *scriptPage) stateBadge(cx *core.Scope) core.Node {
	l := s.log
	return core.HStack(core.Style{AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}, ui.Badge{TestID: "log-state", TextFunc: func() string {
		switch {
		case l.err.Get() != nil:
			return locales.Disconnected(cx)
		case l.state.Get() == TailConnecting:
			return locales.Connecting(cx)
		case l.state.Get() == TailReconnecting:
			return locales.Reconnecting(cx)
		case l.paused.Get():
			if n := len(l.held.Get()); n > 0 {
				return locales.PausedWith(cx, n)
			}
			return locales.Paused(cx)
		}
		return locales.Live(cx)
	}, VariantFunc: func() ui.BadgeVariant {
		switch {
		case l.err.Get() != nil:
			return ui.BadgeDanger
		case l.state.Get() == TailReconnecting:
			return ui.BadgeWarn
		case l.state.Get() == TailLive && !l.paused.Get():
			return ui.BadgeSuccess
		}
		return ui.BadgeNeutral
	}})
}

// maxLines is how many console lines and exceptions a row shows; the dialog has all.
const maxLines = 4

// logRow is an event: its time, result and what it was, with its console below.
func logRow(cx *core.Scope, get func() entry, show func(entry)) core.Node {
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12, LineHeight: 17}
	muted := mono.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink})
	lines := func() []logLine {
		all := get().lines()
		if len(all) > maxLines {
			all = append(all[:maxLines-1:maxLines-1], logLine{text: locales.MoreLines(cx, len(all)-maxLines+1)})
		}
		return all
	}
	short := func() bool { return cx.Env().Window().Width < 560 }
	// A reader takes the row as one thing, so its name is all that shows in it.
	spoken := func() string {
		e := get()
		parts := []string{clockTime(cx, e.Time), e.result(cx), e.title(cx, short())}
		for _, line := range lines() {
			parts = append(parts, line.text)
		}
		return strings.Join(parts, ", ")
	}
	return core.View{Role: core.RoleButton, TestID: "log-row", LabelFunc: spoken, OnPress: func(core.PressEvent) { show(get()) },
		Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Gap: 2, Padding: core.Symmetric(7, kit.Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine,
			Active: &core.Style{Background: ui.Alpha(core.ColorText, 0.05)}, FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: core.ColorFocus, OutlineOffset: -2}},
		Children: []core.Node{
			core.HStack(core.Style{Gap: 10, MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
				core.Text{ContentFunc: func() string { return clockTime(cx, get().Time) }, MaxLines: 1, Style: muted.Merge(core.Style{MinWidth: core.Pt(80)})},
				core.Text{ContentFunc: func() string { return get().result(cx) }, MaxLines: 1, Style: mono.Merge(core.Style{FlexShrink: core.NoShrink, FontWeight: ui.Medium, MinWidth: core.Pt(28)}),
					StyleFunc: func() core.Style { return core.Style{Color: get().color()} }},
				core.Text{ContentFunc: func() string { return get().title(cx, short()) }, MaxLines: 1, Style: mono.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			),
			core.Dynamic(func(cx *core.Scope) core.Node {
				rows := core.Group{}
				for _, line := range lines() {
					rows = append(rows, core.Text{Content: line.text, MaxLines: 1, Style: mono.Merge(core.Style{Color: line.color(), Padding: core.Edges{Left: 90}})})
				}
				return rows
			}),
		}}
}

// logLine is a line under an event: of its console, or an exception.
type logLine struct {
	level, text string
}

func (l logLine) color() core.Color {
	switch l.level {
	case "error":
		return core.ColorDanger
	case "warn":
		return core.ColorWarning
	}
	return core.ColorTextMuted
}

func (e Event) lines() []logLine {
	var all []logLine
	for _, l := range e.Logs {
		all = append(all, logLine{l.Level, l.Text})
	}
	for _, x := range e.Exceptions {
		// A run that logs its error before it throws it says the same twice.
		all = append(all, logLine{"error", x.text()})
	}
	return all
}

func (x Exception) text() string {
	if x.Name == "" {
		return x.Message
	}
	return x.Name + ": " + x.Message
}

// title is what ran: a request's method and address, without the host where short, or what else started it.
func (e Event) title(cx *core.Scope, short bool) string {
	switch e.Trigger {
	case TriggerRequest:
		_, address, ok := strings.Cut(e.URL, "://")
		if !ok {
			address = e.URL
		}
		if i := strings.IndexByte(address, '/'); short && i >= 0 {
			address = address[i:]
		}
		return e.Method + " " + address
	case TriggerCron:
		return locales.RanCron(cx, e.Subject)
	case TriggerAlarm:
		return locales.RanAlarm(cx)
	case TriggerQueue:
		return locales.RanQueue(cx, e.Subject)
	case TriggerEmail:
		return locales.RanEmail(cx, e.Subject)
	case TriggerRPC:
		return locales.RanRpc(cx, e.Subject)
	case TriggerTail:
		return locales.RanTail(cx)
	case TriggerNotice:
		return e.Subject
	}
	return locales.RanOther(cx)
}

// result is the status a request got, or how the run ended where that says more.
func (e Event) result(cx *core.Scope) string {
	if e.Status != 0 && (e.Outcome == "ok" || e.Outcome == "exception") {
		return strconv.Itoa(e.Status)
	}
	switch e.Outcome {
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
	case "scriptNotFound":
		return locales.OutcomeNotFound(cx)
	}
	return e.Outcome
}

func (e Event) color() core.Color {
	switch {
	case e.Failed() || e.Status >= 500:
		return core.ColorDanger
	case e.Status >= 400:
		return core.ColorWarning
	case e.Outcome == "ok" && e.Status < 300:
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

// logDialog is all of an event.
func logDialog(cx *core.Scope, open *core.Signal[bool], e Event) core.Node {
	mono := ui.TypeCode.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
	status := ""
	if e.Status != 0 {
		status = strconv.Itoa(e.Status)
	}
	duration := func(d time.Duration) string {
		if d == 0 {
			return ""
		}
		return millis(cx, d)
	}
	children := []core.Node{}
	if e.URL != "" {
		children = append(children, core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter},
			core.Text{Content: e.URL, Selectable: core.SelectableOn, Style: mono.Merge(core.Style{FlexGrow: 1})}, kit.CopyButton(cx, locales.Url(cx), func() string { return e.URL })))
	}
	outcome := e.Outcome
	if outcome != "" {
		outcome = Event{Outcome: e.Outcome}.result(cx)
	}
	children = append(children, ui.FormSection{Children: about([2]string{locales.Time(cx), kit.Time(cx, e.Time)}, [2]string{locales.Status(cx), status}, [2]string{locales.Outcome(cx), outcome},
		[2]string{locales.CpuTime(cx), duration(e.CPU)}, [2]string{locales.WallTime(cx), duration(e.Wall)})})
	block := func(at time.Time, level, text string) core.Node {
		return core.HStack(core.Style{Gap: 10, AlignItems: core.AlignStart, Padding: core.Symmetric(8, 12)},
			core.Text{Content: clockTime(cx, at), MaxLines: 1, Style: mono.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink})},
			core.Text{Content: text, Selectable: core.SelectableOn, Style: mono.Merge(core.Style{FlexGrow: 1, Color: logLine{level: level}.color()})})
	}
	if len(e.Logs) > 0 {
		rows := []core.Node{}
		for _, l := range e.Logs {
			rows = append(rows, block(l.Time, l.Level, l.Text))
		}
		children = append(children, ui.FormSection{Title: locales.Console(cx), Children: rows})
	}
	if len(e.Exceptions) > 0 {
		rows := []core.Node{}
		for _, x := range e.Exceptions {
			rows = append(rows, block(x.Time, "error", strings.TrimRight(x.text()+"\n"+x.Stack, "\n")))
		}
		children = append(children, ui.FormSection{Title: locales.Exceptions(cx), Children: rows})
	}
	title, _, _ := strings.Cut(e.title(cx, true), "?")
	return kit.Info{Open: open, Title: title, TestID: "event", Children: []core.Node{scrolled(children...)}}
}
