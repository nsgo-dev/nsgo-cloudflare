package kit

import (
	"context"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// Form is a dialog that sends its fields: it stays open with what went wrong while Cloudflare refuses them, and closes once Submit succeeds. Closing it before that gives the request up. The page owns Open and the fields' signals.
type Form struct {
	Open  *core.Signal[bool]
	Title string
	// Fields are the dialog's rows, usually FormRow and Field.
	Fields []core.Node
	// Action names the button that sends the form, Save when empty.
	Action string
	// Valid holds the button until the fields can be sent.
	Valid func() bool
	// Submit reads the fields' signals and returns the request to make with what they hold, which runs on a goroutine of its own. Done runs after it succeeded.
	Submit func() func(ctx context.Context) error
	Done   func()
	// Unsaved, when set, reports whether closing the form loses what is worth a question, as in a form of many fields: Cancel then asks, and Escape leaves the form open.
	Unsaved func() bool
	// Danger, when set, is another action at the start of the footer, such as deleting what the form edits.
	Danger core.Node
	TestID string
}

// Render implements core.Node.
func (f Form) Render(cx *core.Scope) core.Node {
	task := NewTask(cx)
	opening := 0
	task.Follow(f.Open)
	cx.Effect(func() {
		if f.Open.Get() {
			opening++
		}
	})
	valid := func() bool { return f.Valid == nil || f.Valid() }
	submit := func() {
		if !core.Untracked(cx, valid) {
			return
		}
		mine := opening
		task.RunQuiet(f.Submit(), func() {
			if opening == mine {
				f.Open.Set(false)
			}
			if f.Done != nil {
				f.Done()
			}
		})
	}
	action := f.Action
	if action == "" {
		action = locales.Save(cx)
	}
	confirm := NewConfirm(cx)
	cx.Effect(func() {
		if !f.Open.Get() {
			// The form may close by itself while it asks, as when its request succeeds.
			confirm.close()
		}
	})
	leave := func() {
		if f.Unsaved == nil || !core.Untracked(cx, f.Unsaved) {
			f.Open.Set(false)
			return
		}
		confirm.Ask(locales.DiscardTitle(cx), "", locales.Discard(cx), func(context.Context) error { return nil }, func() { f.Open.Set(false) })
	}
	footer := []core.Node{
		ui.Button{Text: locales.Cancel(cx), Variant: ui.ButtonSecondary, OnPress: leave, TestID: f.TestID + "-cancel"},
		ui.Button{Text: action, OnPress: submit, Busy: task.Busy, Disabled: func() bool { return !valid() }, TestID: f.TestID + "-submit"},
	}
	if f.Danger != nil {
		footer = append([]core.Node{f.Danger, core.Spacer()}, footer...)
	}
	children := append([]core.Node{}, f.Fields...)
	children = append(children, core.Show{When: func() bool { return task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: func() string { return Explain(cx, task.Err()) }, Role: core.RoleAlert, TestID: f.TestID + "-error",
			Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger})}
	}})
	dialog := ui.Dialog{Open: f.Open.Get, OnOpenChange: func(open bool, _ base.Reason) { f.Open.Set(open) }, Title: f.Title, TestID: f.TestID,
		// Children that were typed into are not lost to a stray press outside, nor to Escape where Cancel would ask.
		NoCloseOnBackdropPress: true, NoCloseOnEscape: f.Unsaved != nil, Children: children, Footer: footer}
	if f.Unsaved == nil {
		return dialog
	}
	return core.Group{dialog, confirm}
}

// Field is a labelled control of a Form: the label above it, so long names and narrow windows both fit.
type Field struct {
	Label   string
	Control core.Node
	// Invalid, when set, marks the label while what the control holds cannot be used: an Input tells only screen readers.
	Invalid func() bool
}

// Render implements core.Node.
func (f Field) Render(*core.Scope) core.Node {
	return core.VStack(core.Style{Gap: 6},
		core.Text{Content: f.Label, StyleFunc: func() core.Style {
			color := core.ColorTextMuted
			if f.Invalid != nil && f.Invalid() {
				color = core.ColorDanger
			}
			return ui.TypeCaption.Merge(core.Style{Color: color, FontWeight: ui.Medium})
		}}, f.Control)
}

// TextField is a Field of a line of text kept in value.
func TextField(label string, value *core.Signal[string], in ui.Input) Field {
	in.Label, in.Value, in.OnChange = label, value.Get, value.Set
	in.NoAutoCorrect, in.AutoCapitalize = true, core.AutoCapitalizeNone
	return Field{Label: label, Control: in, Invalid: in.Invalid}
}

// question is what a Confirm asks now.
type question struct {
	title, text, action, typed string
	work                       func(ctx context.Context) error
	done                       func()
}

