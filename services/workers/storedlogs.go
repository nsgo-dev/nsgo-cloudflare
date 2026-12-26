package workers

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// logPage is how many stored lines load at a time.
const logPage = 100

// lastDay is the period that is chosen first.
const lastDay = "24h"

// wanted is what the stored logs' filters ask for. Each is empty for all.
type wanted struct {
	search, level, trigger, outcome string
	// period is a duration up to now, or a day of the user's as "2006-01-02".
	period string
}

// archive is the script's stored logs. It outlives its tab, as the live log does.
type archive struct {
	*scriptPage
	// shown has the tab show it in place of the live log. It first loads once it was, which begun keeps.
	shown, begun                    *core.Signal[bool]
	search, level, trigger, outcome *core.Signal[string]
	period                          *core.Signal[string]
	// typed is what stands in the search field, which counts once it is entered: each search goes over all lines of the period, and Cloudflare bounds how much an account may read.
	typed *core.Signal[string]
	first *core.Resource[found]
	next  *kit.Task

	open   *core.Signal[bool]
	chosen *core.Signal[*StoredLog]
	run    *core.Resource[opened]
}

// found is the lines loaded so far. Its query, whose period ends when the first page was asked for, is that of all pages, and tells one list from the next.
type found struct {
	query *LogQuery
	lines []StoredLog
	next  string
}

// opened is the run a line is of.
type opened struct {
	line *StoredLog
	run  StoredRun
}

func newArchive(s *scriptPage) *archive {
	cx := s.cx
	text := func(v string) *core.Signal[string] { return core.NewSignal(cx, v) }
	a := &archive{scriptPage: s, shown: core.NewSignal(cx, false), begun: core.NewSignal(cx, false), search: text(""), level: text(""), trigger: text(""), outcome: text(""), period: text(lastDay), typed: text(""), next: kit.NewTask(cx),
		open: core.NewSignal(cx, false), chosen: core.NewSignal[*StoredLog](cx, nil)}
	a.first = core.NewResource(cx, func() (wanted, bool) {
		return wanted{a.search.Get(), a.level.Get(), a.trigger.Get(), a.outcome.Get(), a.period.Get()}, a.begun.Get()
	}, func(ctx context.Context, w wanted, _ core.ResourceInfo) (found, error) {
		q := w.query(s.name, time.Now())
		page, err := s.client.StoredLogs(ctx, s.AccountID, q, logPage, "")
		return found{&q, page.Lines, page.Next}, err
	})
	a.run = core.NewResource(cx, func() (*StoredLog, bool) { return a.chosen.Get(), a.chosen.Get() != nil }, func(ctx context.Context, line *StoredLog, _ core.ResourceInfo) (opened, error) {
		run, err := s.client.StoredRun(ctx, s.AccountID, *line)
		return opened{line, run}, err
	})
	var last *LogQuery
	cx.Effect(func() {
		f, _ := a.first.Get()
		if f.query == last {
			return
		}
		last = f.query
		// The table asks once for each number of rows, and every full page has as many, so what it asked of the list before and did not get goes on in this one.
		unfinished := a.next.Stop() || core.Untracked(cx, a.next.Err) != nil
		a.next.Reset()
		if unfinished {
			cx.Post(a.more)
		}
	})
	return a
}

// query is w in Cloudflare's terms, for the script and the time now.
func (w wanted) query(script string, now time.Time) LogQuery {
	q := LogQuery{Script: script, Search: w.search, To: now}
	if length, err := time.ParseDuration(w.period); err == nil {
		q.From = now.Add(-length)
	} else if day, err := time.ParseInLocation(time.DateOnly, w.period, now.Location()); err == nil {
		q.From, q.To = day, day.AddDate(0, 0, 1)
	}
	for _, f := range [][2]string{{"$metadata.level", w.level}, {"$workers.eventType", w.trigger}, {"$workers.outcome", w.outcome}} {
		switch {
		case f[1] == "":
		case strings.Contains(f[1], ","):
			q.Filters = append(q.Filters, LogFilter{f[0], "in", f[1]})
		default:
			q.Filters = append(q.Filters, LogFilter{f[0], "eq", f[1]})
		}
	}
	return q
}

func (a *archive) loaded() found {
	return core.Untracked(a.cx, func() found { f, _ := a.first.Get(); return f })
}

// more loads the next page, if there is one.
func (a *archive) more() {
	now := a.loaded()
	if now.next == "" {
		return
	}
	var page LogPage
	a.next.RunQuiet(func(ctx context.Context) (err error) {
		page, err = a.client.StoredLogs(ctx, a.AccountID, *now.query, logPage, now.next)
		return err
	}, func() {
		// Another filter or a refresh began a new list meanwhile.
		if a.loaded().query == now.query {
			a.first.Mutate(found{now.query, slices.Concat(now.lines, page.Lines), page.Next})
		}
	})
}

