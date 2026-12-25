package workflows

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows/locales"
)

// stepPage shows a step of the instance: its attempts, what it returned in full and when it is tried again.
func (i *instancePage) stepPage(cx *core.Scope, key stepKey) base.NavPage {
	find := func() (Step, bool) {
		now, _ := i.details.Get()
		all := keyed(now.Steps)
		if at := slices.IndexFunc(all, func(s keyedStep) bool { return s.key == key }); at >= 0 {
			return all[at].Step, true
		}
		return Step{}, false
	}
	confirm := kit.NewConfirm(cx)
	there := core.NewMemo(cx, func() bool { _, ok := find(); return ok })
	step := func() Step { s, _ := find(); return s }
	// A step that ran again has another end, and with it another output.
	output := core.NewResource(cx, func() (time.Time, bool) {
		s := step()
		return s.End, s.HasOutput() && !s.Sensitive
	}, func(ctx context.Context, _ time.Time, _ core.ResourceInfo) (StepOutput, error) {
		return i.client.StepOutput(ctx, i.AccountID, i.name, i.id, Step{Type: key.kind, Name: key.name})
	})
	return kit.Page{Title: stepTitle(cx, Step{Type: key.kind, Name: key.name}), Back: i.back, TestID: "step-page",
		Actions: []core.Node{
			kit.Refresh(cx, i.details.Loading, func() { i.details.Refetch(); output.Refetch() }),
			core.Show{When: func() bool { return step().CanRestart() && i.status().CanRestart() }, Then: func(cx *core.Scope) core.Node {
				return ui.Button{Text: locales.RestartHere(cx), Icon: lucide.RotateCcw, Variant: ui.ButtonSecondary, TestID: "restart-here", OnPress: func() {
					s := core.Untracked(cx, step)
					i.restart(confirm, &s)
				}}
			}},
		},
		Body: core.Group{confirm, core.Show{When: there.Get,
			Else: func(cx *core.Scope) core.Node {
				return kit.Blank{Icon: lucide.SearchX, Title: locales.StepGone(cx), TestID: "step-gone"}
			},
			Then: func(cx *core.Scope) core.Node {
				return core.VStack(ui.FillRest,
					kit.Trouble(cx, func() error { return cmp.Or(i.details.Err(), i.poll.failed.Get()) }, i.details.Refetch),
					kit.Scroll(
						core.Dynamic(func(cx *core.Scope) core.Node { return i.stepAbout(cx, step()) }),
						i.stepOutput(cx, step, output),
						core.Dynamic(func(cx *core.Scope) core.Node { return attempts(cx, step(), i.status()) }),
						core.Dynamic(func(cx *core.Scope) core.Node { return retrySection(cx, step().Retry) })))
			}}}}.Screen(cx)
}

func (i *instancePage) stepAbout(cx *core.Scope, s Step) core.Node {
	now, _ := i.details.Get()
	name, color := stepState(cx, s, now.Status)
	rows := []core.Node{ui.FormRow{Title: locales.Status(cx), Control: ui.Badge{Text: name, Variant: color, TestID: "step-state"}}, row(locales.Type(cx), typeName(cx, s.Type))}
	add := func(title, text string) {
		if text != "" {
			rows = append(rows, row(title, text))
		}
	}
	if s.Type == StepTermination {
		add(locales.StartedBy(cx), sourceName(cx, s.Source, ""))
	}
	add(locales.EventName(cx), s.Event)
	add(locales.StartedAt(cx), kit.Time(cx, s.Start))
	end := locales.EndedAt(cx)
	if !s.Done && !s.Failed && s.Type == StepSleep {
		end = locales.Wakes(cx)
	} else if !s.Done && !s.Failed && s.Type == StepWait {
		end = locales.TimesOut(cx)
	}
	add(end, kit.Time(cx, s.End))
	add(locales.Duration(cx), stepLength(cx, s, now))
	return ui.FormSection{Children: rows, TestID: "step-about"}
}

// outputState is what the page has of a step's output.
type outputState uint8

const (
	outputNone outputState = iota
	outputFailed
	outputHidden
	outputLoading
	// outputLogged is what the log has, as all of it did not load.
	outputLogged
	outputWhole
)

