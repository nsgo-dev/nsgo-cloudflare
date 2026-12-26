package kit

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// Search is a filter field over a table, kept in query.
func Search(cx *core.Scope, query *core.Signal[string], placeholder string) core.Node {
	if placeholder == "" {
		placeholder = locales.Search(cx)
	}
	field := new(core.Ref)
	in := ui.Input{Ref: field, Value: query.Get, OnChange: query.Set, Placeholder: placeholder, Label: placeholder, Role: core.RoleSearchField, ReturnKeyType: core.ReturnKeySearch,
		NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "search", StyleFunc: func() core.Style {
			s := core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}
			if cx.Env().Window().Width >= CompactWidth {
				s.MaxWidth = core.Pt(320)
			}
			return s
		}}
	return offered{Node: in, command: CommandFind, title: func() string { return placeholder }, run: func() {
		field.Focus()
		field.SelectAll()
	}}
}

// Bar is the row of a page's filters, between its title and its table.
func Bar(children ...core.Node) core.Node {
	return core.HStack(core.Style{Gap: 8, Padding: core.Edges{Top: 10, Right: Gutter, Bottom: 8, Left: Gutter}}, children...)
}

// TabBar is a Bar of a page's tabs, with what filters the page while when holds. A window too narrow for both puts the filter under the tabs.
func TabBar(tabs core.Node, when func() bool, filter func(cx *core.Scope) core.Node) core.Node {
	return core.HStack(core.Style{Gap: 8, RowGap: 8, Wrap: core.Wrap, Padding: core.Edges{Top: 10, Right: Gutter, Bottom: 8, Left: Gutter}}, tabs,
		core.Show{When: when, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(160)}, filter(cx))
		}})
}

// Matches reports whether any of fields holds query, whatever its case; an empty query matches all.
func Matches(query string, fields ...string) bool {
	query = strings.ToLower(strings.TrimSpace(input.Narrow(query)))
	if query == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(input.Narrow(f)), query) {
			return true
		}
	}
	return false
}

// CopyButton copies what text returns now, and says so. name is what it copies, to tell it from the others of its page.
func CopyButton(cx *core.Scope, name string, text func() string) core.Node {
	return CopyCell(cx, func() string { return name }, text)
}

// CopyCell is a CopyButton in a table's row, which follows its cell to other items.
func CopyCell(cx *core.Scope, name, text func() string) core.Node {
	return ui.IconButton{Icon: copyIcon, LabelFunc: func() string { return locales.Copy(cx, name()) }, OnPress: func() { copyText(cx, core.Untracked(cx, text)) }}
}

func copyText(cx *core.Scope, text string) {
	cx.SetClipboard(text)
	Notify(cx, locales.Copied(cx))
}

// Value is a FormSection's row of something to read and copy, such as an ID.
func Value(cx *core.Scope, title string, text func() string) core.Node {
	return ui.FormRow{Title: title, Value: text, Control: CopyButton(cx, title, text)}
}

// Aside is a FormRow's Control that says a word or a number, such as a share: beside a long Detail the row's own Value is cut to nothing.
func Aside(text func() string) core.Node {
	return core.Text{ContentFunc: text, MaxLines: 1, Style: core.Style{FontSize: 13, Color: core.ColorTextMuted}}
}

// DeleteLabel, SaveLabel and CancelLabel are the words of actions the views draw themselves.
func DeleteLabel(cx *core.Scope) string { return locales.Delete(cx) }

func SaveLabel(cx *core.Scope) string { return locales.Save(cx) }

func CancelLabel(cx *core.Scope) string { return locales.Cancel(cx) }

// More is a page's menu of the actions too rare for a button, open while open holds.
func More(open *core.Signal[bool], label string, items ...core.Node) ui.Menu {
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: label, TestID: "more",
		Trigger: ui.Button{Icon: moreIcon, Label: label, Variant: ui.ButtonGhost}, Placement: core.PlaceBottom, Align: core.AlignEnd, Children: items}
}

// Choice is an action of a MoreWhile menu, there while When holds.
type Choice struct {
	When func() bool
	Item core.Node
}

// MoreWhile is More for something whose actions change with its state. The menu shows while any of them applies, and stays in place when one comes or goes while it is open: built anew, it would lose a press on it and the item the keys are on.
func MoreWhile(label string, choices ...Choice) core.Node {
	items := make([]core.Node, len(choices))
	for i, c := range choices {
		items[i] = core.Show{When: c.When, Then: func(*core.Scope) core.Node { return c.Item }}
	}
	return core.Show{When: func() bool { return slices.ContainsFunc(choices, func(c Choice) bool { return c.When() }) },
		Then: func(cx *core.Scope) core.Node { return More(core.NewSignal(cx, false), label, items...) }}
}

// Row is a row that opens something, called by all it shows, with more for what its Control says: ui.FormRow is called by its title alone.
func Row(r ui.FormRow, more ...func() string) ui.FormRow {
	r.LabelFunc = func() string {
		var said []string
		add := func(text string, now func() string) {
			if now != nil {
				text = now()
			}
			if text != "" {
				said = append(said, text)
			}
		}
		add(r.Title, r.TitleFunc)
		add(r.Detail, r.DetailFunc)
		add("", r.Value)
		for _, now := range more {
			add("", now)
		}
		return strings.Join(said, ", ")
	}
	return r
}
