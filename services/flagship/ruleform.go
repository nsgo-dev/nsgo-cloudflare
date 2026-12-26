package flagship

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/flagship/locales"
)

func operatorText(cx *core.Scope, o Operator) string {
	switch o {
	case Equals:
		return locales.OpEquals(cx)
	case NotEquals:
		return locales.OpNotEquals(cx)
	case In:
		return locales.OpIn(cx)
	case NotIn:
		return locales.OpNotIn(cx)
	case Contains:
		return locales.OpContains(cx)
	case StartsWith:
		return locales.OpStarts(cx)
	case EndsWith:
		return locales.OpEnds(cx)
	case Greater:
		return locales.OpGreater(cx)
	case AtLeast:
		return locales.OpAtLeast(cx)
	case Less:
		return locales.OpLess(cx)
	case AtMost:
		return locales.OpAtMost(cx)
	case Has:
		return locales.OpHas(cx)
	case NotHas:
		return locales.OpNotHas(cx)
	}
	return string(o)
}

// conditionsText says when the conditions hold, all of them unless any.
func conditionsText(cx *core.Scope, list []Condition, anyOf bool) string {
	parts := make([]string, len(list))
	for i, c := range list {
		if c.Logic != "" {
			if parts[i] = conditionsText(cx, c.Clauses, c.Logic == "OR"); len(c.Clauses) > 1 && len(list) > 1 {
				parts[i] = "(" + parts[i] + ")"
			}
			continue
		}
		parts[i] = c.Attribute + " " + operatorText(cx, c.Operator) + " " + ValueText(c.Operator, c.Value)
	}
	if anyOf {
		return strings.Join(parts, " "+locales.Or(cx)+" ")
	}
	return strings.Join(parts, " "+locales.And(cx)+" ")
}

// whoText says who a rule is for.
func whoText(cx *core.Scope, r Rule) string {
	if len(r.Conditions) == 0 {
		return locales.Everyone(cx)
	}
	return conditionsText(cx, r.Conditions, false)
}

func percent(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }

func serveText(cx *core.Scope, r Rule) string {
	if r.Rollout == nil {
		return locales.ServesAll(cx, r.Serve)
	}
	attribute := r.Rollout.Attribute
	if attribute == "" {
		attribute = TargetingKey
	}
	return locales.ServesPart(cx, r.Serve, percent(r.Rollout.Percentage), attribute)
}

// clauseRow is a condition in the rule's form.
type clauseRow struct {
	key       int
	attribute string
	operator  Operator
	text      string
	// was is the condition the row began as, which one that nobody touched stays.
	was *Condition
}

func (r clauseRow) condition() (Condition, bool) {
	if r.was != nil && r.was.Attribute == r.attribute && r.was.Operator == r.operator && ValueText(r.operator, r.was.Value) == r.text {
		return *r.was, true
	}
	v, ok := ParseValue(r.operator, r.text)
	attribute := strings.TrimSpace(r.attribute)
	return Condition{Attribute: attribute, Operator: r.operator, Value: v}, ok && attribute != ""
}

// ruleForm is the dialog that adds a rule to a flag, or edits one.
type ruleForm struct {
	*detail
	shown *core.Signal[bool]
	// old is the rule edited, at place among those of flag, or nil for one to add.
	old   *core.Signal[*Rule]
	flag  *core.Signal[Flag]
	place int
	serve *core.Signal[string]
	rows  *core.Signal[[]clauseRow]
	keys  int
	part  *core.Signal[bool]
	share *core.Signal[string]
	by    *core.Signal[string]
	// began is the rule the fields said at first.
	began Rule
}

func newRuleForm(d *detail) *ruleForm {
	cx := d.cx
	return &ruleForm{detail: d, shown: core.NewSignal(cx, false), old: core.NewSignal[*Rule](cx, nil), flag: core.NewSignalFunc(cx, Flag{}, nil), serve: core.NewSignal(cx, ""), rows: core.NewSignalFunc[[]clauseRow](cx, nil, nil), part: core.NewSignal(cx, false), share: core.NewSignal(cx, ""), by: core.NewSignal(cx, "")}
}

// open shows the dialog on the rule at place of o, or on a new one for place -1.
func (f *ruleForm) open(o Flag, place int) {
	f.flag.Set(o)
	f.place = place
	r, old := Rule{Conditions: []Condition{{Attribute: TargetingKey, Operator: Equals}}}, (*Rule)(nil)
	if place >= 0 {
		r = o.Rules[place]
		old = &r
	}
	f.old.Set(old)
	f.serve.Set(r.Serve)
	var rows []clauseRow
	for _, c := range r.Conditions {
		f.keys++
		one := clauseRow{key: f.keys, attribute: c.Attribute, operator: c.Operator, text: ValueText(c.Operator, c.Value)}
		if old != nil {
			one.was = &c
		}
		rows = append(rows, one)
	}
	f.rows.Set(rows)
	f.part.Set(r.Rollout != nil)
	f.share.Set("50")
	f.by.Set("")
	if r.Rollout != nil {
		f.share.Set(percent(r.Rollout.Percentage))
		f.by.Set(r.Rollout.Attribute)
	}
	f.began = core.Untracked(f.cx, func() Rule { r, _ := f.filled(); return r })
	f.shown.Set(true)
}

