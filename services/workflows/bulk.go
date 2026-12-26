package workflows

import (
	"context"
	"maps"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// action is what can be done to several instances. Cloudflare takes one at a time.
type action struct {
	id   string
	icon func() *core.SVG
	name func(cx *core.Scope) string
	can  func(Status) bool
	do   func(ctx context.Context, c *Client, account, workflow, id string) (Status, error)
	// doing and done name the action while it goes on and after it, for n instances.
	doing, done func(cx *core.Scope, n int) string
	// title and text ask first, nil for what can be taken back.
	title func(cx *core.Scope, n int) string
	text  func(cx *core.Scope) string
}

var actions = []action{
	{id: "pause", icon: lucide.Pause, can: Status.CanPause, do: func(ctx context.Context, c *Client, account, workflow, id string) (Status, error) {
		return c.Pause(ctx, account, workflow, id)
	}, name: func(cx *core.Scope) string { return locales.Pause(cx) }, doing: func(cx *core.Scope, n int) string { return locales.PausingMany(cx, n) }, done: func(cx *core.Scope, n int) string { return locales.PausedMany(cx, n) }},
	{id: "resume", icon: lucide.Play, can: Status.CanResume, do: func(ctx context.Context, c *Client, account, workflow, id string) (Status, error) {
		return c.Resume(ctx, account, workflow, id)
	}, name: func(cx *core.Scope) string { return locales.Resume(cx) }, doing: func(cx *core.Scope, n int) string { return locales.ResumingMany(cx, n) }, done: func(cx *core.Scope, n int) string { return locales.ResumedMany(cx, n) }},
	{id: "restart", icon: lucide.RotateCcw, can: Status.CanRestart, do: func(ctx context.Context, c *Client, account, workflow, id string) (Status, error) {
		return c.Restart(ctx, account, workflow, id, nil)
	}, name: func(cx *core.Scope) string { return locales.Restart(cx) }, doing: func(cx *core.Scope, n int) string { return locales.RestartingMany(cx, n) }, done: func(cx *core.Scope, n int) string { return locales.RestartedMany(cx, n) },
		title: func(cx *core.Scope, n int) string { return locales.RestartManyTitle(cx, n) }, text: func(cx *core.Scope) string { return locales.RestartManyText(cx) }},
	{id: "terminate", icon: lucide.CircleStop, can: Status.CanTerminate, do: func(ctx context.Context, c *Client, account, workflow, id string) (Status, error) {
		return c.Terminate(ctx, account, workflow, id, false)
	}, name: func(cx *core.Scope) string { return locales.Terminate(cx) }, doing: func(cx *core.Scope, n int) string { return locales.TerminatingMany(cx, n) }, done: func(cx *core.Scope, n int) string { return locales.TerminatedMany(cx, n) },
		title: func(cx *core.Scope, n int) string { return locales.TerminateManyTitle(cx, n) }, text: func(cx *core.Scope) string { return locales.TerminateManyText(cx) }},
}

// batch is an action on several instances, one after another.
type batch struct {
	action action
	all    int
	done   int
	// left are the IDs still to come, and failed those Cloudflare refused, with why.
	left   []string
	failed []failedOne
	// going says that a request is out or another follows, and stopping that none is to.
	going, stopping bool
}

type failedOne struct {
	id  string
	err error
}

// tried is how many requests were answered.
func (b batch) tried() int { return b.done + len(b.failed) }

// picked are the loaded instances that are selected, in the list's order.
func (w *workflowPage) picked() []Instance {
	c, _ := w.loaded()
	chosen := w.selected.Get()
	return slices.DeleteFunc(slices.Clone(c.items), func(one Instance) bool { return !chosen[one.ID] })
}

func (w *workflowPage) pick(on bool, ids ...string) {
	next := maps.Clone(w.selected.GetUntracked())
	for _, id := range ids {
		if on {
			next[id] = true
		} else {
			delete(next, id)
		}
	}
	w.selected.Set(next)
}

func (w *workflowPage) unpick() { w.selected.Set(map[string]bool{}) }

// selection takes the filters' place while instances are selected.
func (w *workflowPage) selection(cx *core.Scope) core.Node {
	all := func() bool {
		picked := w.selected.Get()
		return !slices.ContainsFunc(w.shown(), func(one Instance) bool { return !picked[one.ID] })
	}
	open := core.NewSignal(cx, false)
	// The menu stays the same while what is selected changes, as with each poll: one made anew would lose the press it is under.
	items := make([]core.Node, len(actions))
	for i, a := range actions {
		item := ui.MenuItem{Text: a.name(cx), Icon: a.icon, TestID: a.id + "-selected", OnSelect: func() { w.askMany(a) },
			Disabled: func() bool {
				return !slices.ContainsFunc(w.picked(), func(one Instance) bool { return a.can(one.Status) })
			}}
		if a.id == "terminate" {
			item.Variant = ui.MenuItemDanger
		}
		items[i] = item
	}
	return kit.Bar(
		ui.Checkbox{Label: locales.SelectAll(cx), Checked: all, Indeterminate: func() bool { return !all() }, TestID: "select-all", OnChange: func(on bool) {
			if !on {
				w.unpick()
				return
			}
			var ids []string
			for _, one := range core.Untracked(cx, w.shown) {
				ids = append(ids, one.ID)
			}
			w.pick(true, ids...)
		}},
		core.Text{ContentFunc: func() string { return locales.Selected(cx, len(w.picked())) }, MaxLines: 1, Style: ui.TypeLabel, TestID: "selected"},
		core.Spacer(),
		ui.Button{Text: locales.ClearSelection(cx), Variant: ui.ButtonGhost, TestID: "clear-selection", OnPress: w.unpick},
		ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, TestID: "selection-actions",
			Trigger: ui.Button{Text: locales.Actions(cx), Variant: ui.ButtonSecondary}, Placement: core.PlaceBottom, Align: core.AlignEnd, Children: items})
}

