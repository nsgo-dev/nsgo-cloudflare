package access

import (
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// kinds are the rules the editor makes, in the order it offers them.
var kinds = []string{Email, EmailDomain, Everyone, IP, Country, InGroup, LoggedInWith, InGitHub, InWorkspace, OnEmailList, OnIPList, WithPosture, WithToken, AnyToken}

// ruleRow is a line of the editor: a kind with all its values, each of which is a rule of its own, or a rule the editor does not know.
type ruleRow struct {
	key  int
	kind string
	// method is the login method of a kind that is about one, empty until it is chosen.
	method string
	values []string
	// typed is the value being typed, which is not among values yet.
	typed string
	other *Rule
}

// whole is the row with the value being typed, which saving takes along.
func (r ruleRow) whole() ruleRow {
	if r.typed != "" {
		r.values = cleanValues(r.kind, append(slices.Clone(r.values), r.typed), r.values)
	}
	return r
}

// single reports whether a kind has no value.
func single(kind string) bool { return valueName[kind] == "" }

// rulesPart is one of the three lists of rules.
type rulesPart struct {
	editor *rulesEditor
	name   string
	old    []Rule
	rows   *core.Signal[[]ruleRow]
}

// rulesEditor edits who a policy or a group is about.
type rulesEditor struct {
	p *page
	// self is the group the rules belong to, which cannot be in itself.
	self                      string
	keys                      int
	include, require, exclude *rulesPart
}

func newRulesEditor(p *page, cx *core.Scope, r Rules, self string) *rulesEditor {
	e := &rulesEditor{p: p, self: self}
	part := func(name string, list []Rule) *rulesPart {
		var rows []ruleRow
		for _, r := range list {
			if !r.Known() {
				rows = append(rows, ruleRow{key: e.key(), kind: r.Kind, other: &r})
				continue
			}
			i := slices.IndexFunc(rows, func(row ruleRow) bool { return row.other == nil && row.kind == r.Kind && row.method == r.Method })
			if i < 0 {
				rows, i = append(rows, ruleRow{key: e.key(), kind: r.Kind, method: r.Method}), len(rows)
			}
			if !single(r.Kind) {
				rows[i].values = append(rows[i].values, r.Value)
			}
		}
		return &rulesPart{editor: e, name: name, old: list, rows: core.NewSignalFunc(cx, rows, nil)}
	}
	e.include, e.require, e.exclude = part("include", r.Include), part("require", r.Require), part("exclude", r.Exclude)
	return e
}

func (e *rulesEditor) key() int {
	e.keys++
	return e.keys
}

// rules are what the rows say, the ones that were there as they came.
func (p *rulesPart) rules() []Rule {
	var list []Rule
	add := func(r Rule) {
		if i := slices.IndexFunc(p.old, func(o Rule) bool { return same(o, r) }); i >= 0 {
			r = p.old[i]
		}
		list = append(list, r)
	}
	for _, row := range p.rows.Get() {
		row = row.whole()
		switch {
		case row.other != nil:
			list = append(list, *row.other)
		case single(row.kind):
			add(NewRule(row.kind, ""))
		}
		for _, v := range row.values {
			add(p.editor.rule(row, v))
		}
	}
	return list
}

func (e *rulesEditor) rules() Rules {
	return Rules{Include: e.include.rules(), Require: e.require.rules(), Exclude: e.exclude.rules()}
}

// same reports whether a and b say the same.
func same(a, b Rule) bool { return a.Kind == b.Kind && a.Value == b.Value && a.Method == b.Method }

// rule is the one row makes of value.
func (e *rulesEditor) rule(row ruleRow, value string) Rule {
	return Rule{Kind: row.kind, Value: value, Method: e.method(row)}
}

// method is the login method row is about, the account's first of the type unless another was chosen.
func (e *rulesEditor) method(row ruleRow) string {
	if list := e.p.methodsFor(row.kind); row.method == "" && len(list) > 0 {
		return list[0]
	}
	return row.method
}

// valid reports whether every row says something Cloudflare can take, and somebody is included.
func (e *rulesEditor) valid() bool {
	for _, p := range []*rulesPart{e.include, e.require, e.exclude} {
		for _, row := range p.rows.Get() {
			if row = row.whole(); row.other == nil && !single(row.kind) && len(row.values) == 0 || p.bad(row) != "" {
				return false
			}
		}
	}
	return len(e.include.rows.Get()) > 0
}

// bad is the first value of row Cloudflare would refuse, but for those that were there.
func (p *rulesPart) bad(row ruleRow) string {
	for _, v := range row.values {
		if r := p.editor.rule(row, v); !r.Valid() && !slices.ContainsFunc(p.old, func(o Rule) bool { return same(o, r) }) {
			return v
		}
	}
	return ""
}

// sameRules reports whether a and b say the same, in whatever order.
func sameRules(a, b []Rule) bool {
	words := func(list []Rule) []string {
		out := make([]string, len(list))
		for i, r := range list {
			out[i] = r.Kind + " " + r.Method + " " + r.Value
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	return slices.Equal(words(a), words(b))
}

func (r Rules) same(o Rules) bool {
	return sameRules(r.Include, o.Include) && sameRules(r.Require, o.Require) && sameRules(r.Exclude, o.Exclude)
}

// merge puts into now what a form changed from old to next, and reports false when the same list was changed elsewhere too.
func (now *Rules) merge(old, next Rules) bool {
	one := func(now *[]Rule, old, next []Rule) bool {
		if sameRules(next, old) || sameRules(next, *now) {
			return true
		}
		if !sameRules(*now, old) {
			return false
		}
		*now = next
		return true
	}
	return one(&now.Include, old.Include, next.Include) && one(&now.Require, old.Require, next.Require) && one(&now.Exclude, old.Exclude, next.Exclude)
}

func (p *rulesPart) change(key int, do func(*ruleRow)) {
	rows := slices.Clone(p.rows.GetUntracked())
	if i := slices.IndexFunc(rows, func(r ruleRow) bool { return r.key == key }); i >= 0 {
		do(&rows[i])
		p.rows.Set(rows)
	}
}

// Render implements core.Node.
func (e *rulesEditor) Render(cx *core.Scope) core.Node {
	return core.VStack(core.Style{Gap: 20}, e.part(cx, e.include, locales.IncludeAny(cx)), e.part(cx, e.require, locales.RequireAll(cx)), e.part(cx, e.exclude, locales.ExcludeAny(cx)))
}

func (e *rulesEditor) part(cx *core.Scope, p *rulesPart, title string) core.Node {
	return kit.Field{Label: title, Control: core.VStack(core.Style{Gap: 8},
		core.Show{When: func() bool { return len(p.rows.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.VStack(core.Style{Gap: 8}, core.Each(p.rows.Get, func(r ruleRow) int { return r.key }, func(cx *core.Scope, item func() ruleRow, index func() int) core.Node {
				return e.row(cx, p, title, item, index)
			}))
		}},
		ui.Button{Text: locales.AddRule(cx), Label: locales.AddRuleTo(cx, title), Icon: lucide.Plus, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, TestID: p.name + "-add", Style: core.Style{AlignSelf: core.AlignStart}, OnPress: func() {
			rows := p.rows.GetUntracked()
			// A kind that is there takes more values, so another row is about another kind.
			kind := kinds[0]
			for _, k := range kinds {
				if !slices.ContainsFunc(rows, func(r ruleRow) bool { return r.kind == k }) {
					kind = k
					break
				}
			}
			p.rows.Set(append(slices.Clone(rows), ruleRow{key: e.key(), kind: kind}))
		}})}
}

func (e *rulesEditor) row(cx *core.Scope, p *rulesPart, title string, item func() ruleRow, index func() int) core.Node {
	first := core.Untracked(cx, item)
	key := first.key
	// name tells the rows of one kind apart for a screen reader.
	name := func() string {
		kind, same := item().kind, 0
		for _, r := range p.rows.Get() {
			if r.kind == kind {
				same++
			}
			if r.key == key {
				break
			}
		}
		text := kindText(cx, kind)
		if same > 1 {
			text += " " + kit.Count(cx, float64(same))
		}
		return text
	}
	remove := ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return title + ": " + locales.Remove(cx, name()) }, TestID: p.name + "-remove", OnPress: func() {
		p.rows.Set(slices.DeleteFunc(slices.Clone(p.rows.GetUntracked()), func(r ruleRow) bool { return r.key == key }))
	}}
	box := core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusControl, Padding: core.All(10), Gap: 8}
	if first.other != nil {
		return core.View{TestID: p.name + "-rule", Style: box, Children: []core.Node{core.HStack(core.Style{Gap: 8},
			core.VStack(core.Style{Gap: 2, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				core.Text{Content: kindText(cx, first.kind), Style: ui.TypeLabel},
				core.Text{ContentFunc: func() string { return e.p.valueText(cx, *first.other) }, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "other-rule"}),
			remove)}}
	}
	options := make([]ui.Option[string], len(kinds))
	for i, k := range kinds {
		options[i] = ui.Option[string]{Value: k, Label: kindText(cx, k), TestID: "kind-" + k}
	}
	kind := core.NewMemo(cx, func() string { return item().kind })
	return core.View{TestID: p.name + "-rule", Style: box, Children: []core.Node{
		core.HStack(core.Style{Gap: 8, JustifyContent: core.JustifySpaceBetween},
			ui.Select[string]{Options: options, Value: kind.Get, LabelFunc: func() string { return title + ": " + locales.RuleKind(cx, kit.Count(cx, float64(index()+1))) }, Style: core.Style{Width: core.Pt(220), FlexShrink: core.Shrink(1)}, TestID: p.name + "-kind",
				OnChange: func(k string) {
					p.change(key, func(r *ruleRow) { r.kind, r.method, r.values, r.typed = k, "", nil, "" })
				}},
			remove),
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch k := kind.Get(); k {
			case Everyone, AnyToken:
				return core.Group{}
			case InGroup:
				return e.picker(cx, p, title, name, key, k, item, e.p.groups.Err, func() []string {
					return ids(e.p.groups, func(g Group) string { return g.ID }, e.self)
				})
			case OnEmailList, OnIPList:
				return e.picker(cx, p, title, name, key, k, item, e.p.lists.Err, func() []string {
					return ids(e.p.lists, func(l List) string {
						if l.Type != listType[k] {
							return ""
						}
						return l.ID
					}, "")
				})
			case WithPosture:
				return e.picker(cx, p, title, name, key, k, item, e.p.postures.Err, func() []string { return ids(e.p.postures, func(o Posture) string { return o.ID }, "") })
			case InGitHub, InWorkspace:
				return core.VStack(core.Style{Gap: 8}, e.methodField(cx, p, title, name, key, k, item), e.words(cx, p, title, name, key, k, item))
			case WithToken:
				return e.picker(cx, p, title, name, key, k, item, e.p.tokens.Err, func() []string { return ids(e.p.tokens, func(t ServiceToken) string { return t.ID }, "") })
			case LoggedInWith:
				return e.picker(cx, p, title, name, key, k, item, e.p.methods.Err, func() []string { return ids(e.p.methods, func(m LoginMethod) string { return m.ID }, "") })
			default:
				return e.words(cx, p, title, name, key, k, item)
			}
		}),
	}}
}

