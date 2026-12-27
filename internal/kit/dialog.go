package kit

import (
	"context"
	"strings"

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
	// Reload, when set, loads what the form changes again. It runs when the form closes after a request that may have been carried out though it did not succeed, as one whose answer was lost.
	Reload func()
	// Unsaved, when set, reports whether closing the form loses what is worth a question, as in a form of many fields: Cancel, Escape and a press outside then ask.
	Unsaved func() bool
	// Reads says that Submit changes nothing at Cloudflare, as a filter or an export, so that the form works where nothing may be changed. Any other then only shows what it holds.
	Reads bool
	// Ends, when set, hears how a Submit that takes long ended, unless the form was closed before: TellEnd makes one.
	Ends func(err error)
	// Danger, when set, is another action at the start of the footer, such as deleting what the form edits.
	Danger core.Node
	TestID string
}

// Render implements core.Node.
func (f Form) Render(cx *core.Scope) core.Node {
	task := NewTask(cx)
	task.Ends = f.Ends
	opening := 0
	task.Follow(f.Open)
	Covers(cx, f.Open.Get)
	cx.Effect(func() {
		if f.Open.Get() {
			opening++
		} else if f.Reload != nil && task.Unsure() {
			f.Reload()
		}
	})
	readOnly := !f.Reads && ReadOnlyKey.Use(cx)
	if readOnly {
		// There is nothing to save, so nothing is lost either.
		f.Unsaved, f.Danger = nil, nil
	}
	valid := func() bool { return !readOnly && (f.Valid == nil || f.Valid()) }
	submit := func() {
		if !core.Untracked(cx, valid) || core.Untracked(cx, task.Busy) {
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
	submitKey.Provide(cx, submit)
	footer := []core.Node{
		ui.Button{Text: locales.Cancel(cx), Variant: ui.ButtonSecondary, OnPress: leave, TestID: f.TestID + "-cancel"},
		ui.Button{Text: action, OnPress: submit, Busy: task.Busy, Disabled: func() bool { return !valid() }, TestID: f.TestID + "-submit"},
	}
	if readOnly {
		footer = []core.Node{ui.Button{Text: locales.Close(cx), Variant: ui.ButtonSecondary, OnPress: leave, TestID: f.TestID + "-cancel"}}
	}
	if f.Danger != nil {
		footer = append([]core.Node{f.Danger, core.Spacer()}, footer...)
	}
	// A dialog clips what is taller than the window, as many fields are, or few on a phone with its keyboard up: they scroll, and the buttons stay. The padding leaves room for the ring around a focused field.
	fields := core.Scroll{TestID: f.TestID + "-fields", Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0), Margin: core.All(-3)}, Children: []core.Node{core.VStack(core.Style{Gap: 12, Padding: core.All(3)}, f.Fields...)}}
	children := []core.Node{fields}
	if readOnly {
		children = append(children, readOnlyNote(cx, f.TestID))
	}
	children = append(children, core.Show{When: func() bool { return task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: func() string { return Explain(cx, task.Err()) }, Role: core.RoleAlert, TestID: f.TestID + "-error",
			Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger})}
	}})
	dialog := ui.Dialog{Open: f.Open.Get, OnOpenChange: func(open bool, _ base.Reason) { f.Open.Set(open) }, Title: f.Title, TestID: f.TestID,
		// What was typed is not lost to a stray press outside.
		NoCloseOnBackdropPress: true, Children: children, Footer: footer}
	if f.Unsaved == nil {
		return dialog
	}
	dialog.NoCloseOnEscape, dialog.OnCancel = true, leave
	return core.Group{dialog, confirm}
}

// readOnlyNote says in the dialog id why its action is missing.
func readOnlyNote(cx *core.Scope, id string) core.Node {
	return core.Text{Content: locales.ReadOnly(cx), Role: core.RoleStatus, TestID: id + "-read-only", Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})}
}

