package gateway

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway/locales"
)

// policyForm is the page that adds and edits a DNS policy.
type policyForm struct {
	form
	old                                      Policy
	name, description, action, reason, reply *core.Signal[string]
	enabled, blockPage                       *core.Signal[bool]
	match                                    *matchEditor
}

// replyOf is what an override answers with as the form has it.
func replyOf(o Policy) string {
	if o.OverrideHost != "" {
		return o.OverrideHost
	}
	return strings.Join(o.OverrideIPs, ", ")
}

// parseReply reads addresses, or the name of one host.
func parseReply(text string) (ips []string, host string, ok bool) {
	words := strings.FieldsFunc(input.Narrow(text), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == '，' || r == '、' })
	for _, w := range words {
		if _, err := netip.ParseAddr(w); err != nil {
			host = input.Host(w)
			return nil, host, len(words) == 1 && input.IsDomain(host)
		}
		ips = append(ips, w)
	}
	return ips, "", len(ips) > 0
}

func newPolicyForm(p *page, cx *core.Scope, key int, o Policy) *policyForm {
	p.want(needApps)
	title := locales.AddPolicy(cx)
	if o.ID != "" {
		title = locales.EditPolicy(cx)
	}
	f := &policyForm{form: newForm(p, cx, key, title, "policy-form", p.policies.Refetch), old: o, name: core.NewSignal(cx, o.Name), description: core.NewSignal(cx, o.Description), action: core.NewSignal(cx, o.Action), reason: core.NewSignal(cx, o.BlockReason), reply: core.NewSignal(cx, replyOf(o)),
		enabled: core.NewSignal(cx, o.Enabled), blockPage: core.NewSignal(cx, o.BlockPage), match: newMatchEditor(p, cx, o.Traffic)}
	f.changed = func() bool { return !samePolicy(f.next(), f.old) }
	f.valid = func() bool {
		if next := f.next(); next.Name == "" || !f.match.valid(next.Identity+next.Posture != "" || o.ID != "" && o.Traffic == "") {
			return false
		}
		_, _, ok := parseReply(f.reply.Get())
		return ok || f.action.Get() != Override
	}
	f.save = f.request
	if o.ID != "" {
		f.remove = func() { p.remove(f.confirm, o, func() { p.drop(key) }) }
	}
	return f
}

// next is the policy the fields describe.
func (f *policyForm) next() Policy {
	o := f.old
	o.Name, o.Description, o.Action, o.Enabled, o.Traffic = typed(f.name.Get(), o.Name), typed(f.description.Get(), o.Description), f.action.Get(), f.enabled.Get(), f.match.expression()
	switch o.Action {
	case Block:
		o.BlockPage, o.BlockReason = f.blockPage.Get(), typed(f.reason.Get(), o.BlockReason)
	case Override:
		if text := f.reply.Get(); text != replyOf(o) {
			o.OverrideIPs, o.OverrideHost, _ = parseReply(text)
		}
	}
	return o
}

func sameTraffic(a, b string) bool {
	if a == b {
		return true
	}
	m, ok := ParseMatch(a)
	o, too := ParseMatch(b)
	return ok && too && m.Same(o)
}

// sameEffect reports whether a and b do the same with what they match.
func sameEffect(a, b Policy) bool {
	if a.Action != b.Action {
		return false
	}
	switch a.Action {
	case Block:
		return a.BlockPage == b.BlockPage && a.BlockReason == b.BlockReason
	case Override:
		return a.OverrideHost == b.OverrideHost && sameSet(a.OverrideIPs, b.OverrideIPs)
	}
	return true
}

func samePolicy(a, b Policy) bool {
	return a.Name == b.Name && a.Description == b.Description && a.Enabled == b.Enabled && sameEffect(a, b) && sameTraffic(a.Traffic, b.Traffic)
}

