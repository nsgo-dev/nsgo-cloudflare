package firewall

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// What an exception leaves out, as the form asks for it.
const (
	exceptAll   = "all"
	exceptSets  = "sets"
	exceptRules = "rules"
)

// exceptionPage is the form of an exception to the managed rules, a new one when it has no ID.
type exceptionPage struct {
	*managedTab
	cx *core.Scope
	// route is this page's own, by which it goes away.
	route            *Exception
	name, expression *core.Signal[string]
	enabled          *core.Signal[bool]
	what             *core.Signal[string]
	sets             *core.Signal[[]string]
	rules            *core.Signal[map[string][]string]
	query            *core.Signal[string]
	// known are the rules of the sets that run, to choose from and to call the chosen by their names.
	known   *core.Resource[map[string][]ManagedRule]
	saving  *kit.Task
	confirm *kit.Confirm
}

func newExceptionPage(t *managedTab, cx *core.Scope, e *Exception) *exceptionPage {
	what := ""
	switch {
	case e.All:
		what = exceptAll
	case len(e.Sets) > 0:
		what = exceptSets
	case len(e.Rules) > 0:
		what = exceptRules
	}
	f := &exceptionPage{managedTab: t, cx: cx, route: e, name: core.NewSignal(cx, e.Description), expression: core.NewSignal(cx, e.Expression), enabled: core.NewSignal(cx, e.Enabled), what: core.NewSignal(cx, what),
		sets: core.NewSignalFunc(cx, e.Sets, nil), rules: core.NewSignalFunc(cx, e.Rules, nil), query: core.NewSignal(cx, ""), saving: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	needed := core.NewMemo(cx, func() bool { return f.what.Get() == exceptRules })
	f.known = core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, needed.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (map[string][]ManagedRule, error) {
		known := map[string][]ManagedRule{}
		m, err := t.client.Managed(ctx, t.ZoneID)
		if err != nil {
			return nil, err
		}
		for _, s := range m.Sets {
			if s.RuleID == "" && len(e.Rules[s.ID]) == 0 || known[s.ID] != nil {
				continue
			}
			if known[s.ID], err = t.client.RulesOf(ctx, t.ZoneID, s.ID); err != nil {
				return nil, err
			}
		}
		return known, nil
	})
	return f
}

// next is the exception as the form has it now.
func (f *exceptionPage) next() Exception {
	e := *f.route
	e.Description, e.Expression, e.Enabled = typed(f.name.Get(), e.Description), typed(f.expression.Get(), e.Expression), f.enabled.Get()
	e.All, e.Sets, e.Rules = false, nil, nil
	switch f.what.Get() {
	case exceptAll:
		e.All = true
	case exceptSets:
		e.Sets = f.sets.Get()
	case exceptRules:
		e.Rules = f.rules.Get()
	}
	// One can leave out sets and rules both, of which the form shows the first.
	if len(f.route.Sets) > 0 && len(f.route.Rules) > 0 && f.what.Get() == exceptSets {
		e.Rules = f.route.Rules
	}
	return e
}

func (f *exceptionPage) changed() bool {
	e, o := f.next(), *f.route
	return e.Description != o.Description || e.Expression != o.Expression || e.Enabled != o.Enabled || !e.SameTarget(o)
}

func (f *exceptionPage) valid() bool {
	e := f.next()
	// What an exception made elsewhere leaves out may be none of these.
	return strings.TrimSpace(e.Expression) != "" && (e.All || len(e.Sets) > 0 || len(e.Rules) > 0 || f.route.ID != "" && e.SameTarget(*f.route))
}

func (f *exceptionPage) save() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	old, next := *f.route, core.Untracked(f.cx, f.next)
	changed := locales.Changed(f.page.cx)
	var kept Exception
	f.saving.RunQuiet(f.explained(func(ctx context.Context) error {
		if old.ID == "" {
			return f.client.AddException(ctx, f.ZoneID, next)
		}
		return f.client.EditException(ctx, f.ZoneID, old.ID, func(now *Exception) error {
			ok := set(&now.Description, old.Description, next.Description) && set(&now.Expression, old.Expression, next.Expression) && set(&now.Enabled, old.Enabled, next.Enabled)
			if !next.SameTarget(old) && !next.SameTarget(*now) {
				ok = ok && now.SameTarget(old)
				now.All, now.Sets, now.Rules = next.All, next.Sets, next.Rules
			}
			if !ok {
				return errors.New(changed)
			}
			kept = *now
			return nil
		})
	}), func() {
		kit.Notify(f.page.cx, locales.Saved(f.page.cx))
		f.settle(func(m *Managed) {
			for i := range m.Exceptions {
				if m.Exceptions[i].ID == kept.ID {
					m.Exceptions[i] = kept
				}
			}
		})
		f.close()
	})
}

