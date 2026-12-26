package rules

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	uieditor "github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules/locales"
)

// snippetsTab is the zone's snippets, in the order they run.
type snippetsTab struct {
	*page
	snippets *core.Resource[[]Snippet]
	task     *kit.Task
}

func newSnippetsTab(p *page) *snippetsTab {
	return &snippetsTab{page: p, task: kit.NewTask(p.cx), snippets: kit.NewResource(p.cx, p.Session, p.ZoneID, p.when(tabSnippets), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Snippet, error) {
		return p.client.Snippets(ctx, p.ZoneID)
	})}
}

func (t *snippetsTab) loading() bool { return t.snippets.Loading() }

func (t *snippetsTab) refresh() { t.snippets.Refetch() }

func (t *snippetsTab) edit(s Snippet) { t.nav.Push(route{snippet: &s}) }

func (t *snippetsTab) view(cx *core.Scope) core.Node {
	return kit.Async[[]Snippet]{Resource: t.snippets, IsEmpty: func(l []Snippet) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.FileCode, Title: locales.NoSnippets(cx), TestID: "no-snippets"},
		Then: func(cx *core.Scope, get func() []Snippet) core.Node {
			index := func(s Snippet) int {
				return slices.IndexFunc(get(), func(o Snippet) bool { return o.Name == s.Name })
			}
			on := func(s Snippet) bool { return s.Rule != nil && s.Rule.Enabled }
			does := func(s Snippet) string {
				if s.Rule == nil {
					return locales.SnippetIdle(cx)
				}
				return oneLine(s.Rule.Expression)
			}
			return kit.Table[Snippet]{TestID: "snippet", Label: locales.Snippets(cx), Rows: get, Key: func(s Snippet) string { return s.Name }, OnOpen: t.edit,
				Acts: func(s Snippet) []kit.Act {
					acts := kit.Acts(t.items(cx, func() Snippet { return s }, get, index)...)
					if s.Rule != nil && !t.task.Busy() {
						acts = append(acts, kit.Switching(cx, s.Rule.Enabled, func(on bool) { t.enable(s, on) }))
					}
					return acts
				},
				Columns: []kit.Column[Snippet]{
					{Title: locales.Snippet(cx), Flex: 2, Text: func(s Snippet) string { return s.Name }, Cell: func(cx *core.Scope, row func() Snippet) core.Node {
						return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)},
							core.Text{ContentFunc: func() string {
								if row().Rule == nil {
									return ""
								}
								return strconv.Itoa(index(row()) + 1)
							}, Style: ui.TypeBody.Merge(core.Style{Color: ui.ColorFaint, MinWidth: core.Pt(14)})},
							core.Text{ContentFunc: func() string { return row().Name }, MaxLines: 1, StyleFunc: func() core.Style {
								s := ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
								if !on(row()) {
									s.Color = core.ColorTextMuted
								}
								return s
							}})
					}},
					{Title: locales.Expression(cx), Flex: 3, Mono: true, Text: does},
					{Title: locales.Modified(cx), Width: 110, Wide: true, Text: func(s Snippet) string { return kit.Ago(cx, s.Modified) }},
					{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(s Snippet) string { return kit.OnOff(cx, on(s)) }, Cell: func(cx *core.Scope, row func() Snippet) core.Node {
						return core.Show{When: func() bool { return row().Rule != nil }, Then: func(cx *core.Scope) core.Node {
							return ui.Switch{LabelFunc: func() string { return locales.EnableRule(cx, row().Name) }, Disabled: t.task.Busy, Checked: func() bool { return on(row()) }, Size: ui.SizeSmall, TestID: "snippet-enabled",
								OnChange: func(on bool) { t.enable(core.Untracked(cx, row), on) }}
						}}
					}},
					{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() Snippet) core.Node {
						open := core.NewSignal(cx, false)
						label := func() string { return locales.MoreFor(cx, row().Name) }
						return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, LabelFunc: label, TestID: "snippet-menu",
							Trigger: ui.Button{Icon: lucide.Ellipsis, LabelFunc: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall}, Placement: core.PlaceBottom, Align: core.AlignEnd,
							Children: t.items(cx, row, get, index)}
					}},
				}}
		}}
}

