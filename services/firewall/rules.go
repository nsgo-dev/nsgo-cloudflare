package firewall

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// ruleList is the tab of a zone's rules of one phase: the custom rules, or the rate limiting ones.
type ruleList struct {
	*page
	phase string
	rules *core.Resource[Ruleset]
}

func newRuleList(p *page, phase string, source func() (struct{}, bool)) *ruleList {
	return &ruleList{page: p, phase: phase, rules: kit.NewResource(p.cx, p.Session, p.ZoneID+"/"+phase, source, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Ruleset, error) {
		return p.client.entry(ctx, p.ZoneID, phase)
	})}
}

func (p *page) addButton(cx *core.Scope, press func(), disabled func() bool) core.Node {
	return kit.New(ui.Button{Text: locales.AddRule(cx), Icon: lucide.Plus, OnPress: press, Disabled: disabled, TestID: "add"})
}

func ruleName(cx *core.Scope, r Rule) string {
	if r.Description == "" {
		return locales.Unnamed(cx)
	}
	return r.Description
}

// called is what a rule goes by in a sentence: its name, or without one the place the table numbers it with.
func (l *ruleList) called(cx *core.Scope, r Rule) string {
	set, _ := l.rules.Get()
	if i := slices.IndexFunc(set.Rules, func(o Rule) bool { return o.ID == r.ID }); r.Description == "" && i >= 0 {
		return locales.Numbered(cx, strconv.Itoa(i+1))
	}
	return ruleName(cx, r)
}

// view is the rules in the order they run.
func (l *ruleList) view(cx *core.Scope) core.Node {
	empty, testID, label := kit.Blank{Icon: lucide.Shield, Title: locales.NoRules(cx), TestID: "no-rules"}, "rule", locales.CustomRules(cx)
	if l.phase == RateLimiting {
		empty, testID, label = kit.Blank{Icon: lucide.Gauge, Title: locales.NoLimits(cx), TestID: "no-limits"}, "limit", locales.RateLimits(cx)
	}
	return kit.Async[Ruleset]{Resource: l.rules, IsEmpty: func(s Ruleset) bool { return len(s.Rules) == 0 }, Empty: empty,
		Then: func(cx *core.Scope, get func() Ruleset) core.Node {
			index := func(r Rule) int { return slices.IndexFunc(get().Rules, func(o Rule) bool { return o.ID == r.ID }) }
			table := kit.Table[Rule]{TestID: testID, Label: label, Rows: func() []Rule { return get().Rules }, Key: func(r Rule) string { return r.ID },
				OnOpen: func(r Rule) { l.nav.Push(route{phase: l.phase, rule: r}) }, Name: func(r Rule) string { return l.called(cx, r) },
				Acts: func(r Rule) []kit.Act {
					acts := kit.Acts(l.ruleItems(cx, func() Rule { return r }, get, index)...)
					if !l.task.Busy() {
						acts = append(acts, kit.Switching(cx, r.Enabled, func(on bool) { l.enable(r, on) }))
					}
					return acts
				},
				Columns: []kit.Column[Rule]{
					{Title: locales.Rule(cx), Flex: 2, Text: func(r Rule) string { return ruleName(cx, r) }, Cell: func(cx *core.Scope, row func() Rule) core.Node {
						return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)},
							core.Text{ContentFunc: func() string { return strconv.Itoa(index(row()) + 1) }, Style: ui.TypeBody.Merge(core.Style{Color: ui.ColorFaint, MinWidth: core.Pt(14)})},
							core.Text{ContentFunc: func() string { return ruleName(cx, row()) }, MaxLines: 1, StyleFunc: func() core.Style {
								s := ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})
								if r := row(); !r.Enabled || r.Description == "" {
									s.Color = core.ColorTextMuted
								}
								return s
							}})
					}},
					{Title: locales.Action(cx), Width: 158, Text: func(r Rule) string { return actionText(cx, r.Action) }, Cell: func(cx *core.Scope, row func() Rule) core.Node {
						return actionBadge(cx, func() string { return row().Action })
					}},
					{Title: locales.Expression(cx), Flex: 3, Mono: true, Wide: l.phase == RateLimiting, Text: func(r Rule) string { return oneLine(r.Expression) }},
					{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(r Rule) string { return kit.OnOff(cx, r.Enabled) }, Cell: func(cx *core.Scope, row func() Rule) core.Node {
						return ui.Switch{LabelFunc: func() string { return locales.EnableRule(cx, l.called(cx, row())) }, Disabled: l.task.Busy, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, TestID: "rule-enabled",
							OnChange: func(on bool) { l.enable(core.Untracked(cx, row), on) }}
					}},
					{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() Rule) core.Node { return l.ruleMenu(cx, row, get, index) }},
				}}
			if l.phase == RateLimiting {
				table.Columns = slices.Insert(table.Columns, 1, kit.Column[Rule]{Title: locales.Limit(cx), Flex: 2, Text: func(r Rule) string { return limitText(cx, r) }})
			}
			return table
		}}
}