// methodField chooses the login method of a kind that is about one, where there is a choice.
func (e *rulesEditor) methodField(cx *core.Scope, p *rulesPart, title string, name func() string, key int, kind string, item func() ruleRow) core.Node {
	now := func() string { return e.method(item()) }
	options := func() []ui.Option[string] {
		list := e.p.methodsFor(kind)
		// A method that was deleted since stays a choice.
		if id := now(); id != "" && !slices.Contains(list, id) {
			list = append(list, id)
		}
		var out []ui.Option[string]
		for _, id := range list {
			out = append(out, ui.Option[string]{Value: id, Label: e.p.nameOf(cx, LoggedInWith, id)})
		}
		return out
	}
	return core.Group{
		core.Show{When: func() bool { return len(options()) > 1 }, Then: func(cx *core.Scope) core.Node {
			return ui.Select[string]{OptionsFunc: options, Value: now, LabelFunc: func() string { return title + ": " + name() + ": " + locales.Method(cx) }, Style: core.Style{Width: core.Pt(220), FlexShrink: core.Shrink(1)}, TestID: p.name + "-method",
				OnChange: func(id string) { p.change(key, func(r *ruleRow) { r.method = id }) }}
		}},
		core.Show{When: func() bool { return now() == "" && !e.p.methods.Loading() }, Then: func(cx *core.Scope) core.Node {
			return complaint(func() string {
				if err := e.p.methods.Err(); err != nil {
					return kit.Explain(cx, err)
				}
				return locales.NoMethodFor(cx, methodType(cx, methodOf[kind]))
			}, "no-method")
		}},
	}
}

