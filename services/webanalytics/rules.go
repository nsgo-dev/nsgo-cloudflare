package webanalytics

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/webanalytics/locales"
)

// ruleForm is the dialog that adds a rule, or edits old when it has an ID. paths has one on each line.
type ruleForm struct {
	open            *core.Signal[bool]
	old             *core.Signal[Rule]
	host, paths     *core.Signal[string]
	exclude, paused *core.Signal[bool]
}

func newRuleForm(cx *core.Scope) ruleForm {
	return ruleForm{open: core.NewSignal(cx, false), old: core.NewSignalFunc(cx, Rule{}, nil), host: core.NewSignal(cx, ""), paths: core.NewSignal(cx, ""), exclude: core.NewSignal(cx, false), paused: core.NewSignal(cx, false)}
}

// ruleSection lists the site's rules. Which of two that match counts is Cloudflare's to say, so they keep its order.
func (d *detail) ruleSection(cx *core.Scope) core.Node {
	return kit.Async[[]Rule]{Resource: d.rules, Then: func(cx *core.Scope, get func() []Rule) core.Node {
		return ui.FormSection{Title: locales.Rules(cx), TestID: "rules", Children: []core.Node{
			core.Each(get, func(r Rule) string { return r.ID }, func(cx *core.Scope, item func() Rule, _ func() int) core.Node {
				state := func() string { return ruleText(cx, item()) }
				return kit.Row(ui.FormRow{TitleFunc: func() string { return item().Host }, DetailFunc: func() string { return strings.Join(item().Paths, ", ") }, Value: state, TestID: "rule-" + item().ID,
					OnPress: func() { d.editRule(core.Untracked(cx, item)) }})
			}),
			ui.FormRow{Title: locales.AddRule(cx), Variant: ui.FormRowAccent, TestID: "add-rule", OnPress: func() {
				d.editRule(Rule{Host: core.Untracked(cx, d.now).Name, Paths: []string{"*"}})
			}},
		}}
	}}
}

func ruleText(cx *core.Scope, r Rule) string {
	switch {
	case r.Paused:
		return locales.Paused(cx)
	case r.Exclude:
		return locales.NotCounted(cx)
	}
	return locales.Counted(cx)
}

// editRule opens the dialog on r, a new rule when it has no ID.
func (d *detail) editRule(r Rule) {
	f := &d.rule
	f.host.Set(r.Host)
	f.paths.Set(strings.Join(r.Paths, "\n"))
	f.exclude.Set(r.Exclude)
	f.paused.Set(r.Paused)
	f.old.Set(r)
	f.open.Set(true)
}

// result is the rule the fields describe.
func (f *ruleForm) result() Rule {
	r := f.old.Get()
	// Left alone, the name stays as Cloudflare has it.
	if host := f.host.Get(); host != r.Host {
		r.Host = input.Host(host)
	}
	r.Paths = nil
	for line := range strings.Lines(f.paths.Get()) {
		if path := strings.TrimSpace(line); path != "" && !slices.Contains(r.Paths, path) {
			r.Paths = append(r.Paths, path)
		}
	}
	r.Exclude, r.Paused = f.exclude.Get(), f.paused.Get()
	return r
}

func (d *detail) ruleDialog(cx *core.Scope) core.Node {
	if d.rules == nil {
		return core.Group{}
	}
	f := &d.rule
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.old.Get()
		title := locales.EditRule(cx)
		if old.ID == "" {
			title = locales.AddRule(cx)
		}
		var saved Rule
		form := kit.Form{Open: f.open, Title: title, TestID: "rule-form", Reload: d.rules.Refetch,
			Valid: func() bool {
				r := f.result()
				return r.Host != "" && !strings.ContainsAny(r.Host, " ,") && len(r.Paths) > 0
			},
			Fields: []core.Node{
				kit.Field{Label: locales.Action(cx), Control: ui.Tabs[bool]{Variant: ui.TabsSegmented, Equal: true, Value: f.exclude.Get, OnChange: f.exclude.Set, Label: locales.Action(cx), TestID: "rule-action",
					Options: []ui.Option[bool]{{Value: false, Label: locales.CountPages(cx), TestID: "action-count"}, {Value: true, Label: locales.SkipPages(cx), TestID: "action-skip"}}}},
				kit.TextField(locales.Hostname(cx), f.host, ui.Input{KeyboardType: core.KeyboardURL, TestID: "rule-host"}),
				kit.TextField(locales.Paths(cx), f.paths, ui.Input{Multiline: true, Placeholder: "/blog/*", TestID: "rule-paths", Style: core.Style{MinHeight: core.Pt(84), FontFamily: ui.Mono, FontSize: 12}}),
				ui.Checkbox{Text: locales.Paused(cx), Checked: f.paused.Get, OnChange: f.paused.Set, TestID: "rule-paused"},
			},
			Submit: func() func(ctx context.Context) error {
				next, ruleset := core.Untracked(d.cx, f.result), core.Untracked(d.cx, d.now).RulesetID
				gone, changed := locales.RuleGone(d.cx), locales.RuleChanged(d.cx)
				return func(ctx context.Context) (err error) {
					if next.ID == "" {
						saved, err = d.client.CreateRule(ctx, d.AccountID, ruleset, next)
						return err
					}
					saved, err = d.client.UpdateRule(ctx, d.AccountID, ruleset, next.ID, func(now *Rule) error {
						if !now.Same(old) && !now.Same(next) {
							return errors.New(changed)
						}
						*now = next
						return nil
					})
					if errors.Is(err, ErrGone) {
						return errors.New(gone)
					}
					return err
				}
			},
			Done: func() {
				kit.Notify(d.page.cx, locales.RuleSaved(d.page.cx))
				kit.Put(d.cx, d.rules, saved, func(r Rule) string { return r.ID })
				d.rules.Refetch()
			}}
		if old.ID != "" {
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "rule-delete", OnPress: func() { d.deleteRule(old) }}
		}
		return form
	})
}

func (d *detail) deleteRule(r Rule) {
	d.rule.open.Set(false)
	ruleset := core.Untracked(d.cx, d.now).RulesetID
	d.confirm.Ask(locales.DeleteRuleTitle(d.cx), r.Host+" "+strings.Join(r.Paths, ", "), kit.DeleteLabel(d.cx), func(ctx context.Context) error { return d.client.DeleteRule(ctx, d.AccountID, ruleset, r.ID) }, func() {
		kit.Notify(d.page.cx, locales.RuleDeleted(d.page.cx))
		d.rules.Refetch()
	})
}
