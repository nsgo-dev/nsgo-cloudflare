package tunnels

import (
	"cmp"
	"context"
	"errors"
	"iter"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels/locales"
)

// connectorLog is the tab that follows the log of one of the tunnel's connectors.
type connectorLog struct {
	*kit.Live[LogLine]
	d *detail
	// connector is the one picked, empty for the first.
	connector *core.Signal[string]
	level     *core.Signal[LogLevel]
}

func newConnectorLog(d *detail) *connectorLog {
	// The lines of every request, with all their headers, are only there for who asks for them.
	return &connectorLog{Live: kit.NewLive[LogLine](d.cx), d: d, connector: core.NewSignal(d.cx, ""), level: core.NewSignal(d.cx, LogInfo)}
}

// again connects once more, by then perhaps to a connector that took the place of the one that stopped.
func (l *connectorLog) again() {
	l.d.connectors.Refetch()
	l.Again()
}

func (l *connectorLog) tab(cx *core.Scope) core.Node {
	return l.d.withConnectors(cx, func(cx *core.Scope, get func() []Connector) core.Node {
		chosen := core.NewMemo(cx, func() string {
			list, id := get(), l.connector.Get()
			if len(list) > 0 && !slices.ContainsFunc(list, func(c Connector) bool { return c.ID == id }) {
				return list[0].ID
			}
			return id
		})
		l.Follow(cx, func() kit.Stream[LogLine] {
			o := LogOptions{ConnectorID: chosen.Get(), Level: l.level.Get()}
			return func(ctx context.Context, state func(socket.State)) iter.Seq2[LogLine, error] {
				return l.d.client.Logs(ctx, l.d.AccountID, l.d.id, o, func(s LogState) { state(socket.State(s)) })
			}
		})
		return l.lines(cx, get, chosen.Get)
	})
}

// failure is why the log ended, in the user's language where this package names it.
func (l *connectorLog) failure(cx *core.Scope) func() error {
	return func() error {
		switch err := l.Err.Get(); {
		case errors.Is(err, ErrLogsBusy):
			return errors.New(locales.LogBusy(cx))
		case errors.Is(err, ErrNoConnector):
			return errors.New(locales.LogUnreached(cx))
		default:
			return err
		}
	}
}

func (l *connectorLog) lines(cx *core.Scope, connectors func() []Connector, chosen func() string) core.Node {
	query := core.NewSignal(cx, "")
	open, shown := core.NewSignal(cx, false), core.NewSignalFunc(cx, LogLine{}, nil)
	// The list asks for the key of every row, and each row for its line: one filtering serves them all.
	found := core.NewMemoFunc(cx, func() []kit.LiveItem[LogLine] {
		q, all := query.Get(), l.Items.Get()
		if q == "" {
			return all
		}
		return slices.DeleteFunc(slices.Clone(all), func(i kit.LiveItem[LogLine]) bool { return !i.Value.matches(q) })
	}, nil).Get
	failure := l.failure(cx)
	blank := core.Dynamic(func(cx *core.Scope) core.Node {
		switch {
		case len(l.Items.Get()) > 0:
			return kit.Blank{Icon: lucide.SearchX, Title: locales.NothingMatches(cx), TestID: "log-no-match"}
		case l.Err.Get() != nil:
			return kit.Failure(cx, failure, l.again)
		case l.State.Get() == socket.Live:
			return kit.Blank{Icon: lucide.Radio, Title: locales.WaitingForLines(cx), TestID: "log-waiting"}
		}
		return core.VStack(core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, ui.Spinner{Label: locales.Connecting(cx)})
	})
	return core.Group{
		l.bar(cx, query, connectors, chosen),
		core.Show{When: func() bool { return len(l.Items.Get()) > 0 }, Then: func(cx *core.Scope) core.Node { return kit.Trouble(cx, failure, l.again) }},
		// New lines come at the end, which stays in view until the reader scrolls away from it.
		core.List{TestID: "log", Style: ui.FillRest, EstimatedSize: 32, Count: func() int { return len(found()) }, Key: func(i int) any { return found()[i].ID }, Empty: blank,
			MaintainVisibleContentPosition: &core.VisibleContentPosition{AutoscrollToBottomThreshold: 48}, InitialScrollIndex: max(len(l.Items.GetUntracked())-1, 0),
			Row: func(cx *core.Scope, r core.ListRow) core.Node {
				return logRow(cx, func() LogLine {
					if all, i := found(), r.Index(); i < len(all) {
						return all[i].Value
					}
					return LogLine{}
				}, func(line LogLine) {
					shown.Set(line)
					open.Set(true)
				})
			}},
		core.Dynamic(func(cx *core.Scope) core.Node { return logDialog(cx, open, shown.Get()) }),
	}
}