func ids[T any](r *core.Resource[[]T], id func(T) string, but string) []string {
	list, _ := r.Get()
	var out []string
	for _, item := range list {
		if i := id(item); i != but {
			out = append(out, i)
		}
	}
	return out
}

// cleanValue is a value as typed or pasted, as Cloudflare writes it.
func cleanValue(kind, text string) string {
	text = strings.TrimSpace(input.Narrow(text))
	switch kind {
	case Email, InWorkspace:
		return strings.ToLower(text)
	case InGitHub:
		return strings.Trim(text, "/")
	case EmailDomain:
		return input.Host(strings.TrimPrefix(text, "@"))
	case Country:
		return strings.ToUpper(text)
	}
	return text
}

func cleanValues(kind string, tags, before []string) []string {
	return cleaned(tags, before, func(v string) string { return cleanValue(kind, v) })
}

// words is the field of a kind whose values are typed.
func (e *rulesEditor) words(cx *core.Scope, p *rulesPart, title string, name func() string, key int, kind string, item func() ruleRow) core.Node {
	hints := map[string]string{Email: "ana@example.com", EmailDomain: "example.com", IP: "203.0.113.0/24", Country: "DE, FR", InGitHub: "acme, acme/platform", InWorkspace: "staff@example.com"}
	return core.VStack(core.Style{Gap: 6},
		ui.TagInput{Tags: func() []string { return item().values }, Placeholder: hints[kind], Label: title + ": " + core.Untracked(cx, name), Style: core.Style{Width: core.Pct(100)}, TestID: p.name + "-values", RemoveLabel: func(v string) string { return locales.Remove(cx, v) },
			OnChange: func(tags []string) {
				p.change(key, func(r *ruleRow) {
					r.values = cleanValues(kind, tags, r.values)
				})
			}, OnDraftChange: func(text string) { p.change(key, func(r *ruleRow) { r.typed = text }) }},
		core.Show{When: func() bool { return p.bad(item()) != "" && (methodOf[kind] == "" || e.method(item()) != "") }, Then: func(cx *core.Scope) core.Node {
			return complaint(func() string {
				v := p.bad(item())
				switch kind {
				case Email, InWorkspace:
					return locales.BadEmail(cx, v)
				case InGitHub:
					return locales.BadGithub(cx, v)
				case EmailDomain:
					return locales.BadDomain(cx, v)
				case IP:
					return locales.BadIp(cx, v)
				}
				return locales.BadCountry(cx, v)
			}, "bad-value")
		}})
}