// close takes this page off the stack, wherever it stands in it by then.
func (f *exceptionPage) close() {
	f.nav.Remove(func(r route) bool { return r.exception == f.route })
}

// leave goes back, and asks first when that loses what was typed.
func (f *exceptionPage) leave() {
	out := func() {
		if f.saving.Unsure() {
			// Cloudflare may have saved it all the same.
			f.managed.Refetch()
		}
		f.close()
	}
	if !core.Untracked(f.cx, f.changed) {
		out()
		return
	}
	f.confirm.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, out)
}

func (f *exceptionPage) remove() {
	id, name := core.Untracked(f.cx, f.now).ID, f.route.Description
	if name == "" {
		name = locales.Unnamed(f.cx)
	}
	f.confirm.Ask(locales.DeleteTitle(f.cx, name), locales.DeleteExceptionText(f.cx), kit.DeleteLabel(f.cx), func(ctx context.Context) error {
		return f.client.DeleteException(ctx, f.ZoneID, id, f.route.ID)
	}, func() {
		kit.Notify(f.page.cx, locales.Deleted(f.page.cx))
		f.settle(func(m *Managed) {
			m.Exceptions = slices.DeleteFunc(m.Exceptions, func(e Exception) bool { return e.ID == f.route.ID })
		})
		f.close()
	})
}

func (f *exceptionPage) screen(cx *core.Scope) base.NavPage {
	title := locales.AddException(cx)
	var actions []core.Node
	if f.route.ID != "" {
		title = locales.EditException(cx)
		actions = append(actions, ui.IconButton{Icon: lucide.Trash, Label: kit.DeleteLabel(cx), OnPress: f.remove, TestID: "form-delete"})
	}
	actions = append(actions, ui.Button{Text: kit.SaveLabel(cx), Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.save, TestID: "form-save"})
	kinds := []ui.Option[string]{{Value: exceptAll, Label: locales.SkipManaged(cx)}, {Value: exceptSets, Label: locales.WholeSets(cx)}, {Value: exceptRules, Label: locales.SingleRules(cx)}}
	if core.Untracked(cx, f.what.Get) == "" && f.route.ID != "" {
		kinds = append(kinds, ui.Option[string]{Label: locales.Kept(cx)})
	}
	body := kit.Scroll(
		core.Show{When: func() bool { return f.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return kit.Explain(cx, f.saving.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "form-error"}
		}},
		kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.route.ID == "", TestID: "form-name"}),
		kit.Field{Label: locales.Expression(cx), Control: expressionEditor(cx, f.expression, locales.Expression(cx), `http.host eq "`+f.zone()+`" and starts_with(http.request.uri.path, "/api/")`, "expression", func() []string { return fields })},
		kit.Field{Label: locales.Skip(cx), Control: ui.Select[string]{Options: kinds, Value: f.what.Get, OnChange: f.what.Set, Label: locales.Skip(cx), Style: core.Style{Width: core.Pt(280)}, TestID: "except-what"}},
		core.Show{When: func() bool { return f.what.Get() == exceptSets }, Then: f.setChoices},
		core.Show{When: func() bool { return f.what.Get() == exceptRules }, Then: f.ruleChoices},
		core.HStack(core.Style{Gap: 12}, ui.Switch{Label: locales.Enabled(cx), Checked: f.enabled.Get, OnChange: f.enabled.Set, TestID: "form-enabled"}, core.Text{Content: locales.Enabled(cx), Style: ui.TypeBody}),
	)
	return kit.Page{Title: title, Body: core.Group{body, f.confirm}, Back: f.leave, Unsaved: f.changed, Actions: actions, TestID: "exception-page"}.Screen(cx)
}

