package workflows

import (
	"context"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// instanceTab is a part of an instance's page.
type instanceTab uint8

const (
	tabSteps instanceTab = iota
	tabData
	tabAbout
)

// stepKey finds a step again in a newer log: its type and name, and which of those with both it is.
type stepKey struct {
	kind StepType
	name string
	nth  int
}

// keyedStep is a step of the log with its key.
type keyedStep struct {
	Step
	key stepKey
}

func (k stepKey) String() string {
	id := string(k.kind) + "-" + k.name
	if k.nth > 0 {
		id += strings.Repeat("+", k.nth)
	}
	return id
}

func keyed(steps []Step) []keyedStep {
	list, seen := make([]keyedStep, len(steps)), map[stepKey]int{}
	for i, s := range steps {
		key := stepKey{kind: s.Type, name: s.Name}
		list[i] = keyedStep{s, stepKey{kind: s.Type, name: s.Name, nth: seen[key]}}
		seen[key]++
	}
	return list
}

// instancePage is the state of an instance's page, which the pages of its steps share.
type instancePage struct {
	*workflowPage
	cx      *core.Scope
	id      string
	tab     *core.Signal[instanceTab]
	confirm *kit.Confirm
	details *core.Resource[Details]
	poll    *poll
	// task runs what needs no question first.
	task *kit.Task

	sending       *core.Signal[bool]
	kind, payload *core.Signal[string]
}

func (w *workflowPage) instance(cx *core.Scope, id string, top func() bool) base.NavPage {
	i := &instancePage{workflowPage: w, cx: cx, id: id, tab: core.NewSignal(cx, tabSteps), confirm: kit.NewConfirm(cx), task: kit.NewTask(cx),
		sending: core.NewSignal(cx, false), kind: core.NewSignal(cx, ""), payload: core.NewSignal(cx, "")}
	i.details = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Details, error) {
		return w.client.Instance(ctx, w.AccountID, w.name, id)
	})
	i.poll = newPoll(cx, func() time.Duration {
		now, ok := i.details.Get()
		switch {
		case !ok || i.details.Err() != nil || !top() && !i.stepOnTop():
			return 0
		case now.Status.moving() && len(now.Steps) > 500:
			// The log comes whole each time.
			return 15 * time.Second
		case now.Status.moving():
			return 3 * time.Second
		case now.Status == Waiting:
			return 15 * time.Second
		}
		return 0
	}, i.details.Loading, i.details.Refetch, func() { i.details.Get() }, func() (func(context.Context) error, func()) {
		var fresh Details
		return func(ctx context.Context) (err error) {
			fresh, err = w.client.Instance(ctx, w.AccountID, w.name, id)
			return err
		}, func() { i.details.Mutate(fresh) }
	})
	return kit.Page{Title: id, Back: w.back, TestID: "instance-page",
		Actions: []core.Node{kit.Refresh(cx, i.details.Loading, i.details.Refetch), i.actions(cx)},
		Body: core.Group{
			core.Show{When: func() bool { return session.KindOf(i.details.Err()) == session.KindNotFound },
				Then: func(cx *core.Scope) core.Node {
					return kit.Blank{Icon: lucide.SearchX, Title: locales.InstanceGone(cx), TestID: "instance-gone"}
				},
				Else: func(cx *core.Scope) core.Node {
					return kit.Async[Details]{Resource: i.details, Then: i.body}
				}},
			i.eventForm(cx), i.confirm,
		}}.Screen(cx)
}

// stepOnTop reports whether the page of one of the instance's steps shows.
func (i *instancePage) stepOnTop() bool {
	routes := i.nav.Routes()
	return routes[len(routes)-1].in == i
}

func (i *instancePage) status() Status { now, _ := i.details.Get(); return now.Status }

// waitsFor is the step in which the instance waits for an event now.
func (i *instancePage) waitsFor() (Step, bool) {
	now, _ := i.details.Get()
	if !now.Status.CanReceive() {
		return Step{}, false
	}
	for _, s := range now.Steps {
		if s.Type == StepWait && !s.Done && !s.Failed && s.Event != "" {
			return s, true
		}
	}
	return Step{}, false
}