// ruleItems is what the menu of row does.
func (l *ruleList) ruleItems(cx *core.Scope, row func() Rule, get func() Ruleset, index func(Rule) int) []core.Node {
	rule := func() Rule { return core.Untracked(cx, row) }
	// Changes go one at a time, since each answers with all the rules.
	first := func() bool { return index(row()) <= 0 || l.task.Busy() }
	last := func() bool { return index(row()) >= len(get().Rules)-1 || l.task.Busy() }
	// to moves the rule before the one that stands places after it, or last when there is none.
	to := func(places int) func() {
		return func() {
			before := core.Untracked(cx, func() string {
				rules := get().Rules
				if i := index(row()) + places; i < len(rules) {
					return rules[max(i, 0)].ID
				}
				return ""
			})
			l.move(rule(), before)
		}
	}
	const end = 1 << 20
	return []core.Node{
		ui.MenuItem{Text: locales.Edit(cx), Icon: lucide.Pencil, OnSelect: func() { l.nav.Push(route{phase: l.phase, rule: rule()}) }, TestID: "rule-edit"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: locales.MoveTop(cx), Icon: lucide.ArrowUpToLine, Disabled: first, OnSelect: to(-end), TestID: "rule-top"},
		ui.MenuItem{Text: locales.MoveUp(cx), Icon: lucide.ArrowUp, Disabled: first, OnSelect: to(-1), TestID: "rule-up"},
		ui.MenuItem{Text: locales.MoveDown(cx), Icon: lucide.ArrowDown, Disabled: last, OnSelect: to(2), TestID: "rule-down"},
		ui.MenuItem{Text: locales.MoveBottom(cx), Icon: lucide.ArrowDownToLine, Disabled: last, OnSelect: to(end), TestID: "rule-bottom"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: func() { l.remove(l.confirm, rule(), nil) }, TestID: "rule-delete"},
	}
}

func (l *ruleList) ruleMenu(cx *core.Scope, row func() Rule, get func() Ruleset, index func(Rule) int) core.Node {
	open := core.NewSignal(cx, false)
	label := func() string { return locales.MoreFor(cx, l.called(cx, row())) }
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, LabelFunc: label, TestID: "rule-menu",
		Trigger: ui.Button{Icon: lucide.Ellipsis, LabelFunc: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall}, Placement: core.PlaceBottom, Align: core.AlignEnd,
		Children: l.ruleItems(cx, row, get, index)}
}

// current is the rules as they show.
func (l *ruleList) current() Ruleset {
	return core.Untracked(l.cx, func() Ruleset { s, _ := l.rules.Get(); return s })
}

// change runs a request that answers with all the rules as they then are, and shows them; when it fails, the rules load again, since what shows may be what was asked for.
func (l *ruleList) change(work func(ctx context.Context) (Ruleset, error), done func()) {
	var set Ruleset
	l.task.Run(func(ctx context.Context) (err error) {
		if set, err = work(ctx); err != nil {
			l.cx.Post(l.rules.Refetch)
		}
		return err
	}, func() {
		kit.Settle(l.cx, l.rules, set)
		if done != nil {
			done()
		}
	})
}

