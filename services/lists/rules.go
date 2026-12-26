package lists

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/lists/locales"
)

// called is what a rule goes by: its description, or the list or the ID of one without.
func (r Rule) called() string {
	switch {
	case r.Description != "":
		return r.Description
	case r.List != "":
		return r.List
	}
	return r.ID
}

// rulesView is the bulk redirect rules in the order they run.
func (p *page) rulesView(cx *core.Scope) core.Node {
	return kit.Async[Ruleset]{Resource: p.rules, IsEmpty: func(s Ruleset) bool { return len(s.Rules) == 0 },
		Empty: kit.Blank{Icon: lucide.CornerUpRight, Title: locales.NoRules(cx), TestID: "no-rules"},
		Then: func(cx *core.Scope, get func() Ruleset) core.Node {
			return kit.Table[Rule]{TestID: "rule", Label: locales.BulkRedirects(cx), Rows: func() []Rule { return get().Rules }, Key: func(r Rule) string { return r.ID }, OnOpen: p.rule.edit,
				Acts: func(r Rule) []kit.Act {
					if p.switches.Busy() {
						return nil
					}
					return []kit.Act{kit.Switching(cx, r.Enabled, func(on bool) { p.enable(r, on) })}
				},
				Columns: []kit.Column[Rule]{
					{Title: locales.Rule(cx), Flex: 2, Text: Rule.called},
					{Title: locales.List(cx), Flex: 2, Text: func(r Rule) string {
						if r.List == "" {
							return locales.NoList(cx)
						}
						return r.List
					}},
					{Title: locales.Expression(cx), Flex: 3, Mono: true, Wide: true, Text: func(r Rule) string { return strings.Join(strings.Fields(r.Expression), " ") }},
					{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(r Rule) string { return kit.OnOff(cx, r.Enabled) }, Cell: func(cx *core.Scope, row func() Rule) core.Node {
						return ui.Switch{LabelFunc: func() string { return locales.EnableRule(cx, row().called()) }, Disabled: p.switches.Busy, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, TestID: "rule-enabled",
							OnChange: func(on bool) { p.enable(core.Untracked(cx, row), on) }}
					}},
				}}
		}}
}

// current is the rules as they show.
func (p *page) current() Ruleset {
	return core.Untracked(p.cx, func() Ruleset { s, _ := p.rules.Get(); return s })
}

// change runs a request that answers with the rules as they then are, and shows them. When it fails they load again, since what shows may be what was asked for.
func (p *page) change(work func(ctx context.Context) (Ruleset, error)) {
	var set Ruleset
	gone := locales.RuleGone(p.cx)
	p.switches.Run(func(ctx context.Context) (err error) {
		if set, err = work(ctx); err != nil {
			p.cx.Post(p.rules.Refetch)
		}
		if errors.Is(err, ErrGone) {
			return errors.New(gone)
		}
		return err
	}, func() { p.settle(set) })
}

// settle shows the rules a change answered with. The lists count the rules that name them.
func (p *page) settle(set Ruleset) {
	kit.Settle(p.cx, p.rules, set)
	p.lists.Refetch()
}

// enable turns r on or off, and shows it at once.
func (p *page) enable(r Rule, on bool) {
	if core.Untracked(p.cx, p.switches.Busy) {
		return
	}
	set := p.current()
	set.Rules = slices.Clone(set.Rules)
	if i := slices.IndexFunc(set.Rules, func(o Rule) bool { return o.ID == r.ID }); i >= 0 {
		set.Rules[i].Enabled = on
		p.rules.Mutate(set)
	}
	p.change(func(ctx context.Context) (Ruleset, error) {
		return p.client.EditRule(ctx, p.AccountID, r.ID, func(r *Rule) error { r.Enabled = on; return nil })
	})
}

// ruleForm is the dialog of a bulk redirect rule.
type ruleForm struct {
	*page
	open                   *core.Signal[bool]
	editing                *core.Signal[Rule]
	name, list, expression *core.Signal[string]
}

func newRuleForm(p *page) *ruleForm {
	return &ruleForm{page: p, open: core.NewSignal(p.cx, false), editing: core.NewSignalFunc(p.cx, Rule{}, nil), name: core.NewSignal(p.cx, ""), list: core.NewSignal(p.cx, ""), expression: core.NewSignal(p.cx, "")}
}