// actions is the menu of what can be done to the instance as it is now.
func (i *instancePage) actions(cx *core.Scope) core.Node {
	status := core.NewMemo(cx, i.status)
	when := func(can func(Status) bool) func() bool { return func() bool { return can(status.Get()) } }
	return kit.MoreWhile(locales.More(cx),
		kit.Choice{When: when(Status.CanReceive), Item: ui.MenuItem{Text: locales.SendEvent(cx), Icon: lucide.Send, TestID: "send-event", OnSelect: i.sendEvent}},
		kit.Choice{When: when(Status.CanPause), Item: ui.MenuItem{Text: locales.Pause(cx), Icon: lucide.Pause, TestID: "pause", OnSelect: i.pause}},
		kit.Choice{When: when(Status.CanResume), Item: ui.MenuItem{Text: locales.Resume(cx), Icon: lucide.Play, TestID: "resume", OnSelect: i.resume}},
		kit.Choice{When: when(Status.CanRestart), Item: ui.MenuItem{Text: locales.Restart(cx), Icon: lucide.RotateCcw, TestID: "restart", OnSelect: func() { i.restart(i.confirm, nil) }}},
		kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashInstance.In(i.AccountID, i.name, i.id))},
		kit.Choice{When: when(func(now Status) bool { return now.CanTerminate() && now != RollingBack }), Item: ui.MenuItem{Text: locales.RollbackAndTerminate(cx), Icon: lucide.Undo2, Variant: ui.MenuItemDanger, TestID: "rollback", OnSelect: func() { i.terminate(true) }}},
		kit.Choice{When: when(Status.CanTerminate), Item: ui.MenuItem{Text: locales.Terminate(cx), Icon: lucide.CircleStop, Variant: ui.MenuItemDanger, TestID: "terminate", OnSelect: func() { i.terminate(false) }}},
	)
}

// changed shows the status a request gave the instance, and asks for what else it changed.
func (i *instancePage) changed(now Status, done string) {
	kit.Notify(i.page.cx, done)
	d, ok := core.Untracked(i.cx, func() Details { d, _ := i.details.Get(); return d }), now != ""
	if ok && d.ID != "" {
		d.Status = now
		i.details.Mutate(d)
	}
	i.poll.now()
	i.workflowPage.poll.now()
	i.page.poll.now()
}

func (i *instancePage) pause() {
	var now Status
	i.task.Run(func(ctx context.Context) (err error) {
		now, err = i.client.Pause(ctx, i.AccountID, i.name, i.id)
		return err
	}, func() {
		done := locales.WillPause(i.page.cx)
		if now == Paused {
			done = locales.NowPaused(i.page.cx)
		}
		i.changed(now, done)
	})
}

func (i *instancePage) resume() {
	var now Status
	i.task.Run(func(ctx context.Context) (err error) {
		now, err = i.client.Resume(ctx, i.AccountID, i.name, i.id)
		return err
	}, func() { i.changed(now, locales.Resumed(i.page.cx)) })
}

// restart asks through confirm, then runs the instance again from a step, or from its start for nil.
func (i *instancePage) restart(confirm *kit.Confirm, from *Step) {
	cx := i.page.cx
	title, text := locales.RestartTitle(cx), locales.RestartText(cx)
	if from != nil {
		title, text = locales.RestartHereTitle(cx, from.Title()), locales.RestartHereText(cx)
	}
	var now Status
	confirm.Ask(title, text, locales.Restart(cx), func(ctx context.Context) (err error) {
		now, err = i.client.Restart(ctx, i.AccountID, i.name, i.id, from)
		return err
	}, func() {
		if from != nil {
			i.nav.Pop(1)
		}
		i.changed(now, locales.Restarted(cx))
	})
}

func (i *instancePage) terminate(rollback bool) {
	cx := i.page.cx
	text, action, done := locales.TerminateText(cx), locales.Terminate(cx), locales.NowTerminated(cx)
	if rollback {
		text, action, done = locales.RollbackText(cx), locales.RollbackAndTerminate(cx), locales.NowRollingBack(cx)
	}
	var now Status
	i.confirm.Ask(locales.TerminateTitle(cx), text, action, func(ctx context.Context) (err error) {
		now, err = i.client.Terminate(ctx, i.AccountID, i.name, i.id, rollback)
		return err
	}, func() {
		if now == Terminated {
			done = locales.NowTerminated(cx)
		}
		i.changed(now, done)
	})
}