// setChoices are the sets to leave out. One that is chosen and unknown stays among them by its ID.
func (f *exceptionPage) setChoices(cx *core.Scope) core.Node {
	ids := func() []string {
		var ids []string
		for _, s := range f.now().Sets {
			if !slices.Contains(ids, s.ID) {
				ids = append(ids, s.ID)
			}
		}
		for _, id := range f.route.Sets {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		return ids
	}
	return core.VStack(core.Style{Gap: 10}, core.Each(ids, func(id string) string { return id }, func(cx *core.Scope, item func() string, _ func() int) core.Node {
		id := core.Untracked(cx, item)
		return ui.Checkbox{TextFunc: func() string { return f.setName(id) }, Checked: func() bool { return slices.Contains(f.sets.Get(), id) }, TestID: "except-" + id, OnChange: func(on bool) {
			list := slices.DeleteFunc(slices.Clone(f.sets.GetUntracked()), func(o string) bool { return o == id })
			if on {
				list = append(list, id)
			}
			f.sets.Set(list)
		}}
	}))
}

// pick is a rule of a set.
type pick struct {
	set  string
	rule ManagedRule
}

// maxFound is how many rules a search offers at once. More of them ask for a longer search.
const maxFound = 8

func (f *exceptionPage) choose(p pick, on bool) {
	rules := maps.Clone(f.rules.GetUntracked())
	if rules == nil {
		rules = map[string][]string{}
	}
	list := slices.DeleteFunc(slices.Clone(rules[p.set]), func(id string) bool { return id == p.rule.ID })
	if on {
		list = append(list, p.rule.ID)
	}
	rules[p.set] = list
	if len(list) == 0 {
		delete(rules, p.set)
	}
	f.rules.Set(rules)
}

// ruleChoices are the single rules to leave out, and a search for more.
func (f *exceptionPage) ruleChoices(cx *core.Scope) core.Node {
	known := func() map[string][]ManagedRule { k, _ := f.known.Get(); return k }
	chosen := func() []pick {
		var list []pick
		for _, set := range slices.Sorted(maps.Keys(f.rules.Get())) {
			for _, id := range f.rules.Get()[set] {
				p := pick{set, ManagedRule{ID: id, Description: id}}
				if i := slices.IndexFunc(known()[set], func(r ManagedRule) bool { return r.ID == id }); i >= 0 {
					p.rule = known()[set][i]
				}
				list = append(list, p)
			}
		}
		return list
	}
	found := func() []pick {
		q := strings.TrimSpace(f.query.Get())
		if q == "" {
			return nil
		}
		var list []pick
		for _, s := range f.now().Sets {
			for _, r := range known()[s.ID] {
				if len(list) < maxFound && !slices.Contains(f.rules.Get()[s.ID], r.ID) && kit.Matches(q, append([]string{r.Description, r.ID}, r.Tags...)...) && !slices.ContainsFunc(list, func(p pick) bool { return p.set == s.ID && p.rule.ID == r.ID }) {
					list = append(list, pick{s.ID, r})
				}
			}
		}
		return list
	}
	key := func(p pick) string { return p.set + " " + p.rule.ID }
	return core.VStack(core.Style{Gap: 12},
		core.Show{When: func() bool { return len(f.rules.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{TestID: "excepted", Children: []core.Node{core.Each(chosen, key, func(cx *core.Scope, item func() pick, _ func() int) core.Node {
				name := func() string { return item().rule.Description }
				return ui.FormRow{TitleFunc: name, DetailFunc: func() string { return f.setName(item().set) }, TestID: "excepted-" + core.Untracked(cx, item).rule.ID,
					Control: ui.IconButton{Icon: lucide.X, LabelFunc: func() string { return locales.RemoveRule(cx, name()) }, OnPress: func() { f.choose(core.Untracked(cx, item), false) }, TestID: "except-remove"}}
			})}}
		}},
		kit.Search(cx, f.query, locales.SearchManaged(cx)),
		core.Show{When: func() bool { return f.known.Err() != nil }, Then: func(cx *core.Scope) core.Node { return kit.Failure(cx, f.known.Err, f.known.Refetch) }},
		core.Show{When: func() bool { return strings.TrimSpace(f.query.Get()) != "" && f.known.Err() == nil }, Then: func(cx *core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				if len(found()) > 0 {
					return ui.FormSection{TestID: "found", Children: []core.Node{core.Each(found, key, func(cx *core.Scope, item func() pick, _ func() int) core.Node {
						set := func() string { return f.setName(item().set) }
						return kit.Row(ui.FormRow{TitleFunc: func() string { return item().rule.Description }, DetailFunc: set, Icon: lucide.Plus, TestID: "found-" + core.Untracked(cx, item).rule.ID, OnPress: func() { f.choose(core.Untracked(cx, item), true) }})
					})}}
				}
				if f.known.Loading() {
					return ui.Spinner{}
				}
				return core.Text{Content: locales.NoMatch(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "none-found"}
			})
		}})
}