// enable turns r on or off, and shows it at once.
func (l *ruleList) enable(r Rule, on bool) {
	if core.Untracked(l.cx, l.task.Busy) {
		return
	}
	set := l.current()
	set.Rules = slices.Clone(set.Rules)
	if i := slices.IndexFunc(set.Rules, func(o Rule) bool { return o.ID == r.ID }); i >= 0 {
		set.Rules[i].Enabled = on
		l.rules.Mutate(set)
	}
	l.change(func(ctx context.Context) (Ruleset, error) {
		return l.client.edit(ctx, l.ZoneID, l.phase, r.ID, func(r *Rule) error { r.Enabled = on; return nil })
	}, nil)
}

func (l *ruleList) move(r Rule, before string) {
	set := l.current()
	l.change(func(ctx context.Context) (Ruleset, error) {
		return l.client.MoveRule(ctx, l.ZoneID, set.ID, r.ID, before)
	}, nil)
}

// remove asks through confirm, which is the form's when it asks: a question must not outlive its page.
func (l *ruleList) remove(confirm *kit.Confirm, r Rule, done func()) {
	set := l.current()
	var left Ruleset
	name := core.Untracked(l.cx, func() string { return l.called(l.cx, r) })
	confirm.Ask(locales.DeleteTitle(l.cx, name), locales.DeleteText(l.cx), kit.DeleteLabel(l.cx), func(ctx context.Context) (err error) {
		left, err = l.client.remove(ctx, l.ZoneID, l.phase, set.ID, r.ID)
		return err
	}, func() {
		kit.Settle(l.cx, l.rules, left)
		kit.Notify(l.cx, locales.Deleted(l.cx))
		if done != nil {
			done()
		}
	})
}

// skips are what the form offers to leave out, by the names Cloudflare has for them.
var skips = []struct {
	name  string
	phase bool
	label func(cx *core.Scope) string
}{
	{RateLimiting, true, locales.SkipRateLimits}, {ManagedRules, true, locales.SkipManaged}, {SuperBots, true, locales.SkipBots},
	{"zoneLockdown", false, locales.ZoneLockdown}, {"uaBlock", false, locales.UaBlock}, {"bic", false, locales.Bic}, {"hot", false, locales.Hot},
	{"securityLevel", false, locales.SecurityLevel}, {"rateLimit", false, locales.RateLimit}, {"waf", false, locales.Waf},
}

// rulePage is the form of a rule of a list.
type rulePage struct {
	*ruleList
	cx                       *core.Scope
	old                      Rule
	name, expression, action *core.Signal[string]
	enabled                  *core.Signal[bool]
	skip                     *core.Signal[Skip]
	// limit is what a rate limiting rule has besides, nil for a custom one.
	limit  *limitPart
	saving *kit.Task
	// confirm is the form's own: a save that ends takes the form off, and what it asks with it.
	confirm *kit.Confirm
}

func newRulePage(l *ruleList, cx *core.Scope, r Rule) *rulePage {
	f := &rulePage{ruleList: l, cx: cx, old: r, name: core.NewSignal(cx, r.Description), expression: core.NewSignal(cx, r.Expression), action: core.NewSignal(cx, r.Action), enabled: core.NewSignal(cx, r.Enabled),
		skip: core.NewSignalFunc(cx, r.Skip, nil), saving: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	if r.Limit != nil {
		f.limit = newLimitPart(f, cx)
	}
	return f
}

// typed is text without the spaces around it, or was when nobody touched it: another tool's line break at its end is no change.
func typed(text, was string) string {
	if text == was {
		return was
	}
	return strings.TrimSpace(text)
}

// apply sets the parts of r the form has.
func (f *rulePage) apply(r *Rule) {
	r.Description, r.Expression, r.Action, r.Enabled, r.Skip = typed(f.name.Get(), f.old.Description), typed(f.expression.Get(), f.old.Expression), f.action.Get(), f.enabled.Get(), f.skip.Get()
	if f.limit != nil {
		limit := f.limit.value()
		r.Limit = &limit
	}
}

func (f *rulePage) changed() bool {
	r := f.old
	f.apply(&r)
	o := f.old
	return r.Description != o.Description || r.Expression != o.Expression || r.Enabled != o.Enabled || !sameAction(r, o) || f.limit != nil && !sameLimit(*r.Limit, *o.Limit)
}

// sameAction reports whether a and b do the same to a request, as far as Rule shows it.
func sameAction(a, b Rule) bool {
	return a.Action == b.Action && a.Skip.Rest == b.Skip.Rest && a.Skip.Quiet == b.Skip.Quiet && slices.Equal(a.Skip.Phases, b.Skip.Phases) && slices.Equal(a.Skip.Products, b.Skip.Products)
}

// merge puts into now what the form changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Rule, old, next Rule) bool {
	if !sameAction(next, old) && !sameAction(next, *now) {
		if !sameAction(*now, old) {
			return false
		}
		now.Action, now.Skip = next.Action, next.Skip
	}
	if next.Limit != nil && !mergeLimit(now, *old.Limit, *next.Limit) {
		return false
	}
	return set(&now.Description, old.Description, next.Description) && set(&now.Expression, old.Expression, next.Expression) && set(&now.Enabled, old.Enabled, next.Enabled)
}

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