// askMany starts a on the selected instances whose status lets it, after a question when it cannot be taken back.
func (w *workflowPage) askMany(a action) {
	cx := w.page.cx
	picked := core.Untracked(cx, w.picked)
	var ids []string
	for _, one := range picked {
		if a.can(one.Status) {
			ids = append(ids, one.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	start := func() {
		w.batch.Set(batch{action: a, all: len(ids), left: ids, going: true})
		w.batching.Set(true)
		w.advance()
	}
	if a.title == nil {
		start()
		return
	}
	text := a.text(cx)
	if rest := len(picked) - len(ids); rest > 0 {
		text += " " + locales.StayAsTheyAre(cx, rest)
	}
	w.confirm.Ask(a.title(cx, len(ids)), text, a.name(cx), func(context.Context) error { return nil }, start)
}

// hopeless reports whether what comes after err would fail for the same reason.
func hopeless(err error) bool {
	switch session.KindOf(err) {
	case session.KindForbidden, session.KindSignedOut, session.KindOffline, session.KindRateLimited:
		return true
	}
	return false
}

// advance does the next instance of the batch, or ends it.
func (w *workflowPage) advance() {
	b := w.batch.GetUntracked()
	if len(b.left) == 0 || b.stopping {
		w.finish(b)
		return
	}
	id := b.left[0]
	var refused error
	w.batchTask.RunQuiet(func(ctx context.Context) error {
		_, refused = b.action.do(ctx, w.client, w.AccountID, w.name, id)
		// The page may be gone, and nothing is to follow then.
		return ctx.Err()
	}, func() {
		b := w.batch.GetUntracked()
		b.left = b.left[1:]
		if refused == nil {
			b.done++
		} else {
			b.failed = append(slices.Clone(b.failed), failedOne{id, refused})
			b.stopping = b.stopping || hopeless(refused)
		}
		w.batch.Set(b)
		w.advance()
	})
}

// finish leaves what did not work selected, for another try.
func (w *workflowPage) finish(b batch) {
	b.going = false
	w.batch.Set(b)
	rest := map[string]bool{}
	for _, one := range b.failed {
		rest[one.id] = true
	}
	for _, id := range b.left {
		rest[id] = true
	}
	w.selected.Set(rest)
	w.poll.now()
	w.page.poll.now()
	if len(rest) == 0 {
		w.batching.Set(false)
		kit.Notify(w.page.cx, b.action.done(w.page.cx, b.done))
	}
}

// batchDialog says how far a batch is, and in the end what it did not do.
func (w *workflowPage) batchDialog(cx *core.Scope) core.Node {
	going := core.NewMemo(cx, func() bool { return w.batch.Get().going })
	kit.Hold(cx, going.Get)
	close := func() { w.batching.Set(false) }
	stopped := func() bool { b := w.batch.Get(); return !b.going && len(b.left) > 0 }
	kit.Covers(cx, w.batching.Get)
	return ui.Dialog{Open: w.batching.Get, NoCloseOnEscape: true, NoCloseOnBackdropPress: true, TestID: "batch",
		OnOpenChange: func(open bool, _ base.Reason) {
			if !open && !going.GetUntracked() {
				close()
			}
		},
		TitleFunc: func() string {
			b := w.batch.Get()
			switch {
			case b.action.id == "":
				return ""
			case b.going:
				return b.action.doing(cx, b.all)
			}
			return b.action.done(cx, b.done)
		},
		Children: []core.Node{
			ui.Progress{LabelFunc: func() string { b := w.batch.Get(); return locales.Progress(cx, b.tried(), b.all) }, Value: func() float32 { b := w.batch.Get(); return float32(b.tried()) * 100 / float32(max(b.all, 1)) }, TestID: "batch-progress"},
			core.Text{Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "batch-count", ContentFunc: func() string {
				b := w.batch.Get()
				text := locales.Progress(cx, b.tried(), b.all)
				if n := len(b.failed); n > 0 {
					text += " · " + locales.FailedMany(cx, n)
				}
				return text
			}},
			core.Show{When: stopped, Then: func(cx *core.Scope) core.Node {
				return core.Text{Content: locales.NotTried(cx, len(core.Untracked(cx, w.batch.Get).left)), Style: ui.TypeBody, TestID: "batch-left"}
			}},
			core.Show{When: func() bool { return len(w.batch.Get().failed) > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.Scroll{Label: locales.Failures(cx), TestID: "batch-failures", Style: core.Style{MaxHeight: core.Pt(240)}, Children: []core.Node{core.VStack(core.Style{Gap: 10},
					core.Each(func() []failedOne { return w.batch.Get().failed }, func(one failedOne) string { return one.id }, func(cx *core.Scope, item func() failedOne, _ func() int) core.Node {
						return core.VStack(core.Style{Gap: 2},
							core.Text{ContentFunc: func() string { return item().id }, MaxLines: 1, Style: ui.TypeLabel},
							core.Text{ContentFunc: func() string { return kit.Explain(cx, item().err) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger})})
					})),
				}}
			}},
		},
		Footer: []core.Node{core.Show{When: going.Get,
			Then: func(cx *core.Scope) core.Node {
				return ui.Button{Text: locales.Stop(cx), Variant: ui.ButtonSecondary, TestID: "batch-stop", Busy: func() bool { return w.batch.Get().stopping }, OnPress: func() {
					// The request that is out ends first: what became of its instance would not be known.
					b := w.batch.GetUntracked()
					b.stopping = true
					w.batch.Set(b)
				}}
			},
			Else: func(cx *core.Scope) core.Node {
				return ui.Button{Text: locales.Close(cx), Variant: ui.ButtonSecondary, TestID: "batch-close", OnPress: close}
			}}},
	}
}
