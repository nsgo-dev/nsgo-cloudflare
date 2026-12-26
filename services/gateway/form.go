package gateway

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway/locales"
)

// form is a page that edits something: its title, a button that saves, and what leaving asks.
type form struct {
	*page
	cx    *core.Scope
	key   int
	title string
	// changed and valid read the fields.
	changed, valid func() bool
	// save reads the fields and returns the request to make, and what to do once it succeeded and the page is gone.
	save func() (work func(ctx context.Context) error, done func())
	// remove, when set, asks to delete what the form edits.
	remove func()
	// reload loads the list of what the form edits.
	reload func()
	saving *kit.Task
	// confirm is the form's own: a save that ends takes the form off, and what it asks with it.
	confirm *kit.Confirm
	testID  string
}

func newForm(p *page, cx *core.Scope, key int, title, testID string, reload func()) form {
	return form{page: p, cx: cx, key: key, title: title, testID: testID, reload: reload, saving: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
}

func (f *form) leave() {
	out := func() {
		unsure := f.saving.Unsure()
		f.drop(f.key)
		if unsure {
			// Cloudflare may have saved it all the same.
			f.reload()
		}
	}
	if !core.Untracked(f.cx, f.changed) {
		out()
		return
	}
	f.confirm.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, out)
}

func (f *form) submit() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	work, done := f.save()
	f.saving.RunQuiet(work, func() {
		kit.Notify(f.page.cx, locales.Saved(f.page.cx))
		f.drop(f.key)
		done()
	})
}

func (f *form) screen(cx *core.Scope, fields ...core.Node) base.NavPage {
	var actions []core.Node
	if f.remove != nil {
		actions = append(actions, ui.IconButton{Icon: lucide.Trash, Label: kit.DeleteLabel(cx), OnPress: f.remove, TestID: "form-delete"})
	}
	actions = append(actions, ui.Button{Text: kit.SaveLabel(cx), Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.submit, TestID: "form-save"})
	fields = append([]core.Node{core.Show{When: func() bool { return f.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
		return core.Text{ContentFunc: func() string { return kit.Explain(cx, f.saving.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "form-error"}
	}}}, fields...)
	return kit.Page{Title: f.title, Body: core.Group{kit.Scroll(fields...), f.confirm}, Back: f.leave, Unsaved: f.changed, Actions: actions, TestID: f.testID}.Screen(cx)
}

// typed is text without the spaces around it, or was when nobody touched it.
func typed(text, was string) string {
	if text == was {
		return was
	}
	return strings.TrimSpace(text)
}

// set puts into now what a form changed from old to next, and reports false when it was changed elsewhere too.
func set[T comparable](now *T, old, next T) bool {
	if next == old || next == *now {
		return true
	}
	if *now != old {
		return false
	}
	*now = next
	return true
}

// sameSet reports whether a and b hold the same, in whatever order.
func sameSet(a, b []string) bool {
	sorted := func(list []string) []string { return slices.Compact(slices.Sorted(slices.Values(list))) }
	return slices.Equal(sorted(a), sorted(b))
}

// toggle is a switch with its words before it.
func toggle(on *core.Signal[bool], text, testID string) core.Node {
	return core.HStack(core.Style{Gap: 12}, ui.Switch{Label: text, Checked: on.Get, OnChange: on.Set, TestID: testID}, core.Text{Content: text, Style: ui.TypeBody})
}

// selectStyle is the width of a choice on a page.
var selectStyle = core.Style{Width: core.Pct(100), MaxWidth: core.Pt(280)}

// cleaned is tags with clean applied to those that were not there before, each once.
func cleaned(tags, before []string, clean func(string) string) []string {
	var list []string
	for _, t := range tags {
		if !slices.Contains(before, t) {
			t = clean(t)
		}
		if t != "" && !slices.Contains(list, t) {
			list = append(list, t)
		}
	}
	return list
}