func (f *rulePage) valid() bool {
	return (f.limit == nil || f.limit.valid()) && strings.TrimSpace(f.expression.Get()) != "" && (f.action.Get() != SkipRules || f.skip.Get().Any() || f.old.Action == SkipRules && len(f.old.Settings()) > 0)
}

func (f *rulePage) save() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	next := f.old
	core.Untracked(f.cx, func() struct{} { f.apply(&next); return struct{}{} })
	gone, changed := locales.Gone(f.cx), locales.Changed(f.cx)
	var set Ruleset
	f.saving.RunQuiet(func(ctx context.Context) (err error) {
		if f.old.ID == "" {
			set, err = f.client.add(ctx, f.ZoneID, f.phase, next)
			return err
		}
		set, err = f.client.edit(ctx, f.ZoneID, f.phase, f.old.ID, func(now *Rule) error {
			if !merge(now, f.old, next) {
				return errors.New(changed)
			}
			return nil
		})
		if errors.Is(err, ErrGone) {
			return errors.New(gone)
		}
		return err
	}, func() {
		kit.Settle(f.page.cx, f.rules, set)
		kit.Notify(f.page.cx, locales.Saved(f.page.cx))
		f.nav.Pop(1)
	})
}

// leave goes back, and asks first when that loses what was typed.
func (f *rulePage) leave() {
	out := func() {
		unsure := f.saving.Unsure()
		f.nav.Pop(1)
		if unsure {
			// Cloudflare may have saved it all the same.
			f.rules.Refetch()
		}
	}
	if !core.Untracked(f.cx, f.changed) {
		out()
		return
	}
	f.confirm.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, out)
}

// zone is the zone's name, or an example of one.
func (p *page) zone() string {
	if p.ZoneName == "" {
		return "example.com"
	}
	return p.ZoneName
}

