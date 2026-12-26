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

// managedTab is Cloudflare's own rules: the sets that run, the exceptions to them, the search for leaked passwords, and the protection against floods of requests.
type managedTab struct {
	*page
	managed *core.Resource[Managed]
	leaked  *core.Resource[bool]
	ddos    *core.Resource[DDoS]
}

func newManagedTab(p *page) *managedTab {
	return &managedTab{page: p, managed: kit.NewResource(p.cx, p.Session, p.ZoneID, p.when(tabManaged), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Managed, error) {
		return p.client.Managed(ctx, p.ZoneID)
	}), leaked: core.NewResource(p.cx, p.when(tabManaged), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (bool, error) {
		return p.client.LeakedCredentials(ctx, p.ZoneID)
	}), ddos: core.NewResource(p.cx, p.when(tabManaged), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (DDoS, error) {
		return p.client.DDoS(ctx, p.ZoneID)
	})}
}

func (t *managedTab) refresh() {
	t.managed.Refetch()
	t.leaked.Refetch()
	t.ddos.Refetch()
}

func (t *managedTab) now() Managed { m, _ := t.managed.Get(); return m }

// settle shows at once what a request changed and reads the rest again. Who opens the same meanwhile would otherwise start from what it was, and be told that somebody changed it.
func (t *managedTab) settle(change func(m *Managed)) {
	var m Managed
	var ok bool
	t.cx.Untrack(func() { m, ok = t.managed.Get() })
	if ok {
		m.Sets, m.Exceptions = slices.Clone(m.Sets), slices.Clone(m.Exceptions)
		change(&m)
		t.managed.Mutate(m)
	}
	t.managed.Refetch()
}

// setName is what the managed set id is called.
func (t *managedTab) setName(id string) string {
	sets := t.now().Sets
	if i := slices.IndexFunc(sets, func(s ManagedSet) bool { return s.ID == id && s.Name != "" }); i >= 0 {
		return sets[i].Name
	}
	return id
}

// summary is what the zone changed about s, or what the set is for while it does not run.
func (t *managedTab) summary(cx *core.Scope, s ManagedSet) string {
	if s.RuleID == "" {
		return s.Description
	}
	var parts []string
	if s.Action != "" {
		parts = append(parts, actionText(cx, s.Action))
	}
	if s.Expression != "true" {
		parts = append(parts, oneLine(s.Expression))
	}
	if n := len(s.Changes); n > 0 {
		parts = append(parts, locales.RulesChanged(cx, n))
	}
	return strings.Join(parts, " · ")
}

// leaves is what e leaves out.
func (t *managedTab) leaves(cx *core.Scope, e Exception) string {
	if e.All {
		return locales.SkipManaged(cx)
	}
	var parts []string
	for _, id := range e.Sets {
		parts = append(parts, t.setName(id))
	}
	n := 0
	for _, rules := range e.Rules {
		n += len(rules)
	}
	if n > 0 {
		parts = append(parts, locales.ManagedRuleCount(cx, n))
	}
	return strings.Join(parts, ", ")
}

func (t *managedTab) view(cx *core.Scope) core.Node {
	set := func(cx *core.Scope, item func() ManagedSet, _ func() int) core.Node {
		state := func() string { return kit.OnOff(cx, item().Enabled) }
		return kit.Row(ui.FormRow{TitleFunc: func() string { return item().Name }, DetailFunc: func() string { return t.summary(cx, item()) }, Value: state,
			OnPress: func() { s := core.Untracked(cx, item); t.nav.Push(route{phase: ManagedRules, set: &s}) }, TestID: "set-" + core.Untracked(cx, item).ID})
	}
	exception := func(cx *core.Scope, item func() Exception, _ func() int) core.Node {
		off := func() string {
			if item().Enabled {
				return ""
			}
			return kit.OnOff(cx, false)
		}
		return kit.Row(ui.FormRow{TitleFunc: func() string {
			if e := item(); e.Description != "" {
				return e.Description
			}
			return locales.Unnamed(cx)
		}, DetailFunc: func() string { return t.leaves(cx, item()) }, Value: off,
			OnPress: func() { e := core.Untracked(cx, item); t.nav.Push(route{phase: ManagedRules, exception: &e}) }, TestID: "exception-" + core.Untracked(cx, item).ID})
	}
	return kit.Async[Managed]{Resource: t.managed, Then: func(cx *core.Scope, get func() Managed) core.Node {
		return kit.Scroll(
			ui.FormSection{TestID: "sets", Children: []core.Node{core.Each(func() []ManagedSet { return get().Sets }, func(s ManagedSet) string { return s.RuleID + " " + s.ID }, set)}},
			core.Show{When: func() bool { return len(get().Exceptions) > 0 }, Then: func(cx *core.Scope) core.Node {
				return ui.FormSection{Title: locales.Exceptions(cx), TestID: "exceptions", Children: []core.Node{core.Each(func() []Exception { return get().Exceptions }, func(e Exception) string { return e.ID }, exception)}}
			}},
			t.leakedRow(cx), t.ddosRow(cx))
	}}
}

