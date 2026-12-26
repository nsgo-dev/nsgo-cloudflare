package flagship

import (
	"cmp"
	"context"
	"maps"
	"reflect"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/flagship/locales"
)

// The tabs of a flag's page.
const (
	tabFlag    = "flag"
	tabTry     = "try"
	tabHistory = "history"
)

// detail is a flag's page and what its tabs keep while another shows.
type detail struct {
	*flags
	cx  *core.Scope
	key string
	res *core.Resource[Flag]
	// flag is what res has, and tells only of a flag that differs: the page loads what the list knew already, and an open menu or a field in use is not built anew for the same.
	flag   *core.Memo[Flag]
	tab    *core.Signal[string]
	rule   *ruleForm
	dialog *flagForm
	past   *history

	// typed is what the fields of a trial hold, by attribute.
	typed *core.Signal[map[string]string]
	trial *kit.Task
	came  *core.Signal[*Evaluation]
}

func newDetail(f *flags, cx *core.Scope, o Flag) *detail {
	d := &detail{flags: f, cx: cx, key: o.Key, tab: core.NewSignal(cx, tabFlag), typed: core.NewSignalFunc(cx, map[string]string{}, nil), trial: kit.NewTask(cx), came: core.NewSignal[*Evaluation](cx, nil)}
	d.res = core.NewResourceWithValue(cx, o, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Flag, error) {
		return f.client.Flag(ctx, f.AccountID, f.id, d.key)
	})
	d.flag = core.NewMemoFunc(cx, func() Flag { o, _ := d.res.Get(); return o }, func(a, b Flag) bool { return reflect.DeepEqual(a, b) })
	d.rule, d.dialog, d.past = newRuleForm(d), newFlagForm(f, cx), newHistory(d)
	return d
}

func (d *detail) now() Flag { return d.flag.Get() }

// settle shows now, which a change answered with, here and in the list, and says that it is saved.
func (d *detail) settle(now Flag) {
	d.put(now)
	kit.Settle(d.cx, d.res, now)
	kit.Notify(d.cx, locales.Saved(d.cx))
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	option := func(tab, label string) ui.Option[string] {
		return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab}
	}
	options := []ui.Option[string]{option(tabFlag, locales.Flag(cx))}
	// Cloudflare's API takes an evaluation as a POST, which a read-only session does not send.
	if !kit.ReadOnlyKey.Use(cx) {
		options = append(options, option(tabTry, locales.Try(cx)))
	}
	options = append(options, option(tabHistory, locales.History(cx)))
	tabs := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: d.tab.Get, OnChange: d.tab.Set, Label: d.key, TestID: "flag-tabs", Options: options}
	edit := ui.Button{Text: locales.EditShort(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: func() {
		d.dialog.open(core.Untracked(cx, d.now), func() { d.res.Refetch(); d.list.Refetch() }, d.settle)
	}}
	body := core.VStack(ui.FillRest, kit.Strip(cx, tabs), core.Dynamic(func(cx *core.Scope) core.Node {
		switch d.tab.Get() {
		case tabTry:
			return d.try(cx)
		case tabHistory:
			return d.past.view(cx)
		}
		return kit.Async[Flag]{Resource: d.res, Then: func(cx *core.Scope, _ func() Flag) core.Node { return d.overview(cx, d.now) }}
	}))
	refresh := func() {
		d.res.Refetch()
		if d.tab.GetUntracked() == tabHistory {
			d.past.first.Refetch()
		}
	}
	return kit.Page{Title: d.key, Back: func() { d.nav.Pop(1) }, TestID: "flag-page", Body: core.Group{body, d.rule, d.dialog},
		Actions: []core.Node{kit.Refresh(cx, func() bool { return d.res.Loading() || d.past.first.Loading() }, refresh), d.menu(cx), edit}}.Screen(cx)
}

func (d *detail) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return kit.More(open, locales.More(cx), kit.InDashboard(cx, kit.DashFlagship.In(d.AccountID)),
		ui.MenuItem{Text: locales.DeleteFlag(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-flag", OnSelect: func() {
			d.confirm.Ask(locales.DeleteTitle(d.cx, d.key), locales.DeleteFlagText(d.cx), kit.DeleteLabel(d.cx), func(ctx context.Context) error { return d.client.DeleteFlag(ctx, d.AccountID, d.id, d.key) }, func() {
				kit.Notify(d.page.cx, locales.FlagDeleted(d.page.cx))
				d.list.Refetch()
				d.nav.Remove(func(r route) bool { return r.flags == d.flags && r.flag != nil && r.flag.Key == d.key })
			})
		}})
}