func (f *rulePage) screen(cx *core.Scope) base.NavPage {
	title := locales.AddRule(cx)
	var actions []core.Node
	if f.old.ID != "" {
		title = locales.EditRule(cx)
		actions = append(actions, ui.IconButton{Icon: lucide.Trash, Label: kit.DeleteLabel(cx), OnPress: func() { f.remove(f.confirm, f.old, func() { f.nav.Pop(1) }) }, TestID: "form-delete"})
	}
	actions = append(actions, ui.Button{Text: kit.SaveLabel(cx), Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.save, TestID: "form-save"})
	actionsOf := func() []string {
		return []string{ManagedChallenge, NonInteractive, InteractiveChallenge, Block, SkipRules, Log}
	}
	example, names := `http.host eq "`+f.zone()+`" and http.request.uri.path eq "/login"`, func() []string { return fields }
	if f.limit != nil {
		// The Free plan's limits can ask about little more than the path.
		example, names = `http.request.uri.path eq "/login"`, f.limit.fields
		actionsOf = func() []string { return f.allowed().Actions }
	}
	options := func() []ui.Option[string] {
		list := actionsOf()
		// An action the form does not know stays one of the choices, with its parameters, as does one picked before the plan was known.
		for _, a := range []string{f.old.Action, f.action.Get()} {
			if !slices.Contains(list, a) {
				list = append(slices.Clone(list), a)
			}
		}
		options := make([]ui.Option[string], len(list))
		for i, a := range list {
			options[i] = ui.Option[string]{Value: a, Label: actionText(cx, a)}
		}
		return options
	}
	body := kit.Scroll(
		core.Show{When: func() bool { return f.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return kit.Explain(cx, f.saving.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "form-error"}
		}},
		core.Show{When: func() bool { return f.old.ID == "" }, Then: f.templates},
		kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", TestID: "form-name"}),
		kit.Field{Label: locales.Expression(cx), Control: expressionEditor(cx, f.expression, locales.Expression(cx), example, "expression", names)},
		core.Show{When: func() bool { return f.limit != nil }, Then: func(cx *core.Scope) core.Node { return f.limit.count(cx) }},
		kit.Field{Label: locales.Action(cx), Control: ui.Select[string]{OptionsFunc: options, Value: f.action.Get, OnChange: f.action.Set, Label: locales.Action(cx), Style: core.Style{Width: core.Pt(280)}, TestID: "form-action"}},
		core.Show{When: func() bool { return f.limit != nil && f.limit.lasts() }, Then: func(cx *core.Scope) core.Node { return f.limit.duration(cx) }},
		core.Show{When: func() bool { return f.action.Get() == SkipRules }, Then: f.skipChoices},
		core.Show{When: func() bool { return f.action.Get() == f.old.Action && len(f.old.Settings()) > 0 }, Then: func(cx *core.Scope) core.Node {
			lines := make([]string, 0, 4)
			for _, s := range f.old.Settings() {
				lines = append(lines, s.Name+": "+s.Value)
			}
			return kit.Field{Label: locales.Kept(cx), Control: code(strings.Join(lines, "\n"), "form-kept")}
		}},
		core.HStack(core.Style{Gap: 12}, ui.Switch{Label: locales.Enabled(cx), Checked: f.enabled.Get, OnChange: f.enabled.Set, TestID: "form-enabled"}, core.Text{Content: locales.Enabled(cx), Style: ui.TypeBody}),
	)
	return kit.Page{Title: title, Body: core.Group{body, f.confirm}, Back: f.leave, Unsaved: f.changed, Actions: actions, TestID: "rule-page"}.Screen(cx)
}

// skipChoices are the parts a skip rule leaves out. Names among them the form does not know stay.
func (f *rulePage) skipChoices(cx *core.Scope) core.Node {
	set := func(change func(*Skip)) {
		s := f.skip.GetUntracked()
		change(&s)
		f.skip.Set(s)
	}
	with := func(list []string, name string, on bool) []string {
		list = slices.DeleteFunc(slices.Clone(list), func(n string) bool { return n == name })
		if on {
			list = append(list, name)
		}
		return list
	}
	// Two columns where there is room for them.
	half := core.Style{Width: core.Pt(300)}
	boxes := []core.Node{ui.Checkbox{Style: half, Text: locales.SkipRest(cx), Checked: func() bool { return f.skip.Get().Rest }, OnChange: func(on bool) { set(func(s *Skip) { s.Rest = on }) }, TestID: "skip-rest"}}
	for _, choice := range skips {
		boxes = append(boxes, ui.Checkbox{Style: half, Text: choice.label(cx), TestID: "skip-" + choice.name,
			Checked: func() bool {
				s := f.skip.Get()
				return choice.phase && slices.Contains(s.Phases, choice.name) || !choice.phase && slices.Contains(s.Products, choice.name)
			},
			OnChange: func(on bool) {
				set(func(s *Skip) {
					if choice.phase {
						s.Phases = with(s.Phases, choice.name, on)
						return
					}
					s.Products = with(s.Products, choice.name, on)
				})
			}})
	}
	return core.VStack(core.Style{Gap: 16},
		kit.Field{Label: locales.SkipWhat(cx), Control: core.HStack(core.Style{Gap: 8, Wrap: core.Wrap, MaxWidth: core.Pt(620)}, boxes...)},
		core.HStack(core.Style{Gap: 12}, ui.Switch{Label: locales.LogMatches(cx), Checked: func() bool { return !f.skip.Get().Quiet }, OnChange: func(on bool) { set(func(s *Skip) { s.Quiet = !on }) }, TestID: "skip-log"},
			core.Text{Content: locales.LogMatches(cx), Style: ui.TypeBody}))
}