// bar has what the log shows and how its connection stands, on two lines in a narrow window.
func (l *connectorLog) bar(cx *core.Scope, query *core.Signal[string], connectors func() []Connector, chosen func() string) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	compact := core.NewMemo(cx, func() bool {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < kit.CompactWidth
	})
	several := core.NewMemo(cx, func() bool { return len(connectors()) > 1 })
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
		search := kit.Search(cx, query, locales.SearchLog(cx))
		choices := []core.Node{ui.Select[LogLevel]{Label: locales.Level(cx), Value: l.level.Get, OnChange: l.level.Set, TestID: "log-level", Style: core.Style{Width: core.Pt(150), FlexShrink: core.Shrink(1)},
			Options: []ui.Option[LogLevel]{{Value: LogDebug, Label: locales.AllLevels(cx)}, {Value: LogInfo, Label: locales.InfoUp(cx)}, {Value: LogWarn, Label: locales.WarnUp(cx)}, {Value: LogError, Label: locales.ErrorsOnly(cx)}}}}
		if several.Get() {
			choices = append(choices, ui.Select[string]{Label: locales.Connector(cx), Value: chosen, TestID: "log-connector", Style: core.Style{Width: core.Pt(190), FlexShrink: core.Shrink(1)}, OnChange: func(id string) {
				// Two connectors' lines would not tell which is whose.
				l.Clear()
				l.connector.Set(id)
			}, OptionsFunc: func() []ui.Option[string] {
				list := connectors()
				options := make([]ui.Option[string], 0, len(list))
				for _, c := range list {
					options = append(options, ui.Option[string]{Value: c.ID, Label: c.short()})
				}
				return options
			}})
		}
		controls := []core.Node{l.badge(cx),
			ui.IconButton{LabelFunc: func() string {
				if l.Paused.Get() {
					return locales.Resume(cx)
				}
				return locales.Pause(cx)
			}, Icon: lucide.Pause, Selected: l.Paused.Get, OnPress: func() { l.Pause(!l.Paused.GetUntracked()) }, TestID: "log-pause"},
			ui.IconButton{Icon: lucide.Eraser, Label: locales.Clear(cx), Disabled: func() bool { return len(l.Items.Get())+len(l.Held.Get()) == 0 }, OnPress: l.Clear, TestID: "log-clear"}}
		filters, controls := append([]core.Node{search}, choices...), append([]core.Node{core.Spacer()}, controls...)
		if compact.Get() {
			// On one line the badge's longer texts would leave no room to read what is searched for.
			return kit.Bar(core.VStack(core.Style{Gap: 8, FlexGrow: 1, MinWidth: core.Pt(0)}, core.HStack(core.Style{Gap: 8}, filters[:2]...), core.HStack(core.Style{Gap: 8}, slices.Concat(filters[2:], controls)...)))
		}
		return kit.Bar(append(filters, controls...)...)
	})}}
}

// short tells a connector from the tunnel's others: where it runs, and the start of its ID.
func (c Connector) short() string {
	id, _, _ := strings.Cut(c.ID, "-")
	if len(c.Connections) == 0 || c.Connections[0].OriginIP == "" {
		return id
	}
	return c.Connections[0].OriginIP + " · " + id
}