func (d *detail) overview(cx *core.Scope, get func() Flag) core.Node {
	variations := core.Dynamic(func(cx *core.Scope) core.Node {
		o := get()
		rows := make([]core.Node, len(o.Variations))
		for i, v := range o.Variations {
			row := ui.FormRow{Title: v.Name, TestID: "variant-" + v.Name, Value: func() string { return fieldText(o.Type, v.Value) }}
			if o.Type == JSON || o.Type == String {
				row.Value, row.Below = nil, core.Text{Content: cmp.Or(fieldText(o.Type, v.Value), "–"), Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}
			}
			if v.Name == o.Default {
				row.Title = locales.IsDefault(cx, v.Name)
			}
			rows[i] = row
		}
		return ui.FormSection{Title: locales.Variations(cx), Children: rows}
	})
	return kit.Scroll(
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Enabled(cx), Control: ui.Switch{Label: locales.Enabled(cx), Checked: func() bool { return get().Enabled }, Disabled: d.task.Busy, TestID: "enabled", OnChange: d.turnHere}},
			ui.FormRow{Title: locales.Type(cx), Value: func() string { return typeText(cx, get().Type) }},
			core.Show{When: func() bool { return get().Description != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.Description(cx), DetailFunc: func() string { return get().Description }}
			}},
		}},
		variations,
		core.Dynamic(func(cx *core.Scope) core.Node { return d.rulesSection(cx, get()) }),
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Changed(cx), Value: func() string { return kit.Time(cx, get().Updated) }},
			ui.FormRow{Title: locales.ChangedBy(cx), Value: func() string { return cmp.Or(get().UpdatedBy, "–") }},
		}})
}

// turnHere switches the page's flag on or off.
func (d *detail) turnHere(on bool) {
	if core.Untracked(d.cx, d.task.Busy) {
		return
	}
	o := core.Untracked(d.cx, d.now)
	o.Enabled = on
	d.res.Mutate(o)
	d.turn(d.key, on, func(now Flag) { kit.Settle(d.cx, d.res, now) }, d.res.Refetch)
}

// rulesSection lists the rules in the order they are tried in, and what comes to those none is for.
func (d *detail) rulesSection(cx *core.Scope, o Flag) core.Node {
	readOnly := kit.ReadOnlyKey.Use(cx)
	var rows []core.Node
	for i, r := range o.Rules {
		row := ui.FormRow{Title: strconv.Itoa(i+1) + ". " + whoText(cx, r), Detail: serveText(cx, r), TestID: "rule"}
		if !readOnly {
			row.Control = d.ruleMenu(cx, o, i)
		}
		rows = append(rows, row)
	}
	rest := locales.EveryoneElse(cx)
	if len(o.Rules) == 0 {
		rest = locales.Everyone(cx)
	}
	rows = append(rows, ui.FormRow{Title: rest, Detail: locales.ServesAll(cx, o.Default), TestID: "rest"})
	if !readOnly {
		rows = append(rows, ui.FormRow{Icon: lucide.Plus, Title: locales.AddRule(cx), TestID: "rule-add", OnPress: func() { d.rule.open(o, -1) }})
	}
	s := ui.FormSection{Title: locales.Rules(cx), Children: rows}
	if !o.Enabled && len(o.Rules) > 0 {
		s.Footer = locales.OffNote(cx, o.Default)
	}
	return s
}

