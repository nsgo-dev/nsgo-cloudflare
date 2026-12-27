package tokens

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens/locales"
)

// nameLimit is the longest name Cloudflare takes for a token.
const nameLimit = 120

// The choices of when a token expires, beside a number of days from now.
const (
	expiryNever = "never"
	expiryKeep  = "keep"
	expiryDate  = "date"
)

// expiryDays are the lives the form offers, in days, as Cloudflare's dashboard does.
var expiryDays = []int{7, 30, 90, 365}

// form is the page that makes a token or edits old, whose ID is empty for a new one.
type form struct {
	*page
	cx    *core.Scope
	owner Owner
	old   Token
	saved func(Token)

	groups *core.Resource[[]Group]
	// ready is whether old's policies are in grants and kept, which takes knowing the groups.
	ready    *core.Signal[bool]
	accounts *core.Resource[[]Place]
	zones    *core.Resource[[]Place]
	names    *core.Resource[map[string]string]

	// template is what a new token was started from, empty for nothing, and lacking what of it Cloudflare does not offer here.
	template *core.Signal[Template]
	lacking  *core.Signal[[]string]

	name        *core.Signal[string]
	grants      []*grant
	allow, deny *kit.Tags
	expiry      *core.Signal[string]
	until       *core.Signal[base.DateValue]
	saving      *kit.Task
	// closed is whether the form is gone, so that nothing closes the page behind it.
	closed bool
	// scope and query are the permission page's.
	scope, query *core.Signal[string]
}

// grant is what the form holds of one scope: its groups, and what they apply to.
type grant struct {
	scope  string
	groups *core.Signal[[]Group]
	reach  *core.Signal[Reach]
	// within are the accounts whose zones are all meant, and chosen the accounts, the zones or the user meant by themselves.
	within, chosen *core.Signal[[]string]
	// at is the place among the token's policies of the one this began as, and -1 for none.
	at  int
	was Grant
}

// ids is the list the reach reads.
func (g *grant) ids() *core.Signal[[]string] {
	if g.reach.Get() == Within {
		return g.within
	}
	return g.chosen
}

// now is what the form says of the scope.
func (g *grant) now() Grant {
	out := Grant{Scope: g.scope, Groups: g.groups.Get(), Reach: g.reach.Get()}
	if out.Reach != Every {
		out.IDs = g.ids().Get()
	}
	return out
}

// ready reports whether the scope has none of its groups, or something to apply them to.
func (g *grant) ready() bool {
	now := g.now()
	return len(now.Groups) == 0 || now.Reach == Every || len(now.IDs) > 0
}

func newForm(p *page, cx *core.Scope, r route) *form {
	old := r.token
	f := &form{page: p, cx: cx, owner: r.owner, old: old, saved: r.saved, ready: core.NewSignal(cx, false), template: core.NewSignal(cx, Template("")), lacking: core.NewSignalFunc[[]string](cx, nil, nil), name: core.NewSignal(cx, old.Name), allow: kit.NewTags(cx, old.Allow, cleanRanges), deny: kit.NewTags(cx, old.Deny, cleanRanges),
		expiry: core.NewSignal(cx, expiryNever), until: core.NewSignal(cx, base.DateValue{}), saving: kit.NewTask(cx), scope: core.NewSignal(cx, ScopeAccount), query: core.NewSignal(cx, "")}
	if !old.Expires.IsZero() {
		f.expiry.Set(expiryKeep)
	}
	if old.ID == "" {
		// A token made after its form was left still has a value to show, so its request belongs to the view.
		f.saving = kit.NewTask(p.cx)
	}
	cx.Cleanup(func() {
		f.closed = true
		f.saving.Stop()
	})
	for _, scope := range Scopes {
		g := &grant{scope: scope, at: -1, groups: core.NewSignalFunc[[]Group](cx, nil, nil), reach: core.NewSignal(cx, Chosen), within: core.NewSignalFunc(cx, []string{p.AccountID}, nil), chosen: core.NewSignalFunc[[]string](cx, nil, nil)}
		switch scope {
		case ScopeAccount:
			g.chosen.Set([]string{p.AccountID})
		case ScopeZone:
			g.reach.Set(Within)
		case ScopeUser:
			if r.owner != User {
				continue
			}
			// The request finds out whose ID it is.
			g.chosen.Set([]string{""})
		}
		f.grants = append(f.grants, g)
	}
	f.groups = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Group, error) {
		return p.client.Groups(ctx, r.owner)
	})
	cx.Effect(func() {
		if list, ok := f.groups.Get(); ok && !f.ready.GetUntracked() {
			f.seed(list)
			f.ready.Set(true)
		}
	})
	f.names = p.namesOf(cx, f.kept)
	// Places load once a list of them shows.
	lists := func(scope string, reach Reach) bool {
		return slices.ContainsFunc(f.grants, func(g *grant) bool { return g.scope == scope && len(g.groups.Get()) > 0 && g.reach.Get() == reach })
	}
	f.accounts = core.NewResource(cx, func() (struct{}, bool) {
		return struct{}{}, r.owner == User && (lists(ScopeAccount, Chosen) || lists(ScopeZone, Within))
	}, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Place, error) {
		return p.client.Accounts(ctx)
	})
	f.zones = core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, lists(ScopeZone, Chosen) }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Place, error) {
		return p.client.Zones(ctx, r.owner.AccountID)
	})
	return f
}