// leakedRow turns the search for leaked passwords on and off. A token may allow it and not the rulesets, or the other way round, so it fails by itself.
func (t *managedTab) leakedRow(cx *core.Scope) core.Node {
	on := func() bool { v, _ := t.leaked.Get(); return v }
	return ui.FormSection{Children: []core.Node{
		ui.FormRow{Title: locales.Leaked(cx), TestID: "leaked-row", DetailFunc: func() string {
			if err := t.leaked.Err(); err != nil {
				return kit.Explain(cx, err)
			}
			return locales.LeakedText(cx)
		}, Control: ui.Switch{Label: locales.Leaked(cx), TestID: "leaked", Checked: on, Disabled: func() bool { return t.task.Busy() || t.leaked.Loading() || t.leaked.Err() != nil }, OnChange: func(on bool) {
			t.leaked.Mutate(on)
			t.task.Run(func(ctx context.Context) error {
				err := t.client.SetLeakedCredentials(ctx, t.ZoneID, on)
				if err != nil {
					t.cx.Post(t.leaked.Refetch)
				}
				return err
			}, func() { kit.Settle(t.cx, t.leaked, on) })
		}}},
	}}
}

// explained has work say in words what a rule that is gone means.
func (t *managedTab) explained(work func(ctx context.Context) error) func(ctx context.Context) error {
	gone := locales.Gone(t.cx)
	return func(ctx context.Context) error {
		err := work(ctx)
		if errors.Is(err, ErrGone) {
			return errors.New(gone)
		}
		return err
	}
}

// setPage is a managed set: whether it runs, how, and its rules.
type setPage struct {
	*managedTab
	cx    *core.Scope
	old   ManagedSet
	rules *core.Resource[[]ManagedRule]
	query *core.Signal[string]
	// changed leaves only the rules the zone changed.
	changed *core.Signal[bool]
	// opened is the set as it was when a dialog opened on it. What someone else changed since must not look like a choice of the user's.
	opened *core.Signal[ManagedSet]
	// scorer is the rule of scoring, and owasp whether there is one, as they were then: the set's rules may load again under the open dialog.
	scorer ManagedRule
	owasp  bool
	// kept is the set as the last save left it.
	kept *ManagedSet

	configuring                     *core.Signal[bool]
	partly                          *core.Signal[bool]
	expression, action, sensitivity *core.Signal[string]
	paranoia                        *core.Signal[int]

	editing      *core.Signal[bool]
	rule         *core.Signal[ManagedRule]
	does, active *core.Signal[string]
}

func newSetPage(t *managedTab, cx *core.Scope, s ManagedSet) *setPage {
	return &setPage{managedTab: t, cx: cx, old: s, query: core.NewSignal(cx, ""), changed: core.NewSignal(cx, false), opened: core.NewSignalFunc(cx, s, nil), configuring: core.NewSignal(cx, false), partly: core.NewSignal(cx, false), expression: core.NewSignal(cx, ""),
		action: core.NewSignal(cx, ""), sensitivity: core.NewSignal(cx, ""), paranoia: core.NewSignal(cx, 0), editing: core.NewSignal(cx, false), rule: core.NewSignalFunc(cx, ManagedRule{}, nil), does: core.NewSignal(cx, ""), active: core.NewSignal(cx, ""),
		rules: core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]ManagedRule, error) {
			return t.client.RulesOf(ctx, t.ZoneID, s.ID)
		})}
}