// items is what the menu of row does. Only those with a rule have a place to move from.
func (t *snippetsTab) items(cx *core.Scope, row func() Snippet, get func() []Snippet, index func(Snippet) int) []core.Node {
	snippet := func() Snippet { return core.Untracked(cx, row) }
	ruled := func() []Snippet {
		return slices.DeleteFunc(slices.Clone(get()), func(s Snippet) bool { return s.Rule == nil })
	}
	first := func() bool { return row().Rule == nil || index(row()) <= 0 || t.task.Busy() }
	last := func() bool { return row().Rule == nil || index(row()) >= len(ruled())-1 || t.task.Busy() }
	// to moves the snippet before the one that stands places after it, or last when there is none.
	to := func(places int) func() {
		return func() {
			before := core.Untracked(cx, func() string {
				if i, list := index(row())+places, ruled(); i < len(list) {
					return list[max(i, 0)].Name
				}
				return ""
			})
			t.move(snippet(), before)
		}
	}
	return []core.Node{
		ui.MenuItem{Text: locales.Edit(cx), Icon: lucide.Pencil, OnSelect: func() { t.edit(snippet()) }, TestID: "snippet-edit"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: locales.MoveUp(cx), Icon: lucide.ArrowUp, Disabled: first, OnSelect: to(-1), TestID: "snippet-up"},
		ui.MenuItem{Text: locales.MoveDown(cx), Icon: lucide.ArrowDown, Disabled: last, OnSelect: to(2), TestID: "snippet-down"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: func() { t.remove(snippet(), nil) }, TestID: "snippet-delete"},
	}
}

// change runs a request that changes the snippets, and loads them again however it ends.
func (t *snippetsTab) change(work func(ctx context.Context) error) {
	gone := locales.SnippetGone(t.cx)
	t.task.Run(func(ctx context.Context) error {
		defer t.cx.Post(t.snippets.Refetch)
		return explained(work(ctx), gone)
	}, nil)
}

// enable turns the rule of s on or off, and shows it at once.
func (t *snippetsTab) enable(s Snippet, on bool) {
	if core.Untracked(t.cx, t.task.Busy) {
		return
	}
	list := slices.Clone(core.Untracked(t.cx, func() []Snippet { l, _ := t.snippets.Get(); return l }))
	if i := slices.IndexFunc(list, func(o Snippet) bool { return o.Name == s.Name }); i >= 0 && list[i].Rule != nil {
		rule := *list[i].Rule
		rule.Enabled = on
		list[i].Rule = &rule
		t.snippets.Mutate(list)
	}
	t.change(func(ctx context.Context) error {
		return t.client.EditSnippetRule(ctx, t.ZoneID, s.Name, func(r *SnippetRule) error {
			if r.Expression == "" {
				return ErrGone
			}
			r.Enabled = on
			return nil
		})
	})
}

func (t *snippetsTab) move(s Snippet, before string) {
	t.change(func(ctx context.Context) error { return t.client.MoveSnippet(ctx, t.ZoneID, s.Name, before) })
}

func (t *snippetsTab) remove(s Snippet, done func()) {
	t.confirm.AskTyped(s.Name, locales.DeleteTitle(t.cx, s.Name), locales.SnippetDeleteText(t.cx), kit.DeleteLabel(t.cx), func(ctx context.Context) error {
		err := t.client.DeleteSnippet(ctx, t.ZoneID, s.Name)
		if err != nil {
			// Its rule can be gone by then.
			t.cx.Post(t.snippets.Refetch)
		}
		return err
	}, func() {
		kit.Notify(t.cx, locales.SnippetDeleted(t.cx))
		t.snippets.Refetch()
		if done != nil {
			done()
		}
	})
}

// starter is the code a new snippet starts with: it answers as if it were not there.
const starter = `export default {
	async fetch(request) {
		const response = await fetch(request);
		return response;
	},
};
`

// snippetPage is the form of a snippet: its code, and the rule that says where it runs.
type snippetPage struct {
	*snippetsTab
	cx                            *core.Scope
	old                           *Snippet
	name, description, expression *core.Signal[string]
	enabled                       *core.Signal[bool]
	// code is as it was read, or what a new snippet starts with, and edited the text of the files changed since.
	code   *core.Resource[SnippetCode]
	edited *core.Signal[map[string]string]
	saving *kit.Task
	// made is the name of the snippet a save made before its rule failed, so that the next one goes on instead of finding the name taken.
	made    *core.Signal[string]
	discard *kit.Confirm
}

func newSnippetPage(t *snippetsTab, cx *core.Scope, s *Snippet) *snippetPage {
	rule := SnippetRule{Enabled: true}
	if s.Rule != nil {
		rule = *s.Rule
	}
	return &snippetPage{snippetsTab: t, cx: cx, old: s, name: core.NewSignal(cx, s.Name), description: core.NewSignal(cx, rule.Description), expression: core.NewSignal(cx, rule.Expression), enabled: core.NewSignal(cx, rule.Enabled),
		edited: core.NewSignalFunc(cx, map[string]string{}, nil), saving: kit.NewTask(cx), made: core.NewSignal(cx, ""), discard: kit.NewConfirm(cx),
		code: core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (SnippetCode, error) {
			if s.Name == "" {
				return SnippetCode{Main: firstFile, Files: []SnippetFile{{firstFile, starter}}}, nil
			}
			return t.client.SnippetCode(ctx, t.ZoneID, s.Name)
		})}
}