// submitKey is how the fields of a Form send it.
var submitKey = core.NewKey[func()]("nsgo-cloudflare submit", nil)

// Entry is an Input in which Return sends the Form it stands in, unless it has several lines or an OnSubmit of its own. A Field makes one of an Input it holds itself.
type Entry struct{ ui.Input }

// Render implements core.Node.
func (e Entry) Render(cx *core.Scope) core.Node {
	in := e.Input
	if submit := submitKey.Use(cx); submit != nil && in.OnSubmit == nil && !in.Multiline {
		// The focus stays, since the form does too while something is wrong with it.
		in.OnSubmit, in.SubmitBehavior = func(string) { submit() }, core.SubmitBehaviorSubmit
	}
	return in
}

// Toggle is a switch among the fields of a form, flush with them. A ui.FormRow has the padding of the card it belongs in, which a dialog's fields have none of.
type Toggle struct {
	Title, Detail string
	Value         *core.Signal[bool]
	Disabled      func() bool
	TestID        string
}

// Render implements core.Node.
func (t Toggle) Render(*core.Scope) core.Node {
	words := []core.Node{core.Text{Content: t.Title, Style: ui.TypeBody}}
	if t.Detail != "" {
		words = append(words, core.Text{Content: t.Detail, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
	}
	return core.HStack(core.Style{Gap: 12, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween},
		core.VStack(core.Style{Gap: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, words...),
		ui.Switch{Label: t.Title, Checked: t.Value.Get, OnChange: t.Value.Set, Disabled: t.Disabled, TestID: t.TestID})
}

// Field is a labelled control of a Form: the label above it, so long names and narrow windows both fit.
type Field struct {
	Label   string
	Control core.Node
	// Invalid, when set, reports whether what the control holds cannot be used.
	Invalid func() bool
	// Rule says under the control what it takes, while Invalid holds: a colour alone says nothing to who cannot tell it.
	Rule string
}

// Render implements core.Node.
func (f Field) Render(*core.Scope) core.Node {
	control := f.Control
	if in, ok := control.(ui.Input); ok {
		control = Entry{in}
	}
	below := []core.Node{control}
	if f.Rule != "" && f.Invalid != nil {
		below = append(below, core.Show{When: f.Invalid, Then: func(*core.Scope) core.Node {
			return core.Text{Content: f.Rule, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger})}
		}})
	}
	label := core.Text{Content: f.Label, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}
	return core.VStack(core.Style{Gap: 6}, append([]core.Node{label}, below...)...)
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
	// plain is an answer that destroys nothing, whose button is not red.
	plain bool
	work  func(ctx context.Context) error
	done  func()
}

// is reports whether both ask the same.
func (q *question) is(o *question) bool {
	return q.title == o.title && q.text == o.text && q.action == o.action && q.typed == o.typed && q.plain == o.plain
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

// AskPlain is Ask for what destroys nothing but deserves a question all the same, such as what costs money or sends a message: its button is an ordinary one.
func (c *Confirm) AskPlain(title, text, action string, work func(ctx context.Context) error, done func()) {
	c.ask(&question{title: title, text: text, action: action, plain: true, work: work, done: done})
}

// AskTyped is Ask for what takes data with it, such as a database: the user types name first.
func (c *Confirm) AskTyped(name, title, text, action string, work func(ctx context.Context) error, done func()) {
	c.ask(&question{title: title, text: text, action: action, typed: name, work: work, done: done})
}

func (c *Confirm) ask(q *question) {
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

// Asking reports whether a question is open, for who has to go on after a no.
func (c *Confirm) Asking() bool { return c.open.Get() }

// close takes the question back, and the one that waits.
func (c *Confirm) close() {
	c.next = nil
	c.open.Set(false)
}

// Render implements core.Node.
func (c *Confirm) Render(cx *core.Scope) core.Node {
	task := NewTask(cx)
	task.Follow(c.open)
	Covers(cx, c.open.Get)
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
	// A name is asked for only where data goes. Without one the question may be about something of the app's own, such as text not saved; if it is not, the session refuses the request and the question says so.
	readOnly := ReadOnlyKey.Use(cx)
	barred := func() bool { return readOnly && c.asked.Get().typed != "" }
	matches := func() bool {
		if barred() {
			return false
		}
		q := c.asked.Get()
		return q.typed == "" || strings.TrimSpace(c.typed.Get()) == strings.TrimSpace(q.typed)
	}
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
	plain := core.NewMemo(cx, func() bool { return c.asked.Get().plain })
	return ui.Dialog{Open: c.open.Get, OnOpenChange: func(open bool, _ base.Reason) { c.open.Set(open) }, Role: core.RoleAlertDialog, NoCloseOnBackdropPress: true, TestID: "confirm",
		TitleFunc: func() string { return c.asked.Get().title }, DescriptionFunc: func() string { return c.asked.Get().text },
		Children: []core.Node{
			core.Show{When: barred, Then: func(cx *core.Scope) core.Node { return readOnlyNote(cx, "confirm") }},
			core.Show{When: func() bool { return c.asked.Get().typed != "" && !barred() }, Then: func(cx *core.Scope) core.Node {
				label := func() string { return locales.TypeName(cx, c.asked.Get().typed) }
				return core.VStack(core.Style{Gap: 6},
					core.Text{ContentFunc: label, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
					ui.Input{LabelFunc: label, Value: c.typed.Get, OnChange: c.typed.Set, OnSubmit: func(string) { run() }, SubmitBehavior: core.SubmitBehaviorSubmit, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "confirm-name"})
			}},
			core.Show{When: func() bool { return task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return Explain(cx, task.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "confirm-error"}
			}},
		},
		Footer: []core.Node{
			ui.Button{Text: locales.Cancel(cx), Variant: ui.ButtonSecondary, OnPress: func() { c.open.Set(false) }, TestID: "confirm-cancel"},
			core.Dynamic(func(*core.Scope) core.Node {
				variant := ui.ButtonDanger
				if plain.Get() {
					variant = ui.ButtonPrimary
				}
				return ui.Button{TextFunc: func() string { return c.asked.Get().action }, Variant: variant, Busy: task.Busy, Disabled: func() bool { return !matches() }, OnPress: run, TestID: "confirm-action"}
			}),
		}}
}

// Info is a dialog that shows something and only closes, with Danger at the start of its footer as a Form's.
type Info struct {
	Open        *core.Signal[bool]
	Title, Text string
	Children    []core.Node
	Danger      core.Node
	// Width is for Children that need another than a dialog's own.
	Width  core.Points
	TestID string
}

// Render implements core.Node.
func (i Info) Render(cx *core.Scope) core.Node {
	Covers(cx, i.Open.Get)
	footer := []core.Node{ui.Button{Text: locales.Close(cx), Variant: ui.ButtonSecondary, OnPress: func() { i.Open.Set(false) }, TestID: i.TestID + "-close"}}
	if i.Danger != nil && !ReadOnlyKey.Use(cx) {
		footer = append([]core.Node{i.Danger, core.Spacer()}, footer...)
	}
	var style func() core.Style
	if i.Width > 0 {
		style = DialogWidth(cx, i.Width)
	}
	return ui.Dialog{Open: i.Open.Get, OnOpenChange: func(open bool, _ base.Reason) { i.Open.Set(open) }, Title: i.Title, Description: i.Text, Children: i.Children, Footer: footer, StyleFunc: style, TestID: i.TestID}
}

// DialogWidth is the StyleFunc of a dialog that wants another width than its own. A phone keeps the window's: there the dialog is a sheet, which a width would push past the edge.
func DialogWidth(cx *core.Scope, width core.Points) func() core.Style {
	return func() core.Style {
		if cx.Env().Window().Width < ui.CompactWidth {
			return core.Style{}
		}
		return core.Style{Width: core.Pt(width)}
	}
}