// picker is the field of a kind whose values are other things of the account, by name.
func (e *rulesEditor) picker(cx *core.Scope, p *rulesPart, title string, row func() string, key int, kind string, item func() ruleRow, failed func() error, all func() []string) core.Node {
	name := func(id string) string { return e.p.nameOf(cx, kind, id) }
	options := func() []ui.Option[string] {
		var list []ui.Option[string]
		for _, id := range all() {
			if !slices.Contains(item().values, id) {
				list = append(list, ui.Option[string]{Value: id, Label: name(id)})
			}
		}
		return list
	}
	chip := func(cx *core.Scope, item func() string, _ func() int) core.Node {
		id := core.Untracked(cx, item)
		return core.HStack(core.Style{Gap: 2, MaxWidth: core.Pct(100), Padding: core.Edges{Left: 8, Right: 2}, MinHeight: core.Pt(26), Background: ui.ColorField, CornerRadius: ui.RadiusSmall, BorderWidth: 1, BorderColor: ui.ColorLine},
			core.Text{ContentFunc: func() string { return name(id) }, MaxLines: 1, Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}), TestID: "picked"},
			ui.IconButton{Icon: lucide.X, Size: 22, LabelFunc: func() string { return locales.Remove(cx, name(id)) }, OnPress: func() {
				p.change(key, func(r *ruleRow) {
					r.values = slices.DeleteFunc(slices.Clone(r.values), func(v string) bool { return v == id })
				})
			}})
	}
	return core.VStack(core.Style{Gap: 8},
		core.Show{When: func() bool { return len(item().values) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{Gap: 6, Wrap: core.Wrap}, core.Each(func() []string { return item().values }, func(id string) string { return id }, chip))
		}},
		core.Show{When: func() bool { return len(options()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.Select[string]{OptionsFunc: options, Value: func() string { return "" }, Placeholder: locales.Pick(cx), LabelFunc: func() string { return title + ": " + row() + ": " + locales.Pick(cx) }, Style: core.Style{Width: core.Pt(220)}, TestID: p.name + "-pick",
				OnChange: func(id string) { p.change(key, func(r *ruleRow) { r.values = append(slices.Clone(r.values), id) }) }}
		}},
		core.Show{When: func() bool { return failed() != nil }, Then: func(cx *core.Scope) core.Node {
			return complaint(func() string {
				if err := failed(); err != nil {
					return kit.Explain(cx, err)
				}
				return ""
			}, "pick-error")
		}})
}