// badge says whether the log is live, and how many lines wait while it is paused.
func (l *connectorLog) badge(cx *core.Scope) core.Node {
	return core.HStack(core.Style{AlignItems: core.AlignCenter, FlexShrink: core.NoShrink}, ui.Badge{TestID: "log-state", TextFunc: func() string {
		switch {
		case l.Err.Get() != nil:
			return locales.LogDisconnected(cx)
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
		return locales.Live(cx)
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
	}})
}

// logRow is a line of the log: its time, level and message, with what else it says below.
func logRow(cx *core.Scope, get func() LogLine, show func(LogLine)) core.Node {
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12, LineHeight: 17}
	clock := func() string {
		if t := get().Time; !t.IsZero() {
			return kit.Date(cx, t.Local(), "jms")
		}
		return ""
	}
	// A reader takes the row as one thing, so its name is all that shows in it.
	spoken := func() string {
		line := get()
		parts := []string{clock(), line.Level.name(cx), line.title()}
		if more := line.more(); more != "" {
			parts = append(parts, more)
		}
		return strings.Join(parts, ", ")
	}
	return core.View{Role: core.RoleButton, TestID: "log-row", LabelFunc: spoken, OnPress: func(core.PressEvent) { show(get()) },
		Style: core.Style{FlexGrow: 1, MinWidth: core.Pt(0), Gap: 2, Padding: core.Symmetric(7, kit.Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine,
			Active: &core.Style{Background: ui.Alpha(core.ColorText, 0.05)}, FocusVisible: &core.Style{OutlineWidth: 2, OutlineColor: core.ColorFocus, OutlineOffset: -2}},
		Children: []core.Node{
			core.HStack(core.Style{Gap: 10, MinWidth: core.Pt(0), AlignItems: core.AlignCenter},
				core.Text{ContentFunc: clock, MaxLines: 1, Style: mono.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.NoShrink, MinWidth: core.Pt(80)})},
				core.Text{ContentFunc: func() string { return get().Level.name(cx) }, MaxLines: 1, Style: mono.Merge(core.Style{FlexShrink: core.NoShrink, FontWeight: ui.Medium, MinWidth: core.Pt(52)}),
					StyleFunc: func() core.Style { return core.Style{Color: get().Level.color()} }},
				core.Text{ContentFunc: func() string { return get().title() }, MaxLines: 1, Style: mono.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}),
			core.Show{When: func() bool { return get().more() != "" }, Then: func(*core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return get().more() }, MaxLines: 1, Style: mono.Merge(core.Style{Color: core.ColorTextMuted, Padding: core.Edges{Left: 90}})}
			}},
		}}
}

// failed is the line's error, which cloudflared keeps apart from the message.
func (l LogLine) failed() string {
	for _, f := range l.Fields {
		if f.Name == "error" {
			return f.Value
		}
	}
	return ""
}

// title is what happened: a request that failed has an error and no message.
func (l LogLine) title() string { return cmp.Or(l.Message, l.failed(), l.Event) }

// more is the line's other fields on one line, the error first.
func (l LogLine) more() string {
	var parts []string
	for _, f := range l.Fields {
		switch {
		case f.Name != "error":
			parts = append(parts, f.Name+"="+f.Value)
		case l.Message != "":
			parts = slices.Insert(parts, 0, f.Value)
		}
	}
	return strings.Join(parts, " ")
}

func (l LogLine) matches(query string) bool {
	fields := []string{l.Message, l.Event, string(l.Level)}
	for _, f := range l.Fields {
		fields = append(fields, f.Name+"="+f.Value)
	}
	return kit.Matches(query, fields...)
}

func (l LogLevel) name(cx *core.Scope) string {
	switch l {
	case LogDebug:
		return locales.LevelDebug(cx)
	case LogInfo:
		return locales.LevelInfo(cx)
	case LogWarn:
		return locales.LevelWarn(cx)
	case LogError:
		return locales.LevelError(cx)
	}
	return string(l)
}

func (l LogLevel) color() core.Color {
	switch l {
	case LogError:
		return core.ColorDanger
	case LogWarn:
		return core.ColorWarning
	}
	return core.ColorTextMuted
}

// logDialog is all of a line.
func logDialog(cx *core.Scope, open *core.Signal[bool], line LogLine) core.Node {
	row := func(title, value string) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return value }}
	}
	children := []core.Node{
		core.HStack(core.Style{Gap: 8, AlignItems: core.AlignStart},
			core.Text{Content: line.title(), Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			kit.CopyButton(cx, locales.LogLine(cx), line.title)),
		ui.FormSection{Children: []core.Node{row(locales.Time(cx), kit.Time(cx, line.Time)), row(locales.Level(cx), line.Level.name(cx)), row(locales.LogEvent(cx), line.Event)}},
	}
	details := make([]Setting, 0, len(line.Fields))
	for _, f := range line.Fields {
		// Without a message the error stands above already.
		if line.Message != "" || f.Name != "error" {
			details = append(details, Setting(f))
		}
	}
	if len(details) > 0 {
		children = append(children, pairs(locales.Details(cx), "log-details", details))
	}
	return kit.Info{Open: open, Title: locales.LogLine(cx), TestID: "log-line", Children: []core.Node{
		// A long line may be taller than the window, whose button it would push out.
		core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{core.VStack(core.Style{Gap: 12}, children...)}}}}
}