// set is the page's set as the zone has it now.
func (f *setPage) set() ManagedSet {
	sets := f.now().Sets
	i := slices.IndexFunc(sets, func(s ManagedSet) bool { return s.ID == f.old.ID && (f.old.RuleID == "" || s.RuleID == f.old.RuleID) })
	if i < 0 {
		return f.old
	}
	return sets[i]
}

func (f *setPage) all() []ManagedRule { list, _ := f.rules.Get(); return list }

// scoring is the rule that acts on the sum of the others' scores, which the OWASP set has.
func (f *setPage) scoring() (ManagedRule, bool) {
	list := f.all()
	i := slices.IndexFunc(list, func(r ManagedRule) bool { return r.Threshold > 0 })
	if i < 0 {
		return ManagedRule{}, false
	}
	return list[i], true
}

// turn runs the set or stops it. What the zone changed about it stays.
func (f *setPage) turn(on bool) {
	s := core.Untracked(f.cx, f.set)
	m := core.Untracked(f.cx, f.now)
	m.Sets = slices.Clone(m.Sets)
	for i := range m.Sets {
		if m.Sets[i].ID == s.ID && m.Sets[i].RuleID == s.RuleID {
			m.Sets[i].Enabled = on
		}
	}
	f.managed.Mutate(m)
	f.task.Run(f.explained(func(ctx context.Context) error {
		defer f.page.cx.Post(f.managed.Refetch)
		if s.RuleID == "" {
			return f.client.TurnOnManaged(ctx, f.ZoneID, s.ID, s.Name)
		}
		return f.client.EditManaged(ctx, f.ZoneID, s.RuleID, func(now *ManagedSet) error { now.Enabled = on; return nil })
	}), nil)
}

func (f *setPage) screen(cx *core.Scope) base.NavPage {
	// Without its rules nobody can tell the OWASP set from the others, which take other settings.
	ready := func() bool { _, ok := f.rules.Get(); return ok && f.set().RuleID != "" }
	refresh := kit.Refresh(cx, func() bool { return f.managed.Loading() || f.rules.Loading() }, func() {
		f.managed.Refetch()
		f.rules.Refetch()
	})
	configure := ui.Button{Text: locales.Configure(cx), Icon: lucide.SlidersHorizontal, Variant: ui.ButtonSecondary, Disabled: func() bool { return !ready() || f.task.Busy() }, OnPress: f.configure, TestID: "configure"}
	bar := core.HStack(core.Style{Gap: 12, RowGap: 8, Wrap: core.Wrap, AlignItems: core.AlignCenter, Padding: core.Edges{Top: 10, Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}},
		core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter},
			ui.Switch{Label: locales.Enabled(cx), Checked: func() bool { return f.set().Enabled }, Disabled: func() bool { return f.task.Busy() || f.managed.Loading() }, OnChange: f.turn, TestID: "set-enabled"}, core.Text{Content: locales.Enabled(cx), Style: ui.TypeBody}),
		core.HStack(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(160)}, kit.Search(cx, f.query, locales.SearchManaged(cx))),
		core.Show{When: func() bool { return len(f.set().Changes) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.Checkbox{Text: locales.OnlyChanged(cx), Checked: f.changed.Get, OnChange: f.changed.Set, TestID: "only-changed"}
		}})
	name := func(r ManagedRule) string { return r.Description }
	does := func(r ManagedRule) string {
		now := f.set().Does(r)
		if !now.Enabled {
			return kit.OnOff(cx, false)
		}
		return actionText(cx, now.Action)
	}
	table := kit.Async[[]ManagedRule]{Resource: f.rules, IsEmpty: func(l []ManagedRule) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.Shield, Title: locales.NoManaged(cx), TestID: "no-managed"},
		Then: func(cx *core.Scope, get func() []ManagedRule) core.Node {
			shown := func() []ManagedRule {
				q, only, set := f.query.Get(), f.changed.Get() && len(f.set().Changes) > 0, f.set()
				return slices.DeleteFunc(slices.Clone(get()), func(r ManagedRule) bool {
					return only && set.Change(r.ID).same(RuleChange{ID: r.ID}) || !kit.Matches(q, append([]string{r.Description, r.ID}, r.Tags...)...)
				})
			}
			return kit.Table[ManagedRule]{TestID: "managed", Label: locales.SourceManaged(cx), Rows: shown, Key: func(r ManagedRule) string { return r.ID }, Name: name, OnOpen: f.edit, Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
				Columns: []kit.Column[ManagedRule]{
					{Title: locales.Rule(cx), Flex: 3, Text: name},
					{Title: locales.Action(cx), Width: 158, Trailing: true, Text: does, Cell: func(cx *core.Scope, row func() ManagedRule) core.Node {
						return core.Dynamic(func(cx *core.Scope) core.Node {
							if !f.set().Does(row()).Enabled {
								return ui.Badge{Text: kit.OnOff(cx, false)}
							}
							return actionBadge(cx, func() string { return f.set().Does(row()).Action })
						})
					}},
					{Title: locales.Tags(cx), Flex: 2, Text: func(r ManagedRule) string { return strings.Join(r.Tags, ", ") }},
					{Title: locales.ChangedHere(cx), Width: 84, Text: func(r ManagedRule) string {
						if f.set().Change(r.ID).same(RuleChange{ID: r.ID}) {
							return ""
						}
						return locales.ChangedHere(cx)
					}},
				}}
		}}
	return kit.Page{Title: f.old.Name, Body: core.VStack(ui.FillRest, bar, table, f.settings(cx), f.ruleForm(cx)), Back: func() { f.nav.Pop(1) }, Actions: []core.Node{refresh, configure}, TestID: "set-page"}.Screen(cx)
}