// next is the code as the form has it now.
func (f *snippetPage) next() SnippetCode {
	code, _ := f.code.Get()
	code.Files = slices.Clone(code.Files)
	for i, file := range code.Files {
		if text, ok := f.edited.Get()[file.Name]; ok {
			code.Files[i].Code = text
		}
	}
	return code
}

func (f *snippetPage) rule() SnippetRule {
	old := SnippetRule{}
	if f.old.Rule != nil {
		old = *f.old.Rule
	}
	return SnippetRule{Description: typed(f.description.Get(), old.Description), Expression: typed(f.expression.Get(), old.Expression), Enabled: f.enabled.Get()}
}

func (f *snippetPage) ruleChanged() bool {
	if f.old.Rule == nil {
		return f.rule() != SnippetRule{Enabled: true}
	}
	return f.rule() != *f.old.Rule
}

func (f *snippetPage) changed() bool {
	code, _ := f.code.Get()
	return !f.next().same(code) || f.ruleChanged() || strings.TrimSpace(f.name.Get()) != f.old.Name
}

// snippetName reports whether Cloudflare takes name for a snippet.
func snippetName(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' })
}

func (f *snippetPage) valid() bool {
	_, loaded := f.code.Get()
	rule := f.rule()
	// Without an expression there is no rule to say anything else of, nor can there be one that was.
	return loaded && snippetName(strings.TrimSpace(f.name.Get())) && (rule.Expression != "" || f.old.Rule == nil && rule == SnippetRule{Enabled: true}) &&
		!slices.ContainsFunc(f.next().Files, func(file SnippetFile) bool { return strings.TrimSpace(file.Code) == "" })
}

func (f *snippetPage) save() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	type form struct {
		name      string
		was, code SnippetCode
		rule      SnippetRule
		ruled     bool
		made      string
	}
	next := core.Untracked(f.cx, func() form {
		was, _ := f.code.Get()
		return form{strings.TrimSpace(f.name.Get()), was, f.next(), f.rule(), f.ruleChanged(), f.made.Get()}
	})
	saved := *f.old
	taken, changed, gone := locales.SnippetTaken(f.cx), locales.SnippetChanged(f.cx), locales.SnippetGone(f.cx)
	f.saving.RunQuiet(func(ctx context.Context) error {
		switch {
		case f.old.Name == "" && next.made != next.name:
			if err := f.client.AddSnippet(ctx, f.ZoneID, next.name, next.code); err != nil {
				if errors.Is(err, ErrNameTaken) {
					return errors.New(taken)
				}
				return err
			}
			f.cx.Post(func() { f.made.Set(next.name) })
		case f.old.Name == "":
			if err := f.client.SaveSnippet(ctx, f.ZoneID, next.name, next.code); err != nil {
				return err
			}
		case !next.code.same(next.was):
			now, err := f.client.SnippetCode(ctx, f.ZoneID, next.name)
			if err != nil {
				return err
			}
			if !now.same(next.was) && !now.same(next.code) {
				return errors.New(changed)
			}
			if err := f.client.SaveSnippet(ctx, f.ZoneID, next.name, next.code); err != nil {
				return err
			}
		}
		if !next.ruled {
			return nil
		}
		return explained(f.client.EditSnippetRule(ctx, f.ZoneID, next.name, func(now *SnippetRule) error {
			if f.old.Rule == nil {
				// One that has a rule by now got it elsewhere, unless an earlier try of this form did it.
				if now.Expression != "" && *now != next.rule {
					return errors.New(changed)
				}
				*now = next.rule
				saved.Rule = &next.rule
				return nil
			}
			if now.Expression == "" {
				return ErrGone
			}
			if !set(&now.Description, f.old.Rule.Description, next.rule.Description) || !set(&now.Expression, f.old.Rule.Expression, next.rule.Expression) || !set(&now.Enabled, f.old.Rule.Enabled, next.rule.Enabled) {
				return errors.New(changed)
			}
			rule := *now
			saved.Rule = &rule
			return nil
		}), gone)
	}, func() {
		kit.Notify(f.page.cx, locales.SnippetSaved(f.page.cx))
		kit.Put(f.page.cx, f.snippets, saved, func(s Snippet) string { return s.Name })
		f.snippets.Refetch()
		f.close()
	})
}

// close takes this page off the stack, wherever it stands in it by then.
func (f *snippetPage) close() {
	f.nav.Remove(func(r route) bool { return r.snippet == f.old })
}