// seed puts old's policies into the grants, but for those the form cannot say, which stay as they are.
func (f *form) seed(known []Group) {
	for i, policy := range f.old.Policies {
		was, ok := GrantOf(policy, known)
		if !ok {
			continue
		}
		at := slices.IndexFunc(f.grants, func(g *grant) bool { return g.scope == was.Scope && g.at < 0 })
		if at < 0 || f.owner != User && !f.own(was) {
			continue
		}
		g := f.grants[at]
		g.at, g.was = i, was
		g.groups.Set(was.Groups)
		g.reach.Set(was.Reach)
		if was.Reach != Every {
			core.Untracked(f.cx, g.ids).Set(was.IDs)
		}
	}
}

func templateName(cx *core.Scope, t Template) string {
	switch t {
	case EditDNS:
		return locales.TemplateDns(cx)
	case EditWorkers:
		return locales.TemplateWorkers(cx)
	case EditLoadBalancing:
		return locales.TemplateBalancing(cx)
	case WordPress:
		return locales.TemplateWordPress(cx)
	case ReadAnalytics:
		return locales.TemplateAnalytics(cx)
	case ReadBilling:
		return locales.TemplateBilling(cx)
	case ReadAll:
		return locales.TemplateReadAll(cx)
	case CreateTokens:
		return locales.TemplateTokens(cx)
	}
	return ""
}

// known are the groups Cloudflare offers the token.
func (f *form) known() []Group {
	return core.Untracked(f.cx, func() []Group { list, _ := f.groups.Get(); return list })
}

// start puts what t gives in place of the permissions the form has, and names the token after it unless the user did.
func (f *form) start(t Template) {
	grants, missing := t.Grants(f.owner, f.known())
	for _, g := range f.grants {
		// What the template has nothing of starts over too: permissions chosen there later must not reach as far as another template's did.
		now := Grant{Reach: Chosen}
		if g.scope == ScopeZone {
			now.Reach = Within
		}
		if i := slices.IndexFunc(grants, func(o Grant) bool { return o.Scope == g.scope }); i >= 0 {
			now = grants[i]
		}
		g.groups.Set(now.Groups)
		g.reach.Set(now.Reach)
		g.within.Set([]string{f.AccountID})
		switch g.scope {
		case ScopeAccount:
			g.chosen.Set([]string{f.AccountID})
		case ScopeZone:
			g.chosen.Set(nil)
		}
	}
	if was := templateName(f.cx, f.template.GetUntracked()); strings.TrimSpace(f.name.GetUntracked()) == was {
		f.name.Set(templateName(f.cx, t))
	}
	f.template.Set(t)
	f.lacking.Set(missing)
}