func (a *archive) busy() bool     { return a.next.Busy() }
func (a *archive) failure() error { return a.next.Err() }
func (a *archive) again()         { a.more() }

// logTab is the script's logs: those that come now, or those Cloudflare stored.
func (s *scriptPage) logTab(cx *core.Scope) core.Node {
	a := s.archive
	return core.Group{
		kit.Bar(ui.Tabs[bool]{Label: locales.Logs(cx), Value: a.shown.Get, TestID: "log-kind", OnChange: func(stored bool) {
			a.shown.Set(stored)
			if stored {
				a.begun.Set(true)
			}
		}, Options: []ui.Option[bool]{{Label: locales.RealTime(cx), TestID: "show-live"}, {Value: true, Label: locales.Stored(cx), TestID: "show-stored"}}}),
		core.Show{When: a.shown.Get, Then: a.view, Else: s.logs},
	}
}

func (a *archive) view(cx *core.Scope) core.Node {
	return core.Group{
		a.filters(cx),
		kit.Async[found]{Resource: a.first, IsEmpty: func(f found) bool { return len(f.lines) == 0 }, Empty: core.Dynamic(a.blank), Then: a.table},
		foot(cx, a),
		a.dialog(cx),
	}
}

func (a *archive) filters(cx *core.Scope) core.Node {
	// Two choices share a phone's line.
	half := core.Style{FlexGrow: 1, FlexBasis: core.Pt(140), MinWidth: core.Pt(0), MaxWidth: core.Pt(190)}
	choice := func(id, label string, of *core.Signal[string], options ...ui.Option[string]) core.Node {
		for i := range options {
			first, _, _ := strings.Cut(options[i].Value, ",")
			options[i].TestID = id + "-" + cmp.Or(first, "all")
		}
		return ui.Select[string]{Label: label, Value: of.Get, OnChange: of.Set, TestID: id, Style: half, Options: options}
	}
	periods := []ui.Option[string]{{Value: "1h", Label: locales.LastHour(cx)}, {Value: lastDay, Label: locales.LastDay(cx)}, {Value: LogRetention.String(), Label: locales.LastWeek(cx)}}
	today := time.Now()
	for ago := 1; today.AddDate(0, 0, -ago-1).After(today.Add(-LogRetention)); ago++ {
		day := today.AddDate(0, 0, -ago)
		periods = append(periods, ui.Option[string]{Value: day.Format(time.DateOnly), Label: kit.Date(cx, day, "MMMEd")})
	}
	enter := func(s string) { a.search.Set(strings.TrimSpace(s)) }
	return core.HStack(core.Style{Gap: 8, RowGap: 8, Wrap: core.Wrap, FlexShrink: core.NoShrink, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}},
		ui.Input{Value: a.typed.Get, OnChange: func(s string) {
			a.typed.Set(s)
			if s == "" {
				enter(s)
			}
		}, OnSubmit: enter, OnBlur: func() { enter(a.typed.GetUntracked()) }, Placeholder: locales.SearchLogs(cx), Label: locales.SearchLogs(cx), Role: core.RoleSearchField, ReturnKeyType: core.ReturnKeySearch,
			NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "stored-search", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(0), MaxWidth: core.Pt(480)}},
		choice("log-period", locales.Period(cx), a.period, periods...),
		choice("log-level", locales.Level(cx), a.level, ui.Option[string]{Label: locales.AnyLevel(cx)}, ui.Option[string]{Value: "error", Label: locales.Errors(cx)}, ui.Option[string]{Value: "warn", Label: locales.Warnings(cx)},
			ui.Option[string]{Value: "info,log", Label: locales.Info(cx)}, ui.Option[string]{Value: "debug", Label: locales.Debug(cx)}),
		choice("log-trigger", locales.Trigger(cx), a.trigger, ui.Option[string]{Label: locales.AnyTrigger(cx)}, ui.Option[string]{Value: "fetch", Label: locales.Requests(cx)}, ui.Option[string]{Value: "scheduled,cron", Label: locales.Crons(cx)},
			ui.Option[string]{Value: "alarm", Label: locales.Alarms(cx)}, ui.Option[string]{Value: "queue", Label: locales.Queues(cx)}, ui.Option[string]{Value: "email", Label: locales.TypeEmail(cx)}, ui.Option[string]{Value: "rpc,jsrpc", Label: "RPC"}),
		// Cloudflare documents the outcome for a run's own line, so each of these may leave out the console.
		choice("log-outcome", locales.Outcome(cx), a.outcome, ui.Option[string]{Label: locales.AnyOutcome(cx)}, ui.Option[string]{Value: "ok", Label: locales.OutcomeOk(cx)}, ui.Option[string]{Value: "exception", Label: locales.OutcomeException(cx)},
			ui.Option[string]{Value: "exceededCpu", Label: locales.OutcomeCpu(cx)}, ui.Option[string]{Value: "exceededMemory", Label: locales.OutcomeMemory(cx)}, ui.Option[string]{Value: "canceled,responseStreamDisconnected", Label: locales.OutcomeCanceled(cx)}),
	)
}