func (i *instancePage) sendEvent() {
	waits := core.Untracked(i.cx, func() Step { s, _ := i.waitsFor(); return s })
	i.kind.Set(waits.Event)
	i.payload.Set("")
	i.sending.Set(true)
}

func (i *instancePage) eventForm(cx *core.Scope) core.Node {
	return kit.Form{Open: i.sending, Title: locales.SendEvent(cx), Action: locales.Send(cx), TestID: "event-form",
		Fields: []core.Node{
			nameField(locales.EventType(cx), "event-type", "", locales.BadType(cx), i.kind),
			jsonField(cx, locales.Payload(cx), "event-payload", i.payload),
		},
		Valid: func() bool { return ValidID(i.kind.Get()) && jsonProblem(cx, i.payload.Get()) == "" },
		Submit: func() func(ctx context.Context) error {
			kind, payload := i.kind.GetUntracked(), i.payload.GetUntracked()
			return func(ctx context.Context) error {
				return i.client.SendEvent(ctx, i.AccountID, i.name, i.id, kind, payload)
			}
		},
		Done: func() {
			kit.Notify(i.page.cx, locales.EventSent(i.page.cx))
			i.poll.now()
		}}
}

func (i *instancePage) body(cx *core.Scope, get func() Details) core.Node {
	return core.VStack(ui.FillRest,
		kit.Trouble(cx, i.poll.failed.Get, i.details.Refetch),
		i.head(cx, get),
		tabs(i.id, i.tab, ui.Option[instanceTab]{Value: tabSteps, Label: locales.Steps(cx), TestID: "tab-steps"},
			ui.Option[instanceTab]{Value: tabData, Label: locales.Data(cx), TestID: "tab-data"},
			ui.Option[instanceTab]{Value: tabAbout, Label: locales.Details(cx), TestID: "tab-about"}),
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch i.tab.Get() {
			case tabData:
				return i.data(cx, get)
			case tabAbout:
				return i.about(cx, get)
			}
			return i.steps(cx, get)
		}))
}

// head is what matters most of an instance: its status and times, why it failed and what it waits for.
func (i *instancePage) head(cx *core.Scope, get func() Details) core.Node {
	muted := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
	return core.VStack(core.Style{Gap: 8, FlexShrink: core.NoShrink, Padding: core.Edges{Top: 10, Right: kit.Gutter, Bottom: 6, Left: kit.Gutter}},
		core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter},
			statusBadge(cx, "status", func() Status { return get().Status }),
			core.Text{TestID: "times", MaxLines: 1, Style: muted, ContentFunc: func() string {
				d := get()
				if d.Start.IsZero() {
					return kit.Ago(cx, d.Queued)
				}
				return kit.Ago(cx, d.Start) + " · " + between(cx, d.Start, d.End)
			}}),
		core.Show{When: func() bool { return get().Error != nil }, Then: func(*core.Scope) core.Node {
			return core.Text{TestID: "error", MaxLines: 3, ContentFunc: func() string { return get().Error.String() }, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger})}
		}},
		core.Show{When: func() bool { return get().Rollback != nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{TestID: "rolled-back", MaxLines: 3, Style: muted, ContentFunc: func() string {
				r := get().Rollback
				switch {
				case r == nil:
					return ""
				case !r.Failed:
					return locales.RolledBack(cx)
				case r.Error == nil:
					return locales.RollbackFailed(cx)
				}
				return locales.RollbackFailed(cx) + " · " + r.Error.String()
			}}
		}},
		core.Show{When: func() bool { _, ok := i.waitsFor(); return ok }, Then: func(cx *core.Scope) core.Node {
			line := func(text func(Step) string, style core.Style) core.Node {
				return core.Text{MaxLines: 1, ContentFunc: func() string { s, _ := i.waitsFor(); return text(s) }, Style: style}
			}
			return core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter, Padding: core.Edges{Bottom: 4}},
				core.VStack(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Gap: 2},
					line(func(s Step) string { return locales.WaitingFor(cx, s.Event) }, ui.TypeBody),
					line(func(s Step) string {
						if s.End.IsZero() {
							return ""
						}
						return locales.Until(cx, kit.Time(cx, s.End))
					}, muted)),
				ui.Button{Text: locales.SendEvent(cx), Icon: lucide.Send, Variant: ui.ButtonSecondary, OnPress: i.sendEvent, TestID: "answer"})
		}})
}