// templates chooses what a new token starts from.
func (f *form) templates(cx *core.Scope) core.Node {
	options := []ui.Option[Template]{{Label: locales.NoTemplate(cx), TestID: "template-none"}}
	known := f.known()
	for _, t := range Templates {
		if grants, _ := t.Grants(f.owner, known); len(grants) > 0 {
			options = append(options, ui.Option[Template]{Value: t, Label: templateName(cx, t), TestID: "template-" + string(t)})
		}
	}
	return kit.Field{Label: locales.Template(cx), Control: core.VStack(core.Style{Gap: 6},
		ui.Select[Template]{Options: options, Value: f.template.Get, OnChange: f.start, Label: locales.Template(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "form-template"},
		core.Show{When: func() bool { return len(f.lacking.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string {
				return locales.TemplateLacks(cx, i18n.FormatList(cx.Env().Language(), f.lacking.Get(), i18n.Conjunction, i18n.LongWidth))
			}, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "template-lacks"}
		}})}
}

// own reports whether g is one the form of an account's token offers: on that account, and on all of its zones or some.
func (f *form) own(g Grant) bool {
	here := slices.Equal(g.IDs, []string{f.owner.AccountID})
	return g.Reach == Within && here || g.Reach == Chosen && (g.Scope == ScopeZone || here)
}

// kept are the policies the form cannot say.
func (f *form) kept() []Policy {
	if !f.ready.Get() {
		return nil
	}
	var list []Policy
	for i, p := range f.old.Policies {
		if !slices.ContainsFunc(f.grants, func(g *grant) bool { return g.at == i }) {
			list = append(list, p)
		}
	}
	return list
}

// sameGrant reports whether a and b give the same, in whatever order they say it.
func sameGrant(a, b Grant) bool {
	parts := func(g Grant) (groups, ids []string) {
		for _, group := range g.Groups {
			groups = append(groups, group.ID)
		}
		ids = slices.Clone(g.IDs)
		slices.Sort(groups)
		slices.Sort(ids)
		return groups, ids
	}
	groupsA, idsA := parts(a)
	groupsB, idsB := parts(b)
	return a.Reach == b.Reach && slices.Equal(groupsA, groupsB) && slices.Equal(idsA, idsB)
}

// policies is what the token is to do: old's policies in their order, those the form changed as it says now, and new ones after them.
func (f *form) policies() []Policy {
	if !f.ready.Get() {
		return f.old.Policies
	}
	var list, added []Policy
	for i, p := range f.old.Policies {
		at := slices.IndexFunc(f.grants, func(g *grant) bool { return g.at == i })
		if at < 0 {
			list = append(list, p)
			continue
		}
		now := f.grants[at].now()
		switch {
		case len(now.Groups) == 0:
		case sameGrant(now, f.grants[at].was):
			list = append(list, p)
		default:
			list = append(list, now.Policy())
		}
	}
	for _, g := range f.grants {
		if now := g.now(); g.at < 0 && len(now.Groups) > 0 {
			added = append(added, now.Policy())
		}
	}
	return append(list, added...)
}

// expires is when the token is to stop working, zero for never, and false while there is a date to choose.
func (f *form) expires() (time.Time, bool) {
	switch choice := f.expiry.Get(); choice {
	case expiryNever:
		return time.Time{}, true
	case expiryKeep:
		return f.old.Expires, true
	case expiryDate:
		day := f.until.Get().Start
		if day.IsZero() {
			return time.Time{}, false
		}
		at := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
		return at, at.After(time.Now())
	default:
		days, _ := strconv.Atoi(choice)
		return time.Now().AddDate(0, 0, days).Truncate(time.Second), true
	}
}

func (f *form) changed() bool {
	return strings.TrimSpace(f.name.Get()) != f.old.Name || f.limits()
}

// limits reports whether the form changes what the token may do, where from, or until when.
func (f *form) limits() bool {
	// The time a number of days leads to moves on by itself.
	same := f.expiry.Get() == expiryKeep || f.expiry.Get() == expiryNever && f.old.Expires.IsZero()
	return !same || !slices.Equal(f.allow.Get(), f.old.Allow) || !slices.Equal(f.deny.Get(), f.old.Deny) || !samePolicies(f.policies(), f.old.Policies)
}

// badRange is the first address of list that Cloudflare would refuse.
func badRange(list []string) string {
	if i := slices.IndexFunc(list, func(r string) bool { _, ok := CleanRange(r); return !ok }); i >= 0 {
		return list[i]
	}
	return ""
}

func (f *form) valid() bool {
	name := strings.TrimSpace(f.name.Get())
	_, dated := f.expires()
	return f.ready.Get() && name != "" && len([]rune(name)) <= nameLimit && dated && badRange(f.allow.Get()) == "" && badRange(f.deny.Get()) == "" &&
		!slices.ContainsFunc(f.grants, func(g *grant) bool { return !g.ready() }) && len(f.policies()) > 0 && (f.old.ID == "" || f.changed())
}

// next is old with what the form says.
func (f *form) next() Token {
	t := f.old
	t.Name, t.Policies, t.Allow, t.Deny = strings.TrimSpace(f.name.Get()), f.policies(), f.allow.Get(), f.deny.Get()
	t.Expires, _ = f.expires()
	return t
}

// merge puts into now what the form changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Token, old, next Token) bool {
	return change(&now.Name, old.Name, next.Name, func(a, b string) bool { return a == b }) && change(&now.Policies, old.Policies, next.Policies, samePolicies) &&
		change(&now.Allow, old.Allow, next.Allow, slices.Equal) && change(&now.Deny, old.Deny, next.Deny, slices.Equal) && change(&now.Expires, old.Expires, next.Expires, time.Time.Equal)
}