// blank says why there are no lines, as far as is known.
func (a *archive) blank(cx *core.Scope) core.Node {
	if a.search.Get()+a.level.Get()+a.trigger.Get()+a.outcome.Get() != "" {
		return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
	}
	o, ok := a.observed.Get()
	switch {
	case ok && !o.Logs.Enabled:
		return kit.Blank{Icon: lucide.ScrollText, Title: locales.LogsOff(cx), TestID: "logs-off",
			Action: ui.Button{Text: locales.TurnOn(cx), TestID: "turn-on", Disabled: a.task.Busy, OnPress: func() { a.observe(func(o *Observability) { o.Logs.Enabled = true }) }}}
	case ok && !o.Logs.Stored:
		return kit.Blank{Icon: lucide.ScrollText, Title: exported(cx, o.Logs), TestID: "logs-exported"}
	}
	return kit.Blank{Icon: lucide.ScrollText, Title: locales.NoLogs(cx), TestID: "no-logs"}
}

func (a *archive) table(cx *core.Scope, get func() found) core.Node {
	mono := core.Style{FontFamily: ui.Mono, FontSize: 12, LineHeight: 17}
	title := func(l StoredLog) string { return l.title(cx, cx.Env().Window().Width < kit.CompactWidth) }
	return kit.Table[StoredLog]{TestID: "stored", Label: locales.Logs(cx), Rows: func() []StoredLog { return get().lines }, Key: func(l StoredLog) string { return l.ID }, OnLoadMore: a.more,
		OnOpen: func(l StoredLog) {
			a.chosen.Set(&l)
			a.open.Set(true)
		},
		Columns: []kit.Column[StoredLog]{
			{Title: locales.Message(cx), Flex: 1, Text: title, Cell: func(cx *core.Scope, row func() StoredLog) core.Node {
				return core.Text{ContentFunc: func() string { return title(row()) }, MaxLines: 1, Style: mono}
			}},
			{Title: locales.Status(cx), Width: 96, Trailing: true, Text: func(l StoredLog) string { return l.result(cx) }, Cell: func(cx *core.Scope, row func() StoredLog) core.Node {
				return core.Text{ContentFunc: func() string { return row().result(cx) }, MaxLines: 1, Style: mono.Merge(core.Style{FontWeight: ui.Medium}), StyleFunc: func() core.Style { return core.Style{Color: row().color()} }}
			}},
			{Title: locales.Time(cx), Width: 140, Text: func(l StoredLog) string { return kit.Date(cx, l.Time.Local(), "MMMdjms") }},
		}}
}

// title is the line on one line of text: what ran for a run's own, and else what it says.
func (l StoredLog) title(cx *core.Scope, short bool) string {
	if e := l.Event; l.Run && e.Trigger != TriggerOther && (e.Trigger != TriggerRequest || e.URL != "") {
		return e.title(cx, short)
	}
	return strings.Join(strings.Fields(l.Text), " ")
}

// result is how the run of its own line ended, or the level of another.
func (l StoredLog) result(cx *core.Scope) string {
	if l.Run {
		return l.Event.result(cx)
	}
	return l.Level
}

func (l StoredLog) color() core.Color {
	if l.Run {
		return l.Event.color()
	}
	return logLine{level: l.Level}.color()
}

// dialog is the run of the chosen line.
func (a *archive) dialog(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		line := a.chosen.Get()
		if line == nil {
			return nil
		}
		title, _, _ := strings.Cut(line.title(cx, true), "?")
		return kit.Info{Open: a.open, Title: title, TestID: "stored-run", Children: []core.Node{kit.Async[opened]{Resource: a.run, Style: core.Style{MinHeight: core.Pt(200)}, Then: func(cx *core.Scope, get func() opened) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				o := get()
				if o.line != line {
					// The run shown before stays until this one's answer comes.
					return core.VStack(core.Style{Padding: core.All(kit.Gutter), MinHeight: core.Pt(200)}, ui.Skeleton{Lines: 5, Label: locales.Loading(cx), TestID: "loading"})
				}
				sections := eventDetails(cx, o.run.Event)
				ids := core.Group{}
				for _, id := range [][2]string{{locales.Version(cx), o.run.Version}, {locales.RequestId(cx), o.run.Request}, {locales.RayId(cx), o.run.Ray}} {
					if id[1] != "" {
						ids = append(ids, kit.Value(cx, id[0], func() string { return id[1] }))
					}
				}
				if len(ids) > 0 {
					sections = append(sections, ui.FormSection{Children: ids})
				}
				return scrolled(sections...)
			})
		}}}}
	})
}
