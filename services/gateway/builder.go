package gateway

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway/locales"
)

// conditionRow is a line of the editor.
type conditionRow struct {
	key int
	Condition
	// typed is the value being typed, which is not among Values yet.
	typed string
}

// whole is the condition with the value being typed, which saving takes along.
func (r conditionRow) whole() Condition {
	c := r.Condition
	if r.typed != "" {
		c.Values = cleanDomains(append(slices.Clone(c.Values), r.typed), c.Values)
	}
	return c
}

// cleanDomains are the names typed or pasted. A policy for a domain is one for all under it, which others write with a wildcard.
func cleanDomains(tags, before []string) []string {
	return cleaned(tags, before, func(v string) string { return strings.TrimPrefix(input.Host(v), "*.") })
}

// matchEditor edits what a DNS policy matches: as conditions where it is a Match, and as its expression otherwise.
type matchEditor struct {
	p       *page
	cx      *core.Scope
	old     string
	keys    int
	rows    *core.Signal[[]conditionRow]
	any     *core.Signal[bool]
	written *core.Signal[bool]
	text    *core.Signal[string]
	// had are the values the policy came with, which Cloudflare took whatever they look like.
	had map[string]bool
}

func newMatchEditor(p *page, cx *core.Scope, traffic string) *matchEditor {
	m, ok := ParseMatch(traffic)
	e := &matchEditor{p: p, cx: cx, old: traffic, any: core.NewSignal(cx, m.Any), written: core.NewSignal(cx, !ok), text: core.NewSignal(cx, traffic), had: map[string]bool{}}
	for _, c := range m.Conditions {
		for _, v := range c.Values {
			e.had[v] = true
		}
	}
	e.rows = core.NewSignalFunc(cx, e.rowsOf(m), nil)
	return e
}

func (e *matchEditor) rowsOf(m Match) []conditionRow {
	list := make([]conditionRow, len(m.Conditions))
	for i, c := range m.Conditions {
		e.keys++
		list[i] = conditionRow{key: e.keys, Condition: c}
	}
	return list
}

func (e *matchEditor) match() Match {
	m := Match{Any: e.any.Get()}
	for _, r := range e.rows.Get() {
		m.Conditions = append(m.Conditions, r.whole())
	}
	return m
}

// expression is what the editor says, in the words it came with while it says the same.
func (e *matchEditor) expression() string {
	if e.written.Get() {
		return typed(e.text.Get(), e.old)
	}
	m := e.match()
	if was, ok := ParseMatch(e.old); ok && was.Same(m) {
		return e.old
	}
	return m.Expression()
}

// valid reports whether Cloudflare can take it. empty is whether the policy says something without it.
func (e *matchEditor) valid(empty bool) bool {
	if e.written.Get() {
		return empty || strings.TrimSpace(e.text.Get()) != ""
	}
	rows := e.rows.Get()
	for _, r := range rows {
		if c := r.whole(); len(c.Values) == 0 || e.bad(c) != "" {
			return false
		}
	}
	return empty || len(rows) > 0
}

// bad is the first value of c that is not one.
func (e *matchEditor) bad(c Condition) string {
	if c.Kind == DomainIs || c.Kind == HostIs {
		for _, v := range c.Values {
			if !e.had[v] && !input.IsDomain(v) && !topLevel(v) {
				return v
			}
		}
	}
	return ""
}

// topLevel reports whether s can be a top-level domain, which a policy may block whole.
func topLevel(s string) bool { return !strings.Contains(s, ".") && input.IsDomain("x."+s) }

func (e *matchEditor) change(key int, do func(*conditionRow)) {
	rows := slices.Clone(e.rows.GetUntracked())
	if i := slices.IndexFunc(rows, func(r conditionRow) bool { return r.key == key }); i >= 0 {
		do(&rows[i])
		e.rows.Set(rows)
	}
}