// configure opens the dialog on the set as it is.
func (f *setPage) configure() {
	s := core.Untracked(f.cx, f.set)
	core.Untracked(f.cx, func() struct{} { f.scorer, f.owasp = f.scoring(); return struct{}{} })
	f.opened.Set(s)
	f.partly.Set(s.Expression != "true")
	f.expression.Set("")
	if s.Expression != "true" {
		f.expression.Set(s.Expression)
	}
	f.action.Set(s.Action)
	f.paranoia.Set(s.Paranoia)
	if f.owasp {
		now := s.Does(f.scorer)
		f.action.Set(now.Action)
		f.sensitivity.Set(strconv.Itoa(now.Threshold))
	}
	f.configuring.Set(true)
}

// scores is the action of a rule that adds to a request's score.
const scores = "score"

// managedActions are what a managed rule can do instead of its own.
var managedActions = []string{Block, ManagedChallenge, NonInteractive, InteractiveChallenge, Log}

func actionOptions(cx *core.Scope, first []ui.Option[string], now string) []ui.Option[string] {
	list := managedActions
	if now != "" && !slices.Contains(list, now) {
		list = append(slices.Clone(list), now)
	}
	options := first
	for _, a := range list {
		options = append(options, ui.Option[string]{Value: a, Label: actionText(cx, a)})
	}
	return options
}

