package kit

import (
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// Search is a filter field over a table, kept in query.
func Search(cx *core.Scope, query *core.Signal[string], placeholder string) core.Node {
	if placeholder == "" {
		placeholder = locales.Search(cx)
	}
	return ui.Input{Value: query.Get, OnChange: query.Set, Placeholder: placeholder, Label: placeholder, Role: core.RoleSearchField, ReturnKeyType: core.ReturnKeySearch,
		NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "search", StyleFunc: func() core.Style {
			s := core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
			if cx.Env().Window().Width >= CompactWidth {
				s.MaxWidth = core.Pt(320)
			}
			return s
		}}
}

// Bar is the row of a page's filters, between its title and its table.
func Bar(children ...core.Node) core.Node {
	return core.HStack(core.Style{Gap: 8, Padding: core.Edges{Top: 10, Right: Gutter, Bottom: 8, Left: Gutter}}, children...)
}

// Matches reports whether any of fields holds query, whatever its case; an empty query matches all.
func Matches(query string, fields ...string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), query) {
			return true
		}
	}
	return false
}

// CopyButton copies what text returns now, and says so.
func CopyButton(cx *core.Scope, text func() string) core.Node {
	return ui.IconButton{Icon: copyIcon, Label: locales.Copy(cx), OnPress: func() {
		cx.SetClipboard(core.Untracked(cx, text))
		Notify(cx, locales.Copied(cx))
	}}
}

// Value is a FormSection's row of something to read and copy, such as an ID.
func Value(cx *core.Scope, title string, text func() string) core.Node {
	return ui.FormRow{Title: title, Value: text, Control: CopyButton(cx, text)}
}

// DeleteLabel, SaveLabel and CancelLabel are the words of actions the views draw themselves.
func DeleteLabel(cx *core.Scope) string { return locales.Delete(cx) }

func SaveLabel(cx *core.Scope) string { return locales.Save(cx) }

func CancelLabel(cx *core.Scope) string { return locales.Cancel(cx) }

// More is a page's menu of the actions too rare for a button, open while open holds.
func More(open *core.Signal[bool], label string, items ...core.Node) core.Node {
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: label, TestID: "more",
		Trigger: ui.Button{Icon: moreIcon, Label: label, Variant: ui.ButtonGhost}, Placement: core.PlaceBottom, Align: core.AlignEnd, Children: items}
}