func change[T any](now *T, old, next T, same func(a, b T) bool) bool {
	if same(next, old) || same(next, *now) {
		return true
	}
	if !same(*now, old) {
		return false
	}
	*now = next
	return true
}

// userPolicy puts the signed-in user's ID where a policy on the user lacks it.
func (f *form) userPolicy(ctx context.Context, policies []Policy) error {
	for i, p := range policies {
		if !slices.ContainsFunc(p.Resources, func(r Resource) bool { return r.Name == ScopeUser+"." }) {
			continue
		}
		id, err := f.client.UserID(ctx)
		if err != nil {
			return err
		}
		policies[i].Resources = []Resource{{Name: ScopeUser + "." + id, Access: "*"}}
	}
	return nil
}

// save asks first when what it changes could shut this app out.
func (f *form) save() {
	if !core.Untracked(f.cx, f.valid) {
		return
	}
	cx := f.page.cx
	own, known := f.owns(f.old.ID)
	if f.old.ID == "" || !own && known || !core.Untracked(f.cx, f.limits) {
		f.send()
		return
	}
	text := locales.OwnLimits(cx)
	if !known {
		text = locales.OwnLimitsUnknown(cx)
	}
	f.confirm.Ask(locales.SaveTitle(cx, f.old.Name), text, kit.SaveLabel(cx), func(context.Context) error { return nil }, f.send)
}

func (f *form) send() {
	if f.closed || !core.Untracked(f.cx, f.valid) {
		return
	}
	next := core.Untracked(f.cx, f.next)
	next.Policies = slices.Clone(next.Policies)
	cx, changed := f.page.cx, locales.Changed(f.page.cx)
	var made Token
	var value string
	f.saving.RunQuiet(func(ctx context.Context) (err error) {
		if f.old.ID == "" {
			var cancel context.CancelFunc
			ctx, cancel = seenThrough(ctx)
			defer cancel()
		}
		if err := f.userPolicy(ctx, next.Policies); err != nil {
			return err
		}
		if f.old.ID == "" {
			made, value, err = f.client.Create(ctx, f.owner, next)
			return err
		}
		made, err = f.client.Update(ctx, f.owner, f.old.ID, func(now *Token) error {
			if !merge(now, f.old, next) {
				return errors.New(changed)
			}
			return nil
		})
		return err
	}, func() {
		f.put(f.owner, made)
		f.refetch(f.owner)
		f.close()
		// Cloudflare's documentation has two names for the limits, and a token without them works from anywhere.
		loose := len(next.Allow)+len(next.Deny) > 0 && len(made.Allow)+len(made.Deny) == 0
		if f.old.ID == "" {
			f.show(issued{title: locales.CreatedTitle(cx), value: value, loose: loose})
			return
		}
		if f.saved != nil {
			f.saved(made)
		}
		if loose {
			kit.Fail(cx, errors.New(locales.Unrestricted(cx)))
			return
		}
		kit.Notify(cx, locales.Saved(cx))
	})
}