func stepIcon(t StepType) func() *core.SVG {
	switch t {
	case StepSleep:
		return lucide.Moon
	case StepWait:
		return lucide.Hourglass
	case StepRollback:
		return lucide.Undo2
	case StepTermination:
		return lucide.CircleStop
	}
	return lucide.Footprints
}

// stepLength is how long a step took, or takes so far.
func stepLength(cx *core.Scope, s Step, in Details) string {
	end := s.End
	if !s.Done && !s.Failed {
		// The end of a sleep or a wait still going is the one planned. What was going when the instance ended went on no longer than that.
		end = in.End
	}
	return between(cx, s.Start, end)
}

// stepResult is what came of a step, on one line.
func stepResult(cx *core.Scope, s Step) string {
	var last *Failure
	if n := len(s.Attempts); n > 0 {
		last = s.Attempts[n-1].Error
	}
	switch {
	case s.Failed:
		return oneLine(s.Error.String())
	case !s.Done && last != nil:
		return oneLine(last.String())
	case s.Sensitive && s.Done:
		return locales.Hidden(cx)
	case s.Type == StepTermination:
		return locales.TerminatedBy(cx, sourceName(cx, s.Source, ""))
	case s.Type == StepWait && !s.Done:
		return s.Event
	}
	if s.Type == StepRollback && s.Output == "" {
		return typeName(cx, s.Type)
	}
	return oneLine(s.Output)
}

func (i *instancePage) steps(cx *core.Scope, get func() Details) core.Node {
	rows := core.NewSignalFunc[[]keyedStep](cx, nil, nil)
	cx.Effect(func() { rows.Set(keyed(get().Steps)) })
	return kit.Table[keyedStep]{TestID: "step", Label: locales.Steps(cx), Rows: rows.Get, Key: func(s keyedStep) string { return s.key.String() }, Name: func(s keyedStep) string { return stepTitle(cx, s.Step) },
		OnOpen: func(s keyedStep) { i.nav.Push(route{in: i, step: s.key}) },
		Empty:  kit.Blank{Icon: lucide.ListTree, Title: locales.NoSteps(cx), TestID: "no-steps"},
		Columns: []kit.Column[keyedStep]{
			{Title: locales.Step(cx), Flex: 1.4, Text: func(s keyedStep) string { return stepTitle(cx, s.Step) }, Cell: func(cx *core.Scope, row func() keyedStep) core.Node {
				return core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter, MinWidth: core.Pt(0)},
					core.Icon{SVGFunc: func() *core.SVG { return stepIcon(row().Type)() }, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), FlexShrink: core.NoShrink, Color: core.ColorTextMuted}},
					core.Text{ContentFunc: func() string { return stepTitle(cx, row().Step) }, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})})
			}},
			{Title: locales.Output(cx), Flex: 1.6, Wide: true, Text: func(s keyedStep) string { return stepResult(cx, s.Step) }},
			{Title: locales.Attempts(cx), Width: 64, End: true, Wide: true, Text: func(s keyedStep) string {
				if len(s.Attempts) == 0 {
					return ""
				}
				return kit.Count(cx, float64(len(s.Attempts)))
			}},
			{Title: locales.Duration(cx), Width: 100, Text: func(s keyedStep) string { return stepLength(cx, s.Step, get()) }},
			{Title: locales.Status(cx), Width: 100, Trailing: true, Text: func(s keyedStep) string { name, _ := stepState(cx, s.Step, get().Status); return name }, Cell: func(cx *core.Scope, row func() keyedStep) core.Node {
				state := func() (string, ui.BadgeVariant) { return stepState(cx, row().Step, get().Status) }
				return ui.Badge{TextFunc: func() string { name, _ := state(); return name }, VariantFunc: func() ui.BadgeVariant { _, color := state(); return color }}
			}},
		}}
}