func (d *detail) ruleMenu(cx *core.Scope, o Flag, i int) core.Node {
	open := core.NewSignal(cx, false)
	label := locales.MoreForRule(cx, i+1)
	move := func(by int) func() {
		return func() {
			d.rework(o, func(rules []Rule) []Rule {
				rules[i], rules[i+by] = rules[i+by], rules[i]
				return rules
			})
		}
	}
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: label, TestID: "rule-menu", Placement: core.PlaceBottom, Align: core.AlignEnd,
		Trigger: ui.Button{Icon: lucide.Ellipsis, Label: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall},
		Children: []core.Node{
			ui.MenuItem{Text: locales.EditShort(cx), Icon: lucide.Pencil, TestID: "rule-edit", OnSelect: func() { d.rule.open(o, i) }},
			ui.MenuItem{Text: locales.MoveUp(cx), Icon: lucide.ArrowUp, TestID: "rule-up", Disabled: func() bool { return i == 0 || d.task.Busy() }, OnSelect: move(-1)},
			ui.MenuItem{Text: locales.MoveDown(cx), Icon: lucide.ArrowDown, TestID: "rule-down", Disabled: func() bool { return i == len(o.Rules)-1 || d.task.Busy() }, OnSelect: move(1)},
			ui.MenuSeparator{},
			ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "rule-delete", OnSelect: func() {
				var now Flag
				save := d.edit(o, locales.ChangedElsewhere(d.cx), func(rules []Rule) []Rule { return slices.Delete(rules, i, i+1) })
				d.confirm.Ask(locales.DeleteRuleTitle(d.cx, i+1), locales.DeleteRuleText(d.cx, whoText(d.cx, o.Rules[i])), kit.DeleteLabel(d.cx), func(ctx context.Context) (err error) {
					now, err = save(ctx)
					return err
				}, func() { d.settle(now) })
			}},
		}}
}

// rework saves the rules of shown as change makes them.
func (d *detail) rework(shown Flag, change func(rules []Rule) []Rule) {
	var now Flag
	save := d.edit(shown, locales.ChangedElsewhere(d.cx), change)
	d.task.Run(func(ctx context.Context) (err error) {
		if now, err = save(ctx); err != nil {
			d.cx.Post(d.res.Refetch)
		}
		return err
	}, func() { d.settle(now) })
}

func reasonText(cx *core.Scope, r Reason) string {
	switch r {
	case Static:
		return locales.ReasonStatic(cx)
	case Matched:
		return locales.ReasonMatched(cx)
	case Split:
		return locales.ReasonSplit(cx)
	case Fallback:
		return locales.ReasonDefault(cx)
	case Disabled:
		return locales.ReasonDisabled(cx)
	}
	return string(r)
}

// try asks Cloudflare what the flag comes to for the attributes typed, those that its rules look at.
func (d *detail) try(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		names, lists := d.now().Attributes()
		names = slices.DeleteFunc(names, func(n string) bool { return n == TargetingKey })
		names = append([]string{TargetingKey}, names...)
		var fields []core.Node
		for _, name := range names {
			in := ui.Input{Value: func() string { return d.typed.Get()[name] }, Label: name, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "try-" + name, OnChange: func(s string) {
				all := maps.Clone(d.typed.GetUntracked())
				all[name] = s
				d.typed.Set(all)
			}}
			op := Equals
			if lists[name] {
				op, in.Placeholder = In, "a, b, c"
			}
			note := func() string { return readAs(cx, op, d.typed.Get()[name]) }
			fields = append(fields, kit.Field{Label: name, Control: core.VStack(core.Style{Gap: 6}, in, core.Show{When: func() bool { return note() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: note, Style: muted}
			}})})
		}
		run := func() {
			values := map[string]any{}
			for _, name := range names {
				op := Equals
				if lists[name] {
					op = In
				}
				if v, ok := ParseValue(op, d.typed.GetUntracked()[name]); ok {
					values[name] = v
				}
			}
			var e Evaluation
			d.came.Set(nil)
			d.trial.RunQuiet(func(ctx context.Context) (err error) {
				e, err = d.client.Evaluate(ctx, d.AccountID, d.id, d.key, values)
				return err
			}, func() { d.came.Set(&e) })
		}
		return kit.Scroll(
			core.VStack(core.Style{Gap: 14, Padding: core.Symmetric(0, kit.Gutter), MaxWidth: core.Pt(480)}, append(fields,
				ui.Button{Text: locales.Evaluate(cx), Variant: ui.ButtonPrimary, Busy: d.trial.Busy, TestID: "evaluate", Style: core.Style{AlignSelf: core.AlignStart}, OnPress: run},
				kit.Trouble(cx, d.trial.Err, run))...),
			core.Show{When: func() bool { return d.came.Get() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node {
					e := *d.came.Get()
					return ui.FormSection{TestID: "outcome", Footer: locales.DelayNote(cx), Children: []core.Node{
						ui.FormRow{Title: locales.Variation(cx), TestID: "outcome-variant", Value: func() string { return cmp.Or(e.Variant, "–") }},
						ui.FormRow{Title: locales.Reason(cx), TestID: "outcome-reason", Value: func() string { return reasonText(cx, e.Reason) }},
						ui.FormRow{Title: locales.Value(cx), Below: core.Text{Content: e.Value, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "outcome-value"}},
					}}
				})
			}})
	})
}