// close takes the form's page away with that of its permissions, once.
func (f *form) close() {
	if !f.closed {
		f.closed = true
		f.nav.Remove(func(r route) bool { return r.edit || r.form != nil })
	}
}

// leave goes back, and asks first when that loses what was entered.
func (f *form) leave() {
	if !core.Untracked(f.cx, f.changed) {
		f.close()
		return
	}
	f.confirm.Ask(locales.DiscardTitle(f.page.cx), "", locales.Discard(f.page.cx), func(context.Context) error { return nil }, func() {
		// The token may be there although its value never came.
		unsure := f.saving.Unsure()
		f.close()
		if unsure {
			f.refetch(f.owner)
		}
	})
}

func (f *form) screen(cx *core.Scope) base.NavPage {
	title, action := locales.Edit(cx), kit.SaveLabel(cx)
	if f.old.ID == "" {
		title, action = locales.Add(cx), locales.AddShort(cx)
	}
	save := ui.Button{Text: action, Busy: f.saving.Busy, Disabled: func() bool { return !f.valid() }, OnPress: f.save, TestID: "form-save"}
	body := kit.Async[[]Group]{Resource: f.groups, Then: func(cx *core.Scope, _ func() []Group) core.Node { return f.fields(cx) }}
	return kit.Page{Title: title, Body: body, Back: f.leave, Unsaved: f.changed, Actions: []core.Node{save}, TestID: "token-form"}.Screen(cx)
}

// first is the choice of a template, which only a new token has.
func (f *form) first(cx *core.Scope) core.Node {
	if f.old.ID != "" {
		return core.Group{}
	}
	return f.templates(cx)
}

func (f *form) fields(cx *core.Scope) core.Node {
	parts := []core.Node{
		core.Show{When: func() bool { return f.saving.Err() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return kit.Explain(cx, f.saving.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "form-error"}
		}},
		f.first(cx),
		kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: f.old.ID == "", TestID: "form-name"}),
		core.Show{When: func() bool {
			return !slices.ContainsFunc(f.grants, func(g *grant) bool { return len(g.groups.Get()) > 0 })
		}, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{Title: locales.Permissions(cx), Children: []core.Node{f.choose(cx, "")}}
		}},
	}
	for _, g := range f.grants {
		parts = append(parts, core.Show{When: func() bool { return len(g.groups.Get()) > 0 }, Then: func(cx *core.Scope) core.Node { return f.permissions(cx, g) }})
	}
	parts = append(parts,
		core.Dynamic(func(cx *core.Scope) core.Node {
			kept := f.kept()
			if len(kept) == 0 {
				return core.Group{}
			}
			list := []core.Node{core.Text{Content: locales.Kept(cx), Style: ui.TypeLabel, TestID: "kept"}}
			for _, p := range kept {
				list = append(list, f.policy(cx, p, f.names))
			}
			return core.VStack(core.Style{Gap: 12}, list...)
		}),
		f.expiryField(cx),
		core.Text{Content: locales.Addresses(cx), Style: ui.TypeLabel},
		f.addressField(cx, locales.AllowedIps(cx), f.allow, "form-allow"),
		f.addressField(cx, locales.DeniedIps(cx), f.deny, "form-deny"),
	)
	return kit.Scroll(parts...)
}