// settings is the dialog of what holds for the whole set.
func (f *setPage) settings(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.opened.Get()
		scoring, owasp := f.scorer, f.owasp
		wide := core.Style{Width: core.Pct(100)}
		rows := []core.Node{kit.Field{Label: locales.Scope(cx), Control: core.VStack(core.Style{Gap: 8},
			ui.Select[bool]{Options: []ui.Option[bool]{{Value: false, Label: locales.AllRequests(cx)}, {Value: true, Label: locales.SomeRequests(cx)}}, Value: f.partly.Get, OnChange: f.partly.Set, Label: locales.Scope(cx), Style: wide, TestID: "set-scope"},
			core.Show{When: f.partly.Get, Then: func(cx *core.Scope) core.Node {
				return expressionEditor(cx, f.expression, locales.Expression(cx), `http.host eq "`+f.zone()+`"`, "set-expression", func() []string { return fields })
			}})}}
		if owasp {
			rows = append(rows,
				kit.Field{Label: locales.Sensitivity(cx), Control: ui.Select[string]{OptionsFunc: func() []ui.Option[string] {
					options := []ui.Option[string]{{Value: "60", Label: locales.SensitivityLow(cx)}, {Value: "40", Label: locales.SensitivityMedium(cx)}, {Value: "25", Label: locales.SensitivityHigh(cx)}}
					if now := f.sensitivity.Get(); !slices.ContainsFunc(options, func(o ui.Option[string]) bool { return o.Value == now }) {
						options = append(options, ui.Option[string]{Value: now, Label: now})
					}
					return options
				}, Value: f.sensitivity.Get, OnChange: f.sensitivity.Set, Label: locales.Sensitivity(cx), Style: wide, TestID: "set-sensitivity"}},
				kit.Field{Label: locales.Paranoia(cx), Control: ui.Select[int]{Options: []ui.Option[int]{{Value: 1, Label: "PL1"}, {Value: 2, Label: "PL2"}, {Value: 3, Label: "PL3"}, {Value: 4, Label: "PL4"}}, Value: f.paranoia.Get, OnChange: f.paranoia.Set, Label: locales.Paranoia(cx), Style: wide, TestID: "set-paranoia"}},
				kit.Field{Label: locales.Action(cx), Control: ui.Select[string]{OptionsFunc: func() []ui.Option[string] { return actionOptions(cx, nil, f.action.Get()) }, Value: f.action.Get, OnChange: f.action.Set, Label: locales.Action(cx), Style: wide, TestID: "set-action"}})
		} else {
			rows = append(rows, kit.Field{Label: locales.Action(cx), Control: ui.Select[string]{OptionsFunc: func() []ui.Option[string] {
				return actionOptions(cx, []ui.Option[string]{{Label: locales.OwnAction(cx)}}, f.action.Get())
			}, Value: f.action.Get, OnChange: f.action.Set, Label: locales.Action(cx), Style: wide, TestID: "set-action"}})
		}
		return kit.Form{Open: f.configuring, Title: old.Name, Fields: rows, TestID: "set-form", Reload: f.managed.Refetch,
			Valid: func() bool { return !f.partly.Get() || strings.TrimSpace(f.expression.Get()) != "" },
			Submit: func() func(ctx context.Context) error {
				next := old
				next.Expression = "true"
				if f.partly.GetUntracked() {
					next.Expression = typed(f.expression.GetUntracked(), old.Expression)
				}
				next.Paranoia = f.paranoia.GetUntracked()
				if owasp {
					was := old.Does(scoring)
					change := old.Change(scoring.ID)
					if a := f.action.GetUntracked(); a != was.Action {
						change.Action = a
					}
					if n, _ := strconv.Atoi(f.sensitivity.GetUntracked()); n != was.Threshold {
						change.Threshold = n
					}
					next.Set(change)
				} else {
					next.Action = f.action.GetUntracked()
				}
				return f.save(old, next)
			},
			Done: f.saved}
	})
}

// save is a request that puts what next changes from old into the set as Cloudflare has it by then.
func (f *setPage) save(old, next ManagedSet) func(ctx context.Context) error {
	changed := locales.Changed(f.page.cx)
	kept := new(ManagedSet)
	f.kept = kept
	return f.explained(func(ctx context.Context) error {
		return f.client.EditManaged(ctx, f.ZoneID, old.RuleID, func(now *ManagedSet) error {
			ok := set(&now.Expression, old.Expression, next.Expression) && set(&now.Action, old.Action, next.Action) && set(&now.Paranoia, old.Paranoia, next.Paranoia)
			for _, id := range idsOf(old, next) {
				was, want, has := old.Change(id), next.Change(id), now.Change(id)
				if want.same(was) || want.same(has) {
					continue
				}
				ok = ok && has.same(was)
				now.Set(want)
			}
			if !ok {
				return errors.New(changed)
			}
			*kept = *now
			kept.Name, kept.Description = next.Name, next.Description
			return nil
		})
	})
}