// text shows something to read and to copy, indented when it is JSON, and none when there is nothing.
func (i *instancePage) text(cx *core.Scope, label, none, id, text string) core.Node {
	if text == "" {
		return core.VStack(core.Style{Gap: 6}, caption(label), plain(none, id+"-none"))
	}
	shown, language := pretty(text)
	var body core.Node = editor.Editor{Label: label, DefaultValue: shown, Language: language, ReadOnly: true, NoLineNumbers: true, NoActiveLine: true, NoFolding: language == "", SoftWrap: true, ScrollBeyondLastLine: -1, MinRows: 1, MaxRows: 24, TestID: id}
	ext, pad := ".txt", core.Points(8)
	if language != "" {
		// The editor keeps room for its fold markers before JSON.
		ext, pad = ".json", 0
	}
	if len(shown) > maxShown {
		body, pad = plain(locales.TooLarge(cx, kit.Bytes(cx, float64(len(text)))), id+"-large"), 0
	}
	return core.VStack(core.Style{Gap: 4},
		core.HStack(core.Style{Gap: 4, AlignItems: core.AlignCenter}, caption(label), core.Spacer(), kit.CopyButton(cx, label, func() string { return text }), save(cx, label, fileName(i.id+" "+id, ext), []byte(text))),
		core.View{Style: core.Style{Padding: core.Symmetric(6, pad), BorderWidth: 1, BorderColor: ui.ColorLine, CornerRadius: 8, Overflow: core.Hidden}, Children: []core.Node{body}})
}

func save(cx *core.Scope, label, name string, data []byte) core.Node {
	return ui.IconButton{Icon: lucide.Download, Label: locales.SaveNamed(cx, label), TestID: "save", OnPress: func() {
		cx.SaveFile(core.SaveOptions{Name: name, Data: data}, func(_ bool, _ string, err error) { kit.Fail(cx, err) })
	}}
}

// inset is where the words around a card start, which is where a form's section has its title.
var inset = core.Symmetric(0, 12)

func caption(text string) core.Node {
	return core.Text{Content: text, Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium, Padding: inset})}
}

func plain(text, id string) core.Node {
	return core.Text{Content: text, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, Padding: inset}), TestID: id}
}

// following builds a part of a page from a text of the instance, again only when that changes.
func following(cx *core.Scope, text func() string, build func(cx *core.Scope, text string) core.Node) core.Node {
	now := core.NewMemo(cx, text)
	return core.Dynamic(func(cx *core.Scope) core.Node { return build(cx, now.Get()) })
}

func (i *instancePage) data(cx *core.Scope, get func() Details) core.Node {
	return kit.Scroll(
		following(cx, func() string { return get().Error.String() }, func(cx *core.Scope, text string) core.Node {
			if text == "" {
				return nil
			}
			return i.text(cx, locales.Error(cx), "", "error-text", text)
		}),
		following(cx, func() string { return get().Output }, func(cx *core.Scope, text string) core.Node {
			return i.text(cx, locales.Output(cx), locales.NoOutput(cx), "output", text)
		}),
		following(cx, func() string { return get().Params }, func(cx *core.Scope, text string) core.Node {
			return i.text(cx, locales.Params(cx), locales.NoParams(cx), "params", text)
		}))
}

func (i *instancePage) about(_ *core.Scope, get func() Details) core.Node {
	return kit.Scroll(core.Dynamic(func(cx *core.Scope) core.Node {
		d := get()
		rows := []core.Node{row(locales.StartedBy(cx), sourceName(cx, d.Source, ""))}
		add := func(title, text string) {
			if text != "" {
				rows = append(rows, row(title, text))
			}
		}
		add(locales.EventName(cx), d.Event)
		add(locales.Cron(cx), d.Cron)
		add(locales.ScheduledFor(cx), kit.Time(cx, d.Scheduled))
		add(locales.QueuedAt(cx), kit.Time(cx, d.Queued))
		add(locales.StartedAt(cx), kit.Time(cx, d.Start))
		add(locales.EndedAt(cx), kit.Time(cx, d.End))
		return ui.FormSection{TestID: "instance-about", Children: append(rows,
			kit.Value(cx, locales.InstanceId(cx), func() string { return d.ID }), kit.Value(cx, locales.Version(cx), func() string { return d.Version }))}
	}))
}