// choose is the row that opens the page of permissions, at scope unless it is empty.
func (f *form) choose(cx *core.Scope, scope string) core.Node {
	return ui.FormRow{Title: locales.ChoosePermissions(cx), Variant: ui.FormRowAccent, TestID: "choose" + strings.TrimPrefix(scope, "com.cloudflare.api"), OnPress: func() {
		if scope != "" {
			f.scope.Set(scope)
		}
		f.query.Set("")
		f.nav.Push(route{form: f})
	}}
}

func scopeTitle(cx *core.Scope, scope string) string {
	switch scope {
	case ScopeAccount:
		return locales.AccountPermissions(cx)
	case ScopeZone:
		return locales.ZonePermissions(cx)
	}
	return locales.UserPermissions(cx)
}

// permissions is a scope's groups with what they apply to.
func (f *form) permissions(cx *core.Scope, g *grant) core.Node {
	rows := core.Dynamic(func(cx *core.Scope) core.Node {
		var list core.Group
		for _, product := range products(g.groups.Get()) {
			for _, group := range product.groups {
				_, level := group.Product()
				label, suffix := product.name, ""
				if level != Allowed {
					suffix = levelText(cx, level)
					label += " " + suffix
				}
				list = append(list, ui.FormRow{Title: product.name, Control: core.HStack(core.Style{Gap: 8},
					core.Text{Content: suffix, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})},
					ui.IconButton{Icon: lucide.X, Label: locales.Remove(cx, label), OnPress: func() {
						g.groups.Set(slices.DeleteFunc(slices.Clone(g.groups.GetUntracked()), func(o Group) bool { return o.ID == group.ID }))
					}, TestID: "remove"})})
			}
		}
		return list
	})
	children := []core.Node{ui.FormSection{Title: scopeTitle(cx, g.scope), Children: []core.Node{rows, f.choose(cx, g.scope)}}}
	if reach := f.reachField(cx, g); reach != nil {
		children = append(children, reach)
	}
	return core.VStack(core.Style{Gap: 10}, children...)
}

// reachField chooses the accounts or zones a scope's groups apply to; a token has no choice of its user, nor an account's token of its account.
func (f *form) reachField(cx *core.Scope, g *grant) core.Node {
	type choice = ui.Option[Reach]
	var label string
	var options []choice
	switch {
	case g.scope == ScopeAccount && f.owner == User:
		label = locales.Accounts(cx)
		options = []choice{{Value: Every, Label: locales.AllAccounts(cx)}, {Value: Chosen, Label: locales.ChosenAccounts(cx)}}
	case g.scope == ScopeZone && f.owner == User:
		label = locales.Zones(cx)
		options = []choice{{Value: Every, Label: locales.AllZones(cx)}, {Value: Within, Label: locales.ZonesOfAccounts(cx)}, {Value: Chosen, Label: locales.ChosenZones(cx)}}
	case g.scope == ScopeZone:
		label = locales.Zones(cx)
		options = []choice{{Value: Within, Label: locales.AllZones(cx)}, {Value: Chosen, Label: locales.ChosenZones(cx)}}
	default:
		return nil
	}
	short := strings.TrimPrefix(g.scope, "com.cloudflare.api")
	full := core.Style{Width: core.Pct(100)}
	return kit.Field{Label: label, Control: core.VStack(core.Style{Gap: 8},
		ui.Select[Reach]{Options: options, Value: g.reach.Get, OnChange: g.reach.Set, Label: label, Style: full, TestID: "reach" + short},
		core.Dynamic(func(cx *core.Scope) core.Node {
			reach := g.reach.Get()
			if reach == Every || reach == Within && f.owner != User {
				return core.Group{}
			}
			places, placeholder, none := f.accounts, locales.PickAccounts(cx), locales.NoAccount(cx)
			if reach == Chosen && g.scope == ScopeZone {
				places, placeholder, none = f.zones, locales.PickZones(cx), locales.NoZone(cx)
			}
			ids := core.Untracked(cx, g.ids)
			options := func() []ui.Option[string] { return placeOptions(places, ids.Get()) }
			chosen := core.Dynamic(func(cx *core.Scope) core.Node {
				var rows []core.Node
				for _, o := range options() {
					if slices.Contains(ids.Get(), o.Value) {
						rows = append(rows, ui.FormRow{Title: o.Label, TestID: "place", Control: ui.IconButton{Icon: lucide.X, Label: locales.Remove(cx, o.Label), OnPress: func() {
							ids.Set(slices.DeleteFunc(slices.Clone(ids.GetUntracked()), func(id string) bool { return id == o.Value }))
						}}})
					}
				}
				if len(rows) == 0 {
					return core.Group{}
				}
				return ui.FormSection{Children: rows}
			})
			return core.VStack(core.Style{Gap: 8}, chosen,
				ui.Combobox[string]{Multiple: true, Value: ids.Get, OnChange: ids.Set, Placeholder: placeholder, Empty: none, Loading: places.Loading, Label: placeholder, Style: full, TestID: "places" + short, OptionsFunc: options},
				core.Show{When: func() bool { return places.Err() != nil }, Then: func(cx *core.Scope) core.Node { return kit.Trouble(cx, places.Err, places.Refetch) }})
		}))}
}