func (f *setPage) saved() {
	kit.Notify(f.page.cx, locales.Saved(f.page.cx))
	f.settle(func(m *Managed) {
		for i := range m.Sets {
			if m.Sets[i].RuleID == f.kept.RuleID {
				m.Sets[i] = *f.kept
			}
		}
	})
}

// How a rule is changed in the dialog: as Cloudflare has it, or on or off whatever that is.
const (
	turnedOn  = "on"
	turnedOff = "off"
)

// edit opens the dialog of one rule.
func (f *setPage) edit(r ManagedRule) {
	s := core.Untracked(f.cx, f.set)
	change := s.Change(r.ID)
	f.opened.Set(s)
	f.rule.Set(r)
	f.does.Set(change.Action)
	f.active.Set("")
	if change.Enabled != nil {
		f.active.Set(turnedOff)
		if *change.Enabled {
			f.active.Set(turnedOn)
		}
	}
	f.editing.Set(true)
}

// ruleForm is the dialog of what the zone changes about one rule.
func (f *setPage) ruleForm(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		r, old := f.rule.Get(), f.opened.Get()
		rows := []core.Node{ui.FormRow{Title: r.Description}}
		if len(r.Tags) > 0 {
			rows = append(rows, ui.FormRow{Title: locales.Tags(cx), Detail: strings.Join(r.Tags, ", ")})
		}
		rows = append(rows, kit.Value(cx, locales.RuleId(cx), func() string { return r.ID }))
		if old.RuleID == "" {
			rows = append(rows, ui.FormRow{Title: locales.Action(cx), Value: func() string { return actionText(cx, r.Action) }})
			return kit.Info{Open: f.editing, Title: locales.Rule(cx), Children: []core.Node{ui.FormSection{Children: rows}}, TestID: "managed-info"}
		}
		// What the rule does where the zone changes nothing about it alone.
		plain := old
		plain.Set(RuleChange{ID: r.ID})
		own := plain.Does(r)
		wide := core.Style{Width: core.Pct(100)}
		choices := []core.Node{ui.FormSection{Children: rows},
			kit.Field{Label: locales.Status(cx), Control: ui.Select[string]{Options: []ui.Option[string]{{Label: locales.AsIs(cx, kit.OnOff(cx, own.Enabled))}, {Value: turnedOn, Label: kit.OnOff(cx, true)}, {Value: turnedOff, Label: kit.OnOff(cx, false)}},
				Value: f.active.Get, OnChange: f.active.Set, Label: locales.Status(cx), Style: wide, TestID: "managed-status"}}}
		// Most rules of the OWASP set only add to the score the last one acts on, and take no other action.
		if r.Action != scores {
			choices = append(choices, kit.Field{Label: locales.Action(cx), Control: ui.Select[string]{OptionsFunc: func() []ui.Option[string] {
				return actionOptions(cx, []ui.Option[string]{{Label: locales.AsIs(cx, actionText(cx, own.Action))}}, f.does.Get())
			}, Value: f.does.Get, OnChange: f.does.Set, Label: locales.Action(cx), Style: wide, TestID: "managed-action"}})
		}
		return kit.Form{Open: f.editing, Fields: choices, Title: locales.EditRule(cx), TestID: "managed-form", Reload: f.managed.Refetch,
			Danger: ui.Button{Text: locales.AddException(cx), Variant: ui.ButtonSecondary, TestID: "managed-except", OnPress: func() {
				f.editing.Set(false)
				f.nav.Push(route{phase: ManagedRules, exception: &Exception{Description: r.Description, Enabled: true, Rules: map[string][]string{old.ID: {r.ID}}}})
			}},
			Submit: func() func(ctx context.Context) error {
				change := old.Change(r.ID)
				change.Action, change.Enabled = f.does.GetUntracked(), nil
				if state := f.active.GetUntracked(); state != "" {
					on := state == turnedOn
					change.Enabled = &on
				}
				next := old
				next.Set(change)
				return f.save(old, next)
			},
			Done: f.saved}
	})
}
