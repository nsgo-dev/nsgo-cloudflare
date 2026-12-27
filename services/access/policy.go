package access

import (
	"context"
	"errors"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// policyForm is the page that adds and edits a reusable policy.
type policyForm struct {
	form
	old                   Policy
	name, action, session *core.Signal[string]
	rules                 *rulesEditor
	// next is the policy the fields describe.
	next func() Policy
}

func newPolicyForm(p *page, cx *core.Scope, o Policy) *policyForm {
	p.wantRules()
	f := &policyForm{form: form{page: p, cx: cx, title: locales.AddPolicy(cx), testID: "policy-form", reload: p.policies.Refetch}, old: o, name: core.NewSignal(cx, o.Name), action: core.NewSignal(cx, o.Action), session: core.NewSignal(cx, o.Session), rules: newRulesEditor(p, cx, o.Rules, "")}
	f.next = func() Policy {
		n := o
		n.Name, n.Action, n.Session, n.Rules = typed(f.name.Get(), o.Name), f.action.Get(), f.session.Get(), f.rules.rules()
		return n
	}
	f.changed = func() bool {
		n := f.next()
		return n.Name != o.Name || n.Action != o.Action || n.Session != o.Session || !n.Rules.same(o.Rules)
	}
	f.valid = func() bool { return f.next().Name != "" && f.rules.valid() }
	f.save = func() (func(ctx context.Context) error, func()) {
		n, changed := core.Untracked(cx, f.next), locales.Changed(cx)
		var saved Policy
		return func(ctx context.Context) (err error) {
				if o.ID == "" {
					saved, err = p.client.CreatePolicy(ctx, p.AccountID, n)
					return err
				}
				saved, err = p.client.UpdatePolicy(ctx, p.AccountID, o.ID, func(now *Policy) error {
					if !set(&now.Name, o.Name, n.Name) || !set(&now.Action, o.Action, n.Action) || !set(&now.Session, o.Session, n.Session) || !now.Rules.merge(o.Rules, n.Rules) {
						return errors.New(changed)
					}
					return nil
				})
				return err
			}, func() {
				kit.Put(p.cx, p.policies, saved, func(o Policy) string { return o.ID })
				p.policies.Refetch()
				p.apps.Refetch()
				p.reopen()
			}
	}
	if o.ID != "" {
		f.title = locales.EditPolicy(cx)
		f.remove = func() {
			text := ""
			if o.Apps > 0 {
				text = locales.PolicyUsed(p.cx, o.Apps)
			}
			p.confirm.Ask(locales.DeleteTitle(p.cx, o.Name), text, kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeletePolicy(ctx, p.AccountID, o.ID) }, func() {
				kit.Notify(p.cx, locales.Deleted(p.cx))
				p.policies.Refetch()
				p.nav.Remove(func(r route) bool {
					return r.policy != nil && r.policy.ID == o.ID || r.test != nil && r.test.ID == o.ID
				})
			})
		}
	}
	return f
}

func (f *policyForm) screen(cx *core.Scope) base.NavPage {
	actions := []ui.Option[string]{{Value: Allow, Label: locales.AllowHint(cx)}, {Value: Block, Label: locales.BlockHint(cx)}, {Value: Bypass, Label: locales.BypassHint(cx)}, {Value: ServiceAuth, Label: locales.ServiceHint(cx)}}
	fields := []core.Node{
		kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", TestID: "policy-name"}),
		kit.Field{Label: locales.Action(cx), Control: ui.Select[string]{Options: actions, Value: f.action.Get, OnChange: f.action.Set, Label: locales.Action(cx), Style: selectStyle, TestID: "policy-action"}},
		f.rules,
		ui.Button{Text: locales.TestPolicy(cx), Icon: lucide.FlaskConical, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, Style: core.Style{AlignSelf: core.AlignStart}, TestID: "policy-test", Disabled: func() bool { return !f.rules.valid() || f.saving.Busy() }, OnPress: func() {
			o := core.Untracked(cx, f.next)
			f.nav.Push(route{test: &o})
		}},
		// Bypass has no sign-in to end.
		core.Show{When: func() bool { return f.action.Get() == Allow || f.action.Get() == ServiceAuth }, Then: func(cx *core.Scope) core.Node {
			options := append([]ui.Option[string]{{Value: "", Label: locales.SessionOfApp(cx)}}, durations(cx, sessions, f.old.Session)...)
			return kit.Field{Label: locales.Session(cx), Control: ui.Select[string]{Options: options, Value: f.session.Get, OnChange: f.session.Set, Label: locales.Session(cx), Style: selectStyle, TestID: "policy-session"}}
		}},
	}
	if list := f.old.Settings(); len(list) > 0 {
		fields = append(fields, kept(cx, list))
	}
	if f.old.Apps > 0 {
		fields = append([]core.Node{core.Text{Content: locales.UsedBy(cx, f.old.Apps), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "used-by"}}, fields...)
	}
	return f.form.screen(cx, fields...)
}

// groupForm is the page that adds and edits an Access group.
type groupForm struct {
	form
	old   Group
	name  *core.Signal[string]
	rules *rulesEditor
}

func newGroupForm(p *page, cx *core.Scope, g Group) *groupForm {
	p.wantRules()
	f := &groupForm{form: form{page: p, cx: cx, title: locales.AddGroup(cx), testID: "group-form", reload: p.groups.Refetch}, old: g, name: core.NewSignal(cx, g.Name), rules: newRulesEditor(p, cx, g.Rules, g.ID)}
	next := func() Group {
		n := g
		n.Name, n.Rules = typed(f.name.Get(), g.Name), f.rules.rules()
		return n
	}
	f.changed = func() bool { n := next(); return n.Name != g.Name || !n.Rules.same(g.Rules) }
	f.valid = func() bool { return next().Name != "" && f.rules.valid() }
	f.save = func() (func(ctx context.Context) error, func()) {
		n, changed := core.Untracked(cx, next), locales.Changed(cx)
		var saved Group
		return func(ctx context.Context) (err error) {
				if g.ID == "" {
					saved, err = p.client.CreateGroup(ctx, p.AccountID, n)
					return err
				}
				saved, err = p.client.UpdateGroup(ctx, p.AccountID, g.ID, func(now *Group) error {
					if !set(&now.Name, g.Name, n.Name) || !now.Rules.merge(g.Rules, n.Rules) {
						return errors.New(changed)
					}
					return nil
				})
				return err
			}, func() {
				kit.Put(p.cx, p.groups, saved, func(g Group) string { return g.ID })
				p.groups.Refetch()
			}
	}
	if g.ID != "" {
		f.title = locales.EditGroup(cx)
		f.remove = func() {
			p.confirm.Ask(locales.DeleteTitle(p.cx, g.Name), "", kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteGroup(ctx, p.AccountID, g.ID) }, func() {
				kit.Notify(p.cx, locales.Deleted(p.cx))
				p.groups.Refetch()
				p.nav.Remove(func(r route) bool { return r.group != nil && r.group.ID == g.ID })
			})
		}
	}
	return f
}

func (f *groupForm) screen(cx *core.Scope) base.NavPage {
	return f.form.screen(cx, kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", TestID: "group-name"}), f.rules)
}