// is reports whether both ask the same.
func (q *question) is(o *question) bool {
	return q.title == o.title && q.text == o.text && q.action == o.action && q.typed == o.typed
}

// Confirm asks before something that cannot be undone. Closing it gives up the request it sent, as a Form's. A page makes one, renders it once and asks through it. What is asked while another question is open waits until the user says no to that one, and is dropped when they say yes: the button must not change what it does under their finger.
type Confirm struct {
	open  *core.Signal[bool]
	asked *core.Signal[*question]
	typed *core.Signal[string]
	next  *question
}

// NewConfirm returns the page's confirmation.
func NewConfirm(cx *core.Scope) *Confirm {
	return &Confirm{open: core.NewSignal(cx, false), asked: core.NewSignal(cx, &question{}), typed: core.NewSignal(cx, "")}
}

// Ask asks title over text, and runs work when the user presses action, then done once it succeeded.
func (c *Confirm) Ask(title, text, action string, work func(ctx context.Context) error, done func()) {
	c.AskTyped("", title, text, action, work, done)
}

// AskTyped is Ask for what takes data with it, such as a database: the user types name first.
func (c *Confirm) AskTyped(name, title, text, action string, work func(ctx context.Context) error, done func()) {
	q := &question{title: title, text: text, action: action, typed: name, work: work, done: done}
	if c.open.GetUntracked() && !q.is(c.asked.GetUntracked()) {
		c.next = q
		return
	}
	c.show(q)
}

func (c *Confirm) show(q *question) {
	c.asked.Set(q)
	c.typed.Set("")
	c.open.Set(true)
}

// close takes the question back, and the one that waits.
func (c *Confirm) close() {
	c.next = nil
	c.open.Set(false)
}

// Render implements core.Node.
func (c *Confirm) Render(cx *core.Scope) core.Node {
	task := NewTask(cx)
	task.Follow(c.open)
	cx.Effect(func() {
		if c.open.Get() {
			return
		}
		cx.Post(func() {
			if q := c.next; q != nil && !c.open.GetUntracked() {
				c.next = nil
				c.show(q)
			}
		})
	})
	matches := func() bool { q := c.asked.Get(); return q.typed == "" || c.typed.Get() == q.typed }
	run := func() {
		if !core.Untracked(cx, matches) {
			return
		}
		q := c.asked.GetUntracked()
		task.RunQuiet(q.work, func() {
			// A question asked since is not this one's to close.
			if c.asked.GetUntracked() == q {
				c.close()
			}
			if q.done != nil {
				q.done()
			}
		})
	}
	return ui.Dialog{Open: c.open.Get, OnOpenChange: func(open bool, _ base.Reason) { c.open.Set(open) }, Role: core.RoleAlertDialog, NoCloseOnBackdropPress: true, TestID: "confirm",
		TitleFunc: func() string { return c.asked.Get().title }, DescriptionFunc: func() string { return c.asked.Get().text },
		Children: []core.Node{
			core.Show{When: func() bool { return c.asked.Get().typed != "" }, Then: func(cx *core.Scope) core.Node {
				label := func() string { return locales.TypeName(cx, c.asked.Get().typed) }
				return core.VStack(core.Style{Gap: 6},
					core.Text{ContentFunc: label, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
					ui.Input{LabelFunc: label, Value: c.typed.Get, OnChange: c.typed.Set, OnSubmit: func(string) { run() }, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "confirm-name"})
			}},
			core.Show{When: func() bool { return task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return Explain(cx, task.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "confirm-error"}
			}},
		},
		Footer: []core.Node{
			ui.Button{Text: locales.Cancel(cx), Variant: ui.ButtonSecondary, OnPress: func() { c.open.Set(false) }, TestID: "confirm-cancel"},
			ui.Button{TextFunc: func() string { return c.asked.Get().action }, Variant: ui.ButtonDanger, Busy: task.Busy, Disabled: func() bool { return !matches() }, OnPress: run, TestID: "confirm-action"},
		}}
}

// Info is a dialog that shows something and only closes, with Danger at the start of its footer as a Form's.
type Info struct {
	Open        *core.Signal[bool]
	Title, Text string
	Children    []core.Node
	Danger      core.Node
	TestID      string
}

// Render implements core.Node.
func (i Info) Render(cx *core.Scope) core.Node {
	footer := []core.Node{ui.Button{Text: locales.Close(cx), Variant: ui.ButtonSecondary, OnPress: func() { i.Open.Set(false) }, TestID: i.TestID + "-close"}}
	if i.Danger != nil {
		footer = append([]core.Node{i.Danger, core.Spacer()}, footer...)
	}
	return ui.Dialog{Open: i.Open.Get, OnOpenChange: func(open bool, _ base.Reason) { i.Open.Set(open) }, Title: i.Title, Description: i.Text, Children: i.Children, Footer: footer, TestID: i.TestID}
}