// placeOptions are the places there are to choose, with the chosen ones the session cannot see by their IDs.
func placeOptions(places *core.Resource[[]Place], chosen []string) []ui.Option[string] {
	list, _ := places.Get()
	options := make([]ui.Option[string], 0, len(list))
	for _, place := range list {
		name := place.Name
		// Two accounts can have a zone of one name.
		if slices.ContainsFunc(list, func(o Place) bool { return o.Name == place.Name && o.ID != place.ID }) {
			name += " (" + strings.TrimSpace(place.Account+" "+place.ID[:min(6, len(place.ID))]) + ")"
		}
		options = append(options, ui.Option[string]{Value: place.ID, Label: name})
	}
	for _, id := range chosen {
		if !slices.ContainsFunc(options, func(o ui.Option[string]) bool { return o.Value == id }) {
			options = append(options, ui.Option[string]{Value: id, Label: id})
		}
	}
	return options
}

func (f *form) expiryField(cx *core.Scope) core.Node {
	options := []ui.Option[string]{{Value: expiryNever, Label: locales.NoExpiry(cx), TestID: "expiry-never"}}
	if !f.old.Expires.IsZero() {
		options = append([]ui.Option[string]{{Value: expiryKeep, Label: kit.Time(cx, f.old.Expires)}}, options...)
	}
	for _, days := range expiryDays {
		n := strconv.Itoa(days)
		options = append(options, ui.Option[string]{Value: n, Label: locales.After(cx, kit.Length(cx, time.Duration(days)*24*time.Hour)), TestID: "expiry-" + n})
	}
	options = append(options, ui.Option[string]{Value: expiryDate, Label: locales.OnDate(cx), TestID: "expiry-date"})
	return kit.Field{Label: locales.Expires(cx), Control: core.HStack(core.Style{Gap: 8, RowGap: 8, Wrap: core.Wrap},
		ui.Select[string]{Options: options, Value: f.expiry.Get, OnChange: f.expiry.Set, Label: locales.Expires(cx), Style: core.Style{Width: core.Pt(240)}, TestID: "form-expiry"},
		core.Show{When: func() bool { return f.expiry.Get() == expiryDate }, Then: func(cx *core.Scope) core.Node {
			return ui.DatePicker{Label: locales.ExpiryDate(cx), Placeholder: locales.ExpiryDate(cx), Value: f.until.Get, OnChange: f.until.Set, TestID: "form-date", DisabledMatcher: func(day time.Time) bool {
				return !time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local).After(time.Now())
			}}
		}})}
}

// cleanRanges are the addresses of tags as Cloudflare writes them, each once.
func cleanRanges(tags, _ []string) []string {
	var list []string
	for _, a := range tags {
		if a, _ = CleanRange(a); a != "" && !slices.Contains(list, a) {
			list = append(list, a)
		}
	}
	return list
}