// redirects are the names of the lists a rule can turn on.
func (f *ruleForm) redirects() []string {
	all, _ := f.lists.Get()
	var names []string
	for _, l := range all {
		if l.Kind == Redirects {
			names = append(names, l.Name)
		}
	}
	return names
}

// add opens the dialog on a new rule, of the first list that has none.
func (f *ruleForm) add() {
	names := core.Untracked(f.cx, f.redirects)
	if len(names) == 0 {
		// Lists that failed to load are not an account without any.
		kit.Fail(f.cx, cmp.Or(core.Untracked(f.cx, f.lists.Err), errors.New(locales.NoRedirectLists(f.cx))))
		return
	}
	set := f.current()
	i := max(0, slices.IndexFunc(names, func(name string) bool {
		return !slices.ContainsFunc(set.Rules, func(r Rule) bool { return r.List == name })
	}))
	r := RuleFor(names[i])
	r.Description = ""
	f.edit(r)
}

func (f *ruleForm) edit(r Rule) {
	f.editing.Set(r)
	f.name.Set(r.Description)
	f.list.Set(r.List)
	f.expression.Set(r.Expression)
	f.open.Set(true)
}

// choose has the expression follow the rule's list, whatever else it asks for.
func (f *ruleForm) choose(name string) {
	f.expression.Set(renamed(f.expression.GetUntracked(), f.list.GetUntracked(), name))
	f.list.Set(name)
}

// renamed is expression with $next in the place of $old.
func renamed(expression, old, next string) string {
	var b strings.Builder
	for {
		before, after, found := strings.Cut(expression, "$"+old)
		b.WriteString(before)
		if !found {
			return b.String()
		}
		// $old_shop does not name the list "old".
		if after != "" && ValidName(after[:1]) {
			b.WriteString("$" + old)
		} else {
			b.WriteString("$" + next)
		}
		expression = after
	}
}

// finds reports whether expression looks for the request's URL on the list called name, as Cloudflare asks of a rule.
func finds(expression, name string) bool {
	return strings.Contains(expression, FullURI) && renamed(expression, name, "") != expression
}

func (f *ruleForm) dialog(*core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.editing.Get()
		danger := ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "rule-delete", OnPress: func() {
			f.open.Set(false)
			f.remove(old)
		}}
		if old.List == "" {
			return kit.Info{Open: f.open, Title: old.called(), Text: locales.NoList(cx), Danger: danger, TestID: "rule-info",
				Children: []core.Node{kit.Field{Label: locales.Expression(cx), Control: core.Text{Content: old.Expression, Selectable: core.SelectableOn, Style: ui.TypeCode}}}}
		}
		title := locales.AddRule(cx)
		var remove core.Node
		if old.ID != "" {
			title, remove = locales.EditRule(cx), danger
		}
		options := core.NewMemoFunc(cx, func() []ui.Option[string] {
			names := f.redirects()
			if !slices.Contains(names, old.List) {
				names = append(names, old.List)
			}
			list := make([]ui.Option[string], len(names))
			for i, name := range names {
				list[i] = ui.Option[string]{Value: name, Label: name}
			}
			return list
		}, nil)
		lost := func() bool { return !finds(f.expression.Get(), f.list.Get()) }
		var after Ruleset
		return kit.Form{Open: f.open, Title: title, TestID: "rule-form", Reload: f.rules.Refetch, Danger: remove,
			Valid: func() bool { return !lost() },
			Fields: []core.Node{
				kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: old.ID == "", PlaceholderFunc: f.list.Get, TestID: "rule-name"}),
				kit.Field{Label: locales.List(cx), Control: ui.Select[string]{OptionsFunc: options.Get, Value: f.list.Get, OnChange: f.choose, Label: locales.List(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "rule-list"}},
				core.VStack(core.Style{Gap: 6},
					kit.TextField(locales.Expression(cx), f.expression, ui.Input{Multiline: true, Invalid: lost, Style: core.Style{FontFamily: ui.Mono, FontSize: 12, MinHeight: core.Pt(64), MaxHeight: core.Pt(160)}, TestID: "rule-expression"}),
					core.Show{When: lost, Then: func(cx *core.Scope) core.Node {
						return core.Text{ContentFunc: func() string { return locales.ExpressionRule(cx, RuleFor(f.list.Get()).Expression) }, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: "expression-problem"}
					}}),
			},
			Submit: func() func(ctx context.Context) error {
				next := old
				next.Description, next.List = strings.TrimSpace(f.name.GetUntracked()), f.list.GetUntracked()
				// Cloudflare may have kept a line break at the end, which is no change.
				if text := strings.TrimSpace(f.expression.GetUntracked()); text != strings.TrimSpace(old.Expression) {
					next.Expression, next.Key = text, keyOf(text)
				}
				changed, gone := locales.Changed(f.cx), locales.RuleGone(f.cx)
				return func(ctx context.Context) (err error) {
					if old.ID == "" {
						after, err = f.client.AddRule(ctx, f.AccountID, next)
						return err
					}
					after, err = f.client.EditRule(ctx, f.AccountID, old.ID, func(now *Rule) error {
						if !set(&now.Description, old.Description, next.Description) || !set(&now.List, old.List, next.List) || !set(&now.Expression, old.Expression, next.Expression) || !set(&now.Key, old.Key, next.Key) {
							return errors.New(changed)
						}
						return nil
					})
					if errors.Is(err, ErrGone) {
						return errors.New(gone)
					}
					return err
				}
			},
			Done: func() {
				kit.Notify(f.cx, locales.Saved(f.cx))
				f.settle(after)
			}}
	})
}