func (i *instancePage) stepOutput(cx *core.Scope, step func() Step, output *core.Resource[StepOutput]) core.Node {
	state := core.NewMemo(cx, func() outputState {
		s := step()
		_, ok := output.Get()
		switch {
		case s.Failed:
			return outputFailed
		case !s.HasOutput():
			return outputNone
		case s.Sensitive:
			return outputHidden
		case output.Err() != nil:
			return outputLogged
		case !ok:
			return outputLoading
		}
		return outputWhole
	})
	return core.Dynamic(func(cx *core.Scope) core.Node {
		label := locales.Output(cx)
		switch state.Get() {
		case outputFailed:
			return following(cx, func() string { return step().Error.String() }, func(cx *core.Scope, text string) core.Node {
				if text == "" {
					return nil
				}
				return i.text(cx, locales.Error(cx), "", "step-error", text)
			})
		case outputHidden:
			return core.VStack(core.Style{Gap: 6}, caption(label), plain(locales.Hidden(cx), "step-hidden"))
		case outputLoading:
			return core.VStack(core.Style{Gap: 6}, caption(label), ui.Skeleton{Lines: 3, Label: locales.Loading(cx)})
		case outputLogged:
			return core.VStack(core.Style{Gap: 8}, kit.Trouble(cx, output.Err, output.Refetch),
				following(cx, func() string { return step().Output }, func(cx *core.Scope, text string) core.Node {
					if text == "" {
						return nil
					}
					return core.VStack(core.Style{Gap: 4}, i.text(cx, label, "", "step-output", text), core.Text{Content: locales.MaybeCut(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: inset}), TestID: "maybe-cut"})
				}))
		case outputWhole:
			return core.Dynamic(func(cx *core.Scope) core.Node {
				out, _ := output.Get()
				return core.VStack(core.Style{Gap: 4}, i.returned(cx, label, step, out), core.Show{When: func() bool { return out.Cut }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.FirstPart(cx, kit.Bytes(cx, MaxStream)), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, Padding: inset}), TestID: "first-part"}
				}})
			})
		}
		return nil
	})
}

// returned is a step's output as text, or as its size with a way to save it.
func (i *instancePage) returned(cx *core.Scope, label string, step func() Step, out StepOutput) core.Node {
	if isText(out.Data) {
		return i.text(cx, label, locales.NoOutput(cx), "step-output", string(out.Data))
	}
	return core.VStack(core.Style{Gap: 4},
		core.HStack(core.Style{Gap: 4, AlignItems: core.AlignCenter}, caption(label), core.Spacer(), save(cx, label, fileName(i.id+" "+step().Title(), ".bin"), out.Data)),
		plain(locales.Bytes(cx, kit.Bytes(cx, float64(len(out.Data)))), "step-binary"))
}

func attempts(cx *core.Scope, s Step, in Status) core.Node {
	if len(s.Attempts) == 0 {
		return nil
	}
	rows := make([]core.Node, len(s.Attempts))
	for n, a := range s.Attempts {
		name, color := stepState(cx, Step{Type: StepDo, Done: a.Done, Failed: a.Failed}, in)
		detail := kit.Time(cx, a.Start)
		if a.Done {
			detail += " · " + between(cx, a.Start, a.End)
		}
		attempt := ui.FormRow{Title: locales.Attempt(cx, n+1), Detail: detail, Control: ui.Badge{Text: name, Variant: color}, TestID: "attempt"}
		if a.Error != nil {
			attempt.Below = core.Text{Content: a.Error.String(), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger, MinWidth: core.Pt(0)})}
		}
		rows[n] = attempt
	}
	return ui.FormSection{Title: locales.AttemptLog(cx), Children: rows}
}

func retrySection(cx *core.Scope, r *Retry) core.Node {
	if r == nil {
		return nil
	}
	delay := configured(cx, r.Delay)
	switch r.Backoff {
	case "constant":
		delay = locales.Constant(cx, delay)
	case "linear":
		delay = locales.Linear(cx, delay)
	case "exponential":
		delay = locales.Exponential(cx, delay)
	}
	rows := []core.Node{row(locales.Retries(cx), locales.RetriesOf(cx, r.Limit))}
	if r.Limit > 0 && r.Delay != "" {
		rows = append(rows, row(locales.RetryDelay(cx), delay))
	}
	if r.Timeout != "" {
		rows = append(rows, row(locales.Timeout(cx), configured(cx, r.Timeout)))
	}
	return ui.FormSection{Title: locales.RetryPolicy(cx), Children: rows, TestID: "retry"}
}