// Render implements core.Node.
func (e *matchEditor) Render(cx *core.Scope) core.Node {
	readable := core.NewMemo(cx, func() bool { _, ok := ParseMatch(e.text.Get()); return ok })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if e.written.Get() {
			return kit.Field{Label: locales.Expression(cx), Control: core.VStack(core.Style{Gap: 8},
				ui.Input{Multiline: true, Value: e.text.Get, OnChange: e.text.Set, Label: locales.Expression(cx), Placeholder: `any(domains[*] matches ".*\\.zip$")`, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, Style: core.Style{FontFamily: ui.Mono, FontSize: 12, MinHeight: core.Pt(96), MaxHeight: core.Pt(280)}, TestID: "expression"},
				core.Show{When: readable.Get, Then: func(cx *core.Scope) core.Node {
					return e.switcher(locales.UseBuilder(cx), "use-builder", func() {
						m, ok := ParseMatch(e.text.GetUntracked())
						if !ok {
							return
						}
						e.rows.Set(e.rowsOf(m))
						e.any.Set(m.Any)
						e.written.Set(false)
					})
				}})}
		}
		return kit.Field{Label: locales.When(cx), Control: core.VStack(core.Style{Gap: 8},
			core.Show{When: func() bool { return len(e.rows.Get()) > 1 }, Then: func(cx *core.Scope) core.Node {
				return ui.Tabs[bool]{Size: ui.SizeSmall, Label: locales.When(cx), Value: e.any.Get, OnChange: e.any.Set, TestID: "match", Style: core.Style{AlignSelf: core.AlignStart}, Options: []ui.Option[bool]{{Value: false, Label: locales.AllOf(cx), TestID: "match-all"}, {Value: true, Label: locales.AnyOf(cx), TestID: "match-any"}}}
			}},
			core.Each(e.rows.Get, func(r conditionRow) int { return r.key }, func(cx *core.Scope, item func() conditionRow, _ func() int) core.Node { return e.row(cx, item) }),
			core.HStack(core.Style{Gap: 8, Wrap: core.Wrap},
				ui.Button{Text: locales.AddCondition(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, TestID: "condition-add", OnPress: e.add},
				e.switcher(locales.UseExpression(cx), "use-expression", func() {
					e.text.Set(core.Untracked(e.cx, e.expression))
					e.written.Set(true)
				})))}
	})
}

func (e *matchEditor) switcher(text, testID string, press func()) core.Node {
	return ui.Button{Text: text, Variant: ui.ButtonGhost, Size: ui.SizeSmall, TestID: testID, Style: core.Style{AlignSelf: core.AlignStart}, OnPress: press}
}

// add adds a condition of a kind there is none of yet, since one kind takes several values.
func (e *matchEditor) add() {
	rows := e.rows.GetUntracked()
	kind := DomainIs
	for _, k := range ConditionKinds {
		if !slices.ContainsFunc(rows, func(r conditionRow) bool { return r.Kind == k }) {
			kind = k
			break
		}
	}
	e.keys++
	e.rows.Set(append(slices.Clone(rows), conditionRow{key: e.keys, Condition: Condition{Kind: kind}}))
}

func (e *matchEditor) row(cx *core.Scope, item func() conditionRow) core.Node {
	key := core.Untracked(cx, item).key
	kinds := make([]ui.Option[ConditionKind], len(ConditionKinds))
	for i, k := range ConditionKinds {
		kinds[i] = ui.Option[ConditionKind]{Value: k, Label: kindText(cx, k), TestID: "kind-" + string(k)}
	}
	kind := core.NewMemo(cx, func() ConditionKind { return item().Kind })
	// name tells the conditions of one kind apart for a screen reader.
	name := func() string {
		text, same := kindText(cx, kind.Get()), 0
		for _, r := range e.rows.Get() {
			if r.Kind == kind.Get() {
				same++
			}
			if r.key == key {
				break
			}
		}
		if same > 1 {
			text += " " + strconv.Itoa(same)
		}
		return text
	}
	return core.View{TestID: "condition", Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.All(10), Gap: 8}, Children: []core.Node{
		core.HStack(core.Style{Gap: 8},
			ui.Select[ConditionKind]{Options: kinds, Value: kind.Get, LabelFunc: func() string { return name() + ": " + locales.ConditionKind(cx) }, Style: core.Style{Width: core.Pt(190), FlexShrink: core.Shrink(1)}, TestID: "condition-kind",
				OnChange: func(k ConditionKind) {
					e.change(key, func(r *conditionRow) {
						// Names of domains say the same to both.
						r.Condition, r.typed = r.whole(), ""
						if both := []ConditionKind{DomainIs, HostIs}; !slices.Contains(both, k) || !slices.Contains(both, r.Kind) {
							r.Values = nil
						}
						r.Kind = k
					})
				}},
			ui.Select[bool]{Options: []ui.Option[bool]{{Value: false, Label: locales.Is(cx), TestID: "is"}, {Value: true, Label: locales.Not(cx), TestID: "is-not"}}, Value: func() bool { return item().Not }, LabelFunc: func() string { return name() + ": " + locales.Comparison(cx) }, Style: core.Style{Width: core.Pt(96), FlexShrink: core.NoShrink}, TestID: "condition-not",
				OnChange: func(not bool) { e.change(key, func(r *conditionRow) { r.Not = not }) }},
			core.Spacer(),
			ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.Remove(cx, name()) }, TestID: "condition-remove", OnPress: func() {
				e.rows.Set(slices.DeleteFunc(slices.Clone(e.rows.GetUntracked()), func(r conditionRow) bool { return r.key == key }))
			}}),
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch k := kind.Get(); k {
			case DomainIs, HostIs:
				return e.words(cx, key, core.Untracked(cx, name), item)
			case DomainInList, HostInList:
				return e.listChoice(cx, key, name, item)
			default:
				return e.picker(cx, key, k, name, item)
			}
		}),
	}}
}