func (f *ruleForm) grouped() bool { old := f.old.Get(); return old != nil && old.Grouped() }

// percentage is the share typed.
func (f *ruleForm) percentage() (float64, bool) {
	n, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(input.Narrow(f.share.Get())), "%"), 64)
	return n, err == nil && n >= 0 && n <= 100
}

// filled is the rule the fields say, and whether Cloudflare can take it.
func (f *ruleForm) filled() (Rule, bool) {
	var r Rule
	old := f.old.Get()
	if old != nil {
		r = *old
	}
	r.Serve, r.Rollout = f.serve.Get(), nil
	ok := r.Serve != ""
	if !f.grouped() {
		r.Conditions = nil
		for _, row := range f.rows.Get() {
			c, fine := row.condition()
			r.Conditions, ok = append(r.Conditions, c), ok && fine
		}
	}
	if f.part.Get() {
		n, fine := f.percentage()
		r.Rollout, ok = &Rollout{Percentage: n, Attribute: strings.TrimSpace(f.by.Get())}, ok && fine
	}
	return r, ok
}

func (f *ruleForm) changed() bool {
	r, _ := f.filled()
	old := f.old.Get()
	return old == nil || !r.Equal(*old)
}

// edit has change make the flag's rules, which must still be those of shown, into others.
func (d *detail) edit(shown Flag, words string, change func(rules []Rule) []Rule) func(ctx context.Context) (Flag, error) {
	return func(ctx context.Context) (Flag, error) {
		now, err := d.client.UpdateFlag(ctx, d.AccountID, d.id, d.key, func(now *Flag) error {
			if !slices.EqualFunc(now.Rules, shown.Rules, Rule.Equal) {
				return errChanged
			}
			now.Rules = change(slices.Clone(now.Rules))
			return nil
		})
		return now, told(err, words)
	}
}

// Render implements core.Node.
func (f *ruleForm) Render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		var result Flag
		title, action := locales.EditRule(cx), ""
		if f.old.Get() == nil {
			title, action = locales.AddRule(cx), locales.Add(cx)
		}
		return kit.Form{Open: f.shown, Title: title, Action: action, TestID: "rule-form", Reload: f.res.Refetch, Fields: f.fields(cx),
			Valid:   func() bool { _, ok := f.filled(); return ok && f.changed() },
			Unsaved: func() bool { r, _ := f.filled(); return !r.Equal(f.began) },
			Submit: func() func(ctx context.Context) error {
				next := core.Untracked(cx, func() Rule { r, _ := f.filled(); return r })
				place := f.place
				save := f.edit(f.flag.GetUntracked(), locales.ChangedElsewhere(cx), func(rules []Rule) []Rule {
					if place < 0 {
						return append(rules, next)
					}
					rules[place].Serve, rules[place].Conditions, rules[place].Rollout = next.Serve, next.Conditions, next.Rollout
					return rules
				})
				return func(ctx context.Context) (err error) {
					result, err = save(ctx)
					return err
				}
			},
			Done: func() { f.settle(result) }}
	})
}