// mergePolicy puts into now what the form changed from old to next, and reports false when something of it was changed elsewhere too.
func mergePolicy(now *Policy, old, next Policy) bool {
	if !sameEffect(next, old) && !sameEffect(next, *now) {
		if !sameEffect(*now, old) {
			return false
		}
		now.Action, now.BlockPage, now.BlockReason, now.OverrideHost, now.OverrideIPs = next.Action, next.BlockPage, next.BlockReason, next.OverrideHost, next.OverrideIPs
	}
	if !sameTraffic(next.Traffic, old.Traffic) && !sameTraffic(next.Traffic, now.Traffic) {
		if !sameTraffic(now.Traffic, old.Traffic) {
			return false
		}
		now.Traffic = next.Traffic
	}
	return set(&now.Name, old.Name, next.Name) && set(&now.Description, old.Description, next.Description) && set(&now.Enabled, old.Enabled, next.Enabled)
}

func (f *policyForm) request() (func(ctx context.Context) error, func()) {
	next, changed := core.Untracked(f.cx, f.next), locales.Changed(f.cx)
	var now Policy
	return func(ctx context.Context) (err error) {
		if f.old.ID == "" {
			now, err = f.client.AddPolicy(ctx, f.AccountID, next)
			return err
		}
		now, err = f.client.UpdatePolicy(ctx, f.AccountID, f.old.ID, func(now *Policy) error {
			if !mergePolicy(now, f.old, next) {
				return errors.New(changed)
			}
			return nil
		})
		return err
	}, func() { f.settle(now) }
}

func (f *policyForm) screen(cx *core.Scope) base.NavPage {
	actions := []string{Allow, Block, Override, SafeSearch, YouTube}
	if !slices.Contains(actions, f.old.Action) {
		actions = append(actions, f.old.Action)
	}
	options := make([]ui.Option[string], len(actions))
	for i, a := range actions {
		options[i] = ui.Option[string]{Value: a, Label: actionText(cx, a), TestID: "action-" + a}
	}
	badReply := func() bool {
		_, _, ok := parseReply(f.reply.Get())
		return !ok && strings.TrimSpace(f.reply.Get()) != ""
	}
	fields := []core.Node{
		kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", TestID: "policy-name"}),
		kit.TextField(locales.Description(cx), f.description, ui.Input{TestID: "policy-description"}),
		f.match,
	}
	// Who asks is edited in the dashboard, where the groups of the identity providers are.
	fields = append(fields, asker(cx, f.old)...)
	fields = append(fields,
		kit.Field{Label: locales.Action(cx), Control: ui.Select[string]{Options: options, Value: f.action.Get, OnChange: f.action.Set, Label: locales.Action(cx), Style: selectStyle, TestID: "policy-action"}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch f.action.Get() {
			case Block:
				return core.VStack(core.Style{Gap: 20}, toggle(f.blockPage, locales.BlockPage(cx), "policy-block-page"), core.Show{When: f.blockPage.Get, Then: func(cx *core.Scope) core.Node {
					return kit.TextField(locales.BlockReason(cx), f.reason, ui.Input{TestID: "policy-reason"})
				}})
			case Override:
				reply := kit.TextField(locales.Reply(cx), f.reply, ui.Input{Placeholder: "10.20.0.15, 10.20.0.16", Invalid: badReply, TestID: "policy-reply"})
				reply.Rule = locales.ReplyRule(cx)
				return reply
			}
			return core.Group{}
		}),
		toggle(f.enabled, locales.Enabled(cx), "policy-on"),
	)
	if !f.old.Expires.IsZero() {
		fields = append(fields, ui.FormSection{Children: []core.Node{expiry(cx, f.old)}})
	}
	if f.old.Warning != "" {
		fields = slices.Insert(fields, 0, warning(f.old.Warning))
	}
	if list := f.old.Settings(); len(list) > 0 {
		fields = append(fields, core.Show{When: func() bool { return f.action.Get() == f.old.Action }, Then: func(cx *core.Scope) core.Node { return kept(cx, list) }})
	}
	return f.form.screen(cx, fields...)
}