// words is the field of a kind whose values are typed.
func (e *matchEditor) words(cx *core.Scope, key int, label string, item func() conditionRow) core.Node {
	return core.VStack(core.Style{Gap: 6},
		ui.TagInput{Tags: func() []string { return item().Values }, Placeholder: "example.com", Label: label, Style: core.Style{Width: core.Pct(100)}, TestID: "condition-values", RemoveLabel: func(v string) string { return locales.Remove(cx, v) },
			OnChange:      func(tags []string) { e.change(key, func(r *conditionRow) { r.Values = cleanDomains(tags, r.Values) }) },
			OnDraftChange: func(text string) { e.change(key, func(r *conditionRow) { r.typed = text }) }},
		core.Show{When: func() bool { return e.bad(item().Condition) != "" }, Then: func(cx *core.Scope) core.Node {
			return complaint(func() string { return locales.BadDomain(cx, e.bad(item().Condition)) }, "bad-value")
		}})
}

// listChoice is the field of a kind whose value is a list.
func (e *matchEditor) listChoice(cx *core.Scope, key int, label func() string, item func() conditionRow) core.Node {
	value := func() string {
		if v := item().Values; len(v) > 0 {
			lists, _ := e.p.lists.Get()
			for _, l := range lists {
				if sameID(l.ID, v[0]) {
					return l.ID
				}
			}
			return v[0]
		}
		return ""
	}
	options := func() []ui.Option[string] {
		var out []ui.Option[string]
		lists, _ := e.p.lists.Get()
		for _, l := range lists {
			if l.Type == Domains {
				out = append(out, ui.Option[string]{Value: l.ID, Label: l.Name})
			}
		}
		// One that was deleted since, or that the lists have not loaded for.
		if v := value(); v != "" && !slices.ContainsFunc(out, func(o ui.Option[string]) bool { return o.Value == v }) {
			out = append(out, ui.Option[string]{Value: v, Label: v})
		}
		return out
	}
	return core.VStack(core.Style{Gap: 8},
		ui.Select[string]{OptionsFunc: options, Value: value, Placeholder: locales.ChooseList(cx), LabelFunc: label, Style: selectStyle, TestID: "condition-list",
			OnChange: func(id string) { e.change(key, func(r *conditionRow) { r.Values = []string{id} }) }},
		e.trouble(e.p.lists.Err))
}

// trouble says why the choices of a field are missing.
func (e *matchEditor) trouble(err func() error) core.Node {
	return core.Show{When: func() bool { return err() != nil }, Then: func(cx *core.Scope) core.Node {
		return complaint(func() string {
			if err := err(); err != nil {
				return kit.Explain(cx, err)
			}
			return ""
		}, "pick-error")
	}}
}

// choice is something a picker offers: values under a name, usually one.
type choice struct {
	label, group string
	values       []string
}

func number(id int64) string { return strconv.FormatInt(id, 10) }