func (f *form) addressField(cx *core.Scope, label string, list *kit.Tags, testID string) core.Node {
	bad := func() string { return badRange(list.Entered()) }
	name := locales.Addresses(cx) + ": " + label
	return kit.Field{Label: label, Control: core.VStack(core.Style{Gap: 6},
		list.Input(ui.TagInput{Placeholder: locales.IpHint(cx), Label: name, TestID: testID, Style: core.Style{Width: core.Pct(100)}, RemoveLabel: func(a string) string { return locales.RemoveIp(cx, a) }}),
		core.Show{When: func() bool { return bad() != "" }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return locales.BadIp(cx, bad()) }, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: testID + "-bad"}
		}})}
}

// offers are the products of the scope in front that match the search, with the groups a token can have of each.
func (f *form) offers() []product {
	known, _ := f.groups.Get()
	scope, q := f.scope.Get(), f.query.Get()
	list := products(slices.DeleteFunc(slices.Clone(known), func(g Group) bool { return !slices.Contains(g.Scopes, scope) }))
	return slices.DeleteFunc(list, func(p product) bool { return !kit.Matches(q, p.name) })
}

// picker is the page that chooses the form's permissions, by scope.
func (f *form) picker(cx *core.Scope) base.NavPage {
	names := map[string]string{ScopeAccount: locales.Account(cx), ScopeZone: locales.Zone(cx), ScopeUser: locales.User(cx)}
	var tabs []ui.Option[string]
	for _, g := range f.grants {
		tabs = append(tabs, ui.Option[string]{Value: g.scope, LabelFunc: func() string {
			if n := len(g.groups.Get()); n > 0 {
				return names[g.scope] + " " + kit.Count(cx, float64(n))
			}
			return names[g.scope]
		}, TestID: "scope" + strings.TrimPrefix(g.scope, "com.cloudflare.api")})
	}
	current := func() *grant {
		return f.grants[slices.IndexFunc(f.grants, func(g *grant) bool { return g.scope == f.scope.Get() })]
	}
	levels := func(cx *core.Scope, row func() product) core.Node {
		return core.HStack(core.Style{Gap: 6, FlexShrink: core.NoShrink}, core.Each(func() []Group { return row().groups }, func(g Group) string { return g.ID }, func(cx *core.Scope, item func() Group, _ func() int) core.Node {
			level := func() string { _, l := item().Product(); return levelText(cx, l) }
			return ui.ToggleButton{TextFunc: level, LabelFunc: func() string {
				name, l := item().Product()
				if l == Allowed {
					return name
				}
				return name + " " + levelText(cx, l)
			}, TestID: "level", On: func() bool {
				return slices.ContainsFunc(current().groups.Get(), func(g Group) bool { return g.ID == item().ID })
			}, OnChange: func(on bool) {
				g, group := core.Untracked(cx, current), core.Untracked(cx, item)
				name, _ := group.Product()
				// Editing includes reading, so a product has one of its groups at a time.
				list := slices.DeleteFunc(slices.Clone(g.groups.GetUntracked()), func(o Group) bool { other, _ := o.Product(); return other == name })
				if on {
					list = append(list, group)
				}
				g.groups.Set(list)
			}}
		}))
	}
	body := core.VStack(ui.FillRest,
		core.View{Style: core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{
			ui.Tabs[string]{Variant: ui.TabsUnderline, Options: tabs, Value: f.scope.Get, OnChange: f.scope.Set, Label: locales.Permissions(cx), TestID: "scopes"}}},
		kit.Bar(kit.Search(cx, f.query, locales.SearchPermissions(cx))),
		kit.Table[product]{TestID: "permission", Label: locales.Permissions(cx), Rows: f.offers, Key: func(p product) string { return p.name }, Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoPermissions(cx), TestID: "no-permissions"},
			Columns: []kit.Column[product]{
				{Title: locales.Name(cx), Flex: 1, Text: func(p product) string { return p.name }},
				{Width: 150, Trailing: true, End: true, Cell: levels},
			}})
	back := func() { f.nav.Pop(1) }
	return kit.Page{Title: locales.Permissions(cx), Body: body, Back: back, TestID: "permissions", Actions: []core.Node{ui.Button{Text: locales.Done(cx), OnPress: back, TestID: "permissions-done"}}}.Screen(cx)
}