func (f *ruleForm) fields(cx *core.Scope) []core.Node {
	conditions := core.Dynamic(func(cx *core.Scope) core.Node {
		if f.grouped() {
			return core.VStack(core.Style{Gap: 6}, core.Text{Content: whoText(cx, *f.old.Get()), Style: ui.TypeBody, TestID: "grouped"}, core.Text{Content: locales.GroupsNote(cx), Style: muted})
		}
		return core.VStack(core.Style{Gap: 8},
			core.Show{When: func() bool { return len(f.rows.Get()) == 0 }, Then: func(cx *core.Scope) core.Node { return core.Text{Content: locales.Everyone(cx), Style: ui.TypeBody} }},
			core.Each(f.rows.Get, func(r clauseRow) int { return r.key }, func(cx *core.Scope, item func() clauseRow, index func() int) core.Node { return f.row(cx, item, index) }),
			ui.Button{Text: locales.AddCondition(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, TestID: "condition-add", Style: core.Style{AlignSelf: core.AlignStart}, OnPress: func() {
				f.keys++
				f.rows.Set(append(slices.Clone(f.rows.GetUntracked()), clauseRow{key: f.keys, operator: Equals}))
			}})
	})
	var serves []ui.Option[string]
	for _, v := range f.flag.Get().Variations {
		serves = append(serves, ui.Option[string]{Value: v.Name, Label: v.Name, TestID: "serve-" + v.Name})
	}
	portion := kit.TextField(locales.Share(cx), f.share, ui.Input{KeyboardType: core.KeyboardDecimal, TestID: "rule-share", Invalid: func() bool { _, ok := f.percentage(); return !ok }})
	portion.Rule = locales.BadShare(cx)
	return []core.Node{kit.Field{Label: locales.When(cx), Control: conditions},
		kit.Field{Label: locales.Serve(cx), Control: ui.Select[string]{Options: serves, Value: f.serve.Get, OnChange: f.serve.Set, Label: locales.Serve(cx), Placeholder: locales.ChooseVariation(cx), Style: wide, TestID: "rule-serve"}},
		ui.FormRow{Title: locales.OnlyPart(cx), Control: ui.Switch{Label: locales.OnlyPart(cx), Checked: f.part.Get, OnChange: f.part.Set, TestID: "rule-part"}},
		core.Show{When: f.part.Get, Then: func(cx *core.Scope) core.Node {
			fields := []core.Node{core.HStack(core.Style{Gap: 12, AlignItems: core.AlignStart}, core.VStack(share(2), portion), core.VStack(share(3), kit.TextField(locales.ShareBy(cx), f.by, ui.Input{Placeholder: TargetingKey, TestID: "rule-by"})))}
			// The shares of an experiment's rules add up, which one rule alone does not show.
			for i, r := range f.flag.Get().Rules {
				if i != f.place && r.Rollout != nil {
					fields = append(fields, core.Text{Content: locales.ShareNote(cx), Style: muted})
					break
				}
			}
			return core.VStack(core.Style{Gap: 6}, fields...)
		}}}
}

func (f *ruleForm) change(key int, do func(*clauseRow)) {
	rows := slices.Clone(f.rows.GetUntracked())
	if i := slices.IndexFunc(rows, func(r clauseRow) bool { return r.key == key }); i >= 0 {
		do(&rows[i])
		f.rows.Set(rows)
	}
}

func (f *ruleForm) row(cx *core.Scope, item func() clauseRow, index func() int) core.Node {
	key := core.Untracked(cx, item).key
	name := func(part string) func() string {
		return func() string { return locales.ConditionNo(cx, index()+1) + ": " + part }
	}
	operators := make([]ui.Option[Operator], len(Operators))
	for i, o := range Operators {
		operators[i] = ui.Option[Operator]{Value: o, Label: operatorText(cx, o), TestID: "op-" + string(o)}
	}
	// One newer than this package.
	if o := core.Untracked(cx, item).operator; !slices.Contains(Operators, o) {
		operators = append(operators, ui.Option[Operator]{Value: o, Label: string(o)})
	}
	field := func(in ui.Input) ui.Input {
		in.NoAutoCorrect, in.AutoCapitalize, in.Style = true, core.AutoCapitalizeNone, wide
		return in
	}
	line := core.Style{Gap: 8, AlignItems: core.AlignCenter}
	note := func() string { r := item(); return readAs(cx, r.operator, r.text) }
	return core.View{TestID: "condition", Style: inset, Children: []core.Node{
		core.HStack(line, core.VStack(share(1), field(ui.Input{Value: func() string { return item().attribute }, OnChange: func(s string) { f.change(key, func(r *clauseRow) { r.attribute = s }) }, LabelFunc: name(locales.Attribute(cx)), Placeholder: locales.Attribute(cx), TestID: "condition-attribute"})),
			ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.Remove(cx, locales.ConditionNo(cx, index()+1)) }, TestID: "condition-remove", OnPress: func() {
				f.rows.Set(slices.DeleteFunc(slices.Clone(f.rows.GetUntracked()), func(r clauseRow) bool { return r.key == key }))
			}}),
		core.HStack(line, core.VStack(share(2), ui.Select[Operator]{Options: operators, Value: func() Operator { return item().operator }, OnChange: func(o Operator) { f.change(key, func(r *clauseRow) { r.operator = o }) }, LabelFunc: name(locales.Comparison(cx)), Style: wide, TestID: "condition-operator"}),
			core.VStack(share(3), field(ui.Input{Value: func() string { return item().text }, OnChange: func(s string) { f.change(key, func(r *clauseRow) { r.text = s }) }, LabelFunc: name(locales.Value(cx)), PlaceholderFunc: func() string {
				if isList(item().operator) {
					return "a, b, c"
				}
				return locales.Value(cx)
			}, TestID: "condition-value"}))),
		core.Show{When: func() bool { return note() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: note, Style: muted, TestID: "read-as"}
		}}}}
}

// readAs says that text is taken for a number or for true or false, and how to have it as text.
func readAs(cx *core.Scope, o Operator, text string) string {
	v, _ := ParseValue(o, text)
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	for _, one := range list {
		switch one := one.(type) {
		case json.Number:
			if o != Greater && o != Less && o != AtLeast && o != AtMost {
				return locales.ReadAsNumber(cx, strconv.Quote(one.String()))
			}
		case bool:
			return locales.ReadAsBoolean(cx, strconv.Quote(strconv.FormatBool(one)))
		}
	}
	return ""
}