// choices are what a kind can be, and why they did not load.
func (e *matchEditor) choices(cx *core.Scope, kind ConditionKind) (func() []choice, func() error) {
	switch kind {
	case ContentCategory, SecurityCategory:
		return func() []choice {
			var out []choice
			categories, _ := e.p.categories.Get()
			for _, c := range categories {
				if c.Security() != (kind == SecurityCategory) {
					continue
				}
				if len(c.Children) == 0 {
					out = append(out, choice{label: c.Name, values: []string{number(c.ID)}})
					continue
				}
				whole := choice{label: locales.AllIn(cx, c.Name), group: c.Name}
				if !c.Security() {
					whole.values = append(whole.values, number(c.ID))
				}
				for _, child := range c.Children {
					whole.values = append(whole.values, number(child.ID))
				}
				out = append(out, whole)
				for _, child := range c.Children {
					out = append(out, choice{label: child.Name, group: c.Name, values: []string{number(child.ID)}})
				}
			}
			return out
		}, e.p.categories.Err
	case Application:
		return func() []choice {
			apps, _ := e.p.apps.Get()
			out := make([]choice, len(apps.Apps))
			for i, a := range apps.Apps {
				out[i] = choice{label: a.Name, values: []string{number(a.ID)}}
			}
			return out
		}, e.p.apps.Err
	case ApplicationType:
		return func() []choice {
			apps, _ := e.p.apps.Get()
			out := make([]choice, len(apps.Types))
			for i, t := range apps.Types {
				out[i] = choice{label: t.Name, values: []string{number(t.ID)}}
			}
			return out
		}, e.p.apps.Err
	}
	return func() []choice {
		locations, _ := e.p.locations.Get()
		out := make([]choice, len(locations))
		for i, l := range locations {
			out[i] = choice{label: l.Name, values: []string{l.ID}}
		}
		return out
	}, e.p.locations.Err
}

// picker is the field of a kind whose values have names.
func (e *matchEditor) picker(cx *core.Scope, key int, kind ConditionKind, label func() string, item func() conditionRow) core.Node {
	all, failed := e.choices(cx, kind)
	name := func(v string) string { return e.p.valueText(kind, v) }
	// left are the choices that would add something.
	left := core.NewMemoFunc(cx, func() []choice {
		has := map[string]bool{}
		for _, v := range item().Values {
			has[plain(v)] = true
		}
		return slices.DeleteFunc(all(), func(c choice) bool {
			return !slices.ContainsFunc(c.values, func(v string) bool { return !has[plain(v)] })
		})
	}, nil)
	options := func() []ui.Option[string] {
		list := left.Get()
		out := make([]ui.Option[string], len(list))
		for i, c := range list {
			out[i] = ui.Option[string]{Value: strings.Join(c.values, " "), Label: c.label, Group: c.group}
		}
		return out
	}
	chip := func(cx *core.Scope, value func() string, _ func() int) core.Node {
		v := core.Untracked(cx, value)
		return core.HStack(core.Style{Gap: 2, MaxWidth: core.Pct(100), Padding: core.Edges{Left: 8, Right: 2}, MinHeight: core.Pt(26), Background: ui.ColorField, CornerRadius: ui.RadiusSmall, BorderWidth: 1, BorderColor: ui.ColorLine},
			core.Text{ContentFunc: func() string { return name(v) }, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "picked"},
			ui.IconButton{Icon: lucide.X, Size: 22, LabelFunc: func() string { return locales.Remove(cx, name(v)) }, OnPress: func() {
				e.change(key, func(r *conditionRow) {
					r.Values = slices.DeleteFunc(slices.Clone(r.Values), func(o string) bool { return o == v })
				})
			}})
	}
	return core.VStack(core.Style{Gap: 8},
		core.Show{When: func() bool { return len(item().Values) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{Gap: 6, Wrap: core.Wrap}, core.Each(func() []string { return item().Values }, func(v string) string { return v }, chip))
		}},
		core.Show{When: func() bool { return len(left.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.Select[string]{OptionsFunc: options, Searchable: true, Value: func() string { return "" }, Placeholder: locales.Pick(cx), LabelFunc: func() string { return locales.Choose(cx, label()) }, Style: core.Style{Width: core.Pt(220)}, TestID: "condition-pick",
				OnChange: func(ids string) {
					e.change(key, func(r *conditionRow) {
						r.Values = slices.Clone(r.Values)
						for _, v := range strings.Fields(ids) {
							if !slices.Contains(r.Values, v) {
								r.Values = append(r.Values, v)
							}
						}
					})
				}}
		}},
		e.trouble(failed))
}