// leave goes back, and asks first when that loses what was typed. A save that failed or was given up can have done its part, so the snippets load again.
func (f *snippetPage) leave() {
	out := func() {
		if f.saving.Unsure() || f.made.GetUntracked() != "" {
			f.snippets.Refetch()
		}
		f.close()
	}
	if !core.Untracked(f.cx, f.changed) {
		out()
		return
	}
	f.discard.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, out)
}

func (f *snippetPage) screen(cx *core.Scope) base.NavPage {
	title := locales.AddSnippet(cx)
	var actions []core.Node
	fields := []core.Node{
		core.Show{When: func() bool { return f.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return kit.Explain(cx, f.saving.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "form-error"}
		}},
	}
	if f.old.Name == "" {
		name := kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: true, Placeholder: "security_headers", TestID: "snippet-name", Invalid: func() bool { n := strings.TrimSpace(f.name.Get()); return n != "" && !snippetName(n) }})
		name.Rule = locales.SnippetNameRule(cx)
		fields = append(fields, name)
	} else {
		title = f.old.Name
		actions = append(actions, ui.IconButton{Icon: lucide.Trash, Label: kit.DeleteLabel(cx), OnPress: func() { f.remove(*f.old, f.close) }, TestID: "form-delete"})
	}
	actions = append(actions, ui.Button{Text: kit.SaveLabel(cx), Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.save, TestID: "form-save"})
	fields = append(fields,
		kit.Field{Label: locales.Expression(cx), Control: core.VStack(core.Style{Gap: 6},
			expressionEditor(cx, snippetPhase, f.expression, locales.Expression(cx), `http.host eq "`+f.zone()+`"`, 2, "expression"),
			core.Show{When: func() bool { return f.old.Rule == nil && strings.TrimSpace(f.expression.Get()) == "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{Content: locales.SnippetIdleText(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "snippet-idle"}
			}})},
		core.Show{When: func() bool {
			return f.old.Rule != nil || strings.TrimSpace(f.expression.Get()) != "" || f.description.Get() != "" || !f.enabled.Get()
		}, Then: func(cx *core.Scope) core.Node {
			return core.VStack(core.Style{Gap: 20}, kit.TextField(locales.Description(cx), f.description, ui.Input{TestID: "snippet-description"}), toggle(locales.Enabled(cx), f.enabled, "form-enabled"))
		}},
		kit.Field{Label: locales.SnippetCode(cx), Control: kit.Async[SnippetCode]{Resource: f.code, Style: core.Style{Height: core.Pt(240)}, Then: f.files}})
	return kit.Page{Title: title, Body: core.Group{kit.Scroll(fields...), f.discard}, Back: f.leave, Unsaved: f.changed, Actions: actions, TestID: "snippet-page"}.Screen(cx)
}

// zone is the zone's name, or an example of one.
func (p *page) zone() string {
	if p.ZoneName == "" {
		return "example.com"
	}
	return p.ZoneName
}

// files is the editor of the code, a file at a time.
func (f *snippetPage) files(cx *core.Scope, get func() SnippetCode) core.Node {
	code := core.Untracked(cx, get)
	chosen := core.NewSignal(cx, code.Main)
	options := make([]ui.Option[string], len(code.Files))
	for i, file := range code.Files {
		options[i] = ui.Option[string]{Value: file.Name, Label: file.Name}
	}
	return core.VStack(core.Style{Gap: 8},
		core.Show{When: func() bool { return len(options) > 1 }, Then: func(cx *core.Scope) core.Node {
			return ui.Select[string]{Options: options, Value: chosen.Get, OnChange: chosen.Set, Label: locales.SnippetFile(cx), Style: core.Style{Width: core.Pt(280)}, TestID: "snippet-file"}
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			name := chosen.Get()
			text := func() string {
				for _, file := range f.next().Files {
					if file.Name == name {
						return file.Code
					}
				}
				return ""
			}
			return core.View{Style: core.Style{BorderWidth: 1, BorderColor: ui.ColorFieldBorder, Background: ui.ColorField, CornerRadius: ui.RadiusControl, Padding: core.Symmetric(4, 4), Overflow: core.Hidden, FocusWithin: &core.Style{BorderColor: core.ColorAccent}},
				Children: []core.Node{uieditor.Editor{Value: text, Language: "javascript", Label: name, MinRows: 12, MaxRows: 32, ScrollBeyondLastLine: -1, TestID: "snippet-code", OnChange: func(text string) {
					edited := maps.Clone(f.edited.GetUntracked())
					edited[name] = text
					f.edited.Set(edited)
				}}}}
		}))
}