func (f *ruleForm) remove(r Rule) {
	set := f.current()
	var left Ruleset
	f.confirm.Ask(locales.DeleteRuleTitle(f.cx, r.called()), locales.DeleteRuleText(f.cx), kit.DeleteLabel(f.cx), func(ctx context.Context) (err error) {
		left, err = f.client.DeleteRule(ctx, f.AccountID, set.ID, r.ID)
		return err
	}, func() {
		f.settle(left)
		kit.Notify(f.cx, locales.Deleted(f.cx))
	})
}

// strip turns the redirects of the list called name on for visitors: by its rule when it has one, by a new one when it has none. With several rules it says how many are on.
func (p *page) strip(cx *core.Scope, name string) core.Node {
	mine := core.NewMemoFunc(cx, func() []Rule {
		set, _ := p.rules.Get()
		return slices.DeleteFunc(slices.Clone(set.Rules), func(r Rule) bool { return r.List != name })
	}, nil)
	muted := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
	// asks is what the list's one rule asks for besides the list, empty for the plain rule.
	asks := func() string {
		if rules := mine.Get(); len(rules) == 1 && rules[0].Expression != RuleFor(name).Expression {
			return strings.Join(strings.Fields(rules[0].Expression), " ")
		}
		return ""
	}
	return core.Group{kit.Trouble(cx, p.rules.Err, p.rules.Refetch),
		core.HStack(core.Style{Gap: 12, MinHeight: core.Pt(44), Padding: core.Symmetric(6, kit.Gutter), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine},
			core.VStack(core.Style{Gap: 2, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				core.Text{Content: locales.RedirectVisitors(cx), Style: ui.TypeLabel},
				core.Show{When: func() bool { return asks() != "" }, Then: func(*core.Scope) core.Node {
					return core.Text{ContentFunc: asks, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "rule-asks"}
				}},
				core.Show{When: func() bool { return len(mine.Get()) > 1 }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Style: muted, TestID: "rules-on", ContentFunc: func() string {
						on := 0
						for _, r := range mine.Get() {
							if r.Enabled {
								on++
							}
						}
						return locales.RulesOn(cx, kit.Count(cx, float64(on)), kit.Count(cx, float64(len(mine.Get()))))
					}}
				}}),
			core.Show{When: func() bool { return len(mine.Get()) > 1 }, Then: func(cx *core.Scope) core.Node {
				return ui.Button{Text: locales.ShowRules(cx), Variant: ui.ButtonSecondary, TestID: "show-rules", OnPress: func() {
					p.show(tabRules)
					p.nav.PopToRoot()
				}}
			}, Else: func(cx *core.Scope) core.Node {
				known := func() bool { _, ok := p.rules.Get(); return ok }
				return ui.Switch{Label: locales.RedirectVisitors(cx), TestID: "redirecting", Disabled: func() bool { return !known() || p.switches.Busy() },
					Checked: func() bool { rules := mine.Get(); return len(rules) == 1 && rules[0].Enabled },
					OnChange: func(on bool) {
						if rules := core.Untracked(cx, mine.Get); len(rules) == 1 {
							p.enable(rules[0], on)
						} else if on {
							p.change(func(ctx context.Context) (Ruleset, error) { return p.client.AddRule(ctx, p.AccountID, RuleFor(name)) })
						}
					}}
			}})}
}
