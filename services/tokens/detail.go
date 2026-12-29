package tokens

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tokens/locales"
)

// detail is a token's page.
type detail struct {
	*page
	cx    *core.Scope
	owner Owner
	id    string
	token *core.Resource[Token]
	// state is the token's now. An expired one can only be deleted: Cloudflare saves no change to it, a later expiry included, and a new value would be as expired.
	state *core.Memo[Status]
	names *core.Resource[map[string]string]
}

func newDetail(p *page, cx *core.Scope, r route) *detail {
	d := &detail{page: p, cx: cx, owner: r.owner, id: r.token.ID}
	d.token = core.NewResourceWithValue(cx, r.token, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Token, error) {
		return p.client.Get(ctx, r.owner, d.id)
	})
	d.state = core.NewMemo(cx, func() Status { return d.now().State(time.Now()) })
	d.names = p.namesOf(cx, func() []Policy { return d.now().Policies })
	return d
}

// maxNamed is the most zones of a token looked up for their names, one request each.
const maxNamed = 25

// namesOf loads what the accounts and zones of policies are called. Those it cannot find out go by their IDs.
func (p *page) namesOf(cx *core.Scope, policies func() []Policy) *core.Resource[map[string]string] {
	return core.NewResource(cx, func() (string, bool) {
		var ids []string
		for _, policy := range policies() {
			for _, r := range policy.Resources {
				for _, name := range []string{r.In, r.Name} {
					if scope, id := kindOf(name); id != "*" && (scope == ScopeAccount || scope == ScopeZone) && !slices.Contains(ids, name) {
						ids = append(ids, name)
					}
				}
			}
		}
		return strings.Join(ids, " "), len(ids) > 0
	}, func(ctx context.Context, ids string, _ core.ResourceInfo) (map[string]string, error) {
		names, zones := map[string]string{}, 0
		if slices.ContainsFunc(strings.Fields(ids), func(name string) bool { scope, _ := kindOf(name); return scope == ScopeAccount }) {
			accounts, _ := p.client.Accounts(ctx)
			for _, a := range accounts {
				names[a.ID] = a.Name
			}
		}
		for _, name := range strings.Fields(ids) {
			if scope, id := kindOf(name); scope == ScopeZone && zones < maxNamed && ctx.Err() == nil {
				zones++
				if z, err := p.client.Zone(ctx, id); err == nil {
					names[id] = z.Name
				}
			}
		}
		return names, ctx.Err()
	})
}

func (d *detail) now() Token {
	t, _ := d.token.Get()
	return t
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	edit := ui.Button{Text: locales.EditShort(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: func() {
		d.nav.Push(route{owner: d.owner, token: core.Untracked(cx, d.now), edit: true, saved: func(t Token) { kit.Settle(d.cx, d.token, t) }})
	}}
	body := kit.Async[Token]{Resource: d.token, Then: func(cx *core.Scope, _ func() Token) core.Node { return d.sections(cx) }}
	return kit.Page{TitleFunc: func() string { return d.now().Name }, Body: body, Back: func() { d.nav.Pop(1) }, TestID: "token-page",
		Actions: []core.Node{kit.Refresh(cx, d.token.Loading, d.token.Refetch), d.menu(cx), core.Show{When: func() bool { return d.state.Get() != Expired }, Then: func(*core.Scope) core.Node { return edit }}}}.Screen(cx)
}

func (d *detail) menu(cx *core.Scope) core.Node {
	return kit.MoreWhile(locales.More(cx),
		kit.Choice{When: func() bool { return d.state.Get() == Active }, Item: ui.MenuItem{Text: locales.Disable(cx), Icon: lucide.CirclePause, TestID: "disable", OnSelect: d.disable}},
		kit.Choice{When: func() bool { return d.state.Get() == Disabled }, Item: ui.MenuItem{Text: locales.Enable(cx), Icon: lucide.CirclePlay, TestID: "enable", OnSelect: func() {
			d.task.Run(d.set(Active), func() { d.changed(locales.Enabled(d.page.cx)) })
		}}},
		kit.Choice{When: func() bool { return d.state.Get() != Expired }, Item: ui.MenuItem{Text: locales.Roll(cx), Icon: lucide.RotateCw, TestID: "roll", OnSelect: d.roll}},
		kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, dashboard(d.owner))},
		kit.Choice{When: func() bool { return true }, Item: ui.MenuItem{Text: locales.DeleteToken(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: d.remove}},
	)
}

func (d *detail) name() string { return core.Untracked(d.cx, d.now).Name }

// set is the request that turns the token on or off.
func (d *detail) set(status Status) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		_, err := d.client.Update(ctx, d.owner, d.id, func(t *Token) error { t.Status = status; return nil })
		return err
	}
}

// changed says so and reads the token and its list again.
func (d *detail) changed(text string) {
	kit.Notify(d.page.cx, text)
	d.token.Refetch()
	d.refetch(d.owner)
}

func (d *detail) disable() {
	cx := d.page.cx
	d.confirm.Ask(locales.DisableTitle(cx, d.name()), d.warn(locales.DisableText(cx), d.id), locales.DisableShort(cx), d.set(Disabled), func() { d.changed(locales.DisabledDone(cx)) })
}

func (d *detail) roll() {
	cx, value := d.page.cx, ""
	d.confirm.Ask(locales.RollTitle(cx, d.name()), d.warn(locales.RollText(cx), d.id), locales.RollShort(cx), func(ctx context.Context) (err error) {
		ctx, cancel := seenThrough(ctx)
		defer cancel()
		value, err = d.client.Roll(ctx, d.owner, d.id)
		return err
	}, func() {
		d.show(issued{title: locales.RolledTitle(cx), value: value})
		value = ""
		d.token.Refetch()
		d.refetch(d.owner)
	})
}

func (d *detail) remove() {
	cx := d.page.cx
	d.confirm.Ask(locales.DeleteTitle(cx, d.name()), d.warn(locales.DeleteText(cx), d.id), kit.DeleteLabel(cx), func(ctx context.Context) error { return d.client.Delete(ctx, d.owner, d.id) }, func() {
		kit.Notify(cx, locales.Deleted(cx))
		d.refetch(d.owner)
		d.nav.Remove(func(r route) bool { return r.token.ID == d.id })
	})
}

func (d *detail) sections(cx *core.Scope) core.Node {
	row := func(title string, value func() string) core.Node { return ui.FormRow{Title: title, Value: value} }
	// some is a row that is there while it has something to say.
	some := func(title string, value func() string) core.Node {
		return core.Show{When: func() bool { return value() != "" }, Then: func(*core.Scope) core.Node { return row(title, value) }}
	}
	or := func(text, none string) string {
		if text == "" {
			return none
		}
		return text
	}
	return kit.Scroll(
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Status(cx), Control: core.HStack(core.Style{Gap: 6}, d.ownBadge(func() string { return d.id }), statusBadge(cx, d.now))},
			some(locales.Value(cx), func() string { return mask(d.now()) }),
			row(locales.LastUsed(cx), func() string { return or(kit.Time(cx, d.now().LastUsed), locales.Never(cx)) }),
			row(locales.Expires(cx), func() string { return or(kit.Time(cx, d.now().Expires), locales.NoExpiry(cx)) }),
			some(locales.ValidFrom(cx), func() string { return kit.Time(cx, d.now().NotBefore) }),
			row(locales.Created(cx), func() string { return kit.Time(cx, d.now().Created) }),
			some(locales.Creator(cx), func() string { return d.now().Creator }),
			some(locales.Provisioner(cx), func() string { return d.now().Provisioner }),
			row(locales.Modified(cx), func() string { return kit.Time(cx, d.now().Modified) }),
			kit.Value(cx, locales.Id(cx), func() string { return d.id }),
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			policies := d.now().Policies
			list := make([]core.Node, len(policies))
			for i, p := range policies {
				list[i] = d.policy(cx, p, d.names)
			}
			return core.VStack(core.Style{Gap: 20}, list...)
		}),
		core.Dynamic(func(cx *core.Scope) core.Node {
			t := d.now()
			rows := []core.Node{}
			if len(t.Allow) > 0 {
				rows = append(rows, ui.FormRow{Title: locales.AllowedIps(cx), Detail: strings.Join(t.Allow, "\n"), TestID: "allowed-ips"})
			}
			if len(t.Deny) > 0 {
				rows = append(rows, ui.FormRow{Title: locales.DeniedIps(cx), Detail: strings.Join(t.Deny, "\n"), TestID: "denied-ips"})
			}
			if len(rows) == 0 {
				rows = append(rows, ui.FormRow{Title: locales.AnyAddress(cx)})
			}
			return ui.FormSection{Title: locales.Addresses(cx), Children: rows}
		}),
	)
}

// policy shows what a policy allows or denies, and on what.
func (p *page) policy(cx *core.Scope, policy Policy, names *core.Resource[map[string]string]) core.Node {
	title := locales.Allowed(cx)
	if policy.Deny {
		title = locales.Denied(cx)
	}
	rows := []core.Node{ui.FormRow{Title: locales.On(cx), DetailFunc: func() string {
		known, _ := names.Get()
		list := make([]string, len(policy.Resources))
		for i, r := range policy.Resources {
			list[i] = resourceText(cx, r, known)
		}
		return strings.Join(list, "\n")
	}}}
	for _, product := range products(policy.Groups) {
		levels := make([]string, 0, 2)
		for _, g := range product.groups {
			if _, level := g.Product(); level != Allowed {
				levels = append(levels, levelText(cx, level))
			}
		}
		rows = append(rows, ui.FormRow{Title: product.name, Value: func() string { return strings.Join(levels, ", ") }})
	}
	return ui.FormSection{Title: title, Children: rows}
}

func resourceText(cx *core.Scope, r Resource, names map[string]string) string {
	called := func(id string) string {
		if name := names[id]; name != "" {
			return name
		}
		return id
	}
	scope, id := kindOf(r.Name)
	switch account, in := kindOf(r.In); {
	case account == ScopeAccount && scope == ScopeZone && id == "*":
		return locales.ZonesOf(cx, called(in))
	case r.In != "":
		return r.In + " " + r.Name
	case scope == ScopeAccount && id == "*":
		return locales.AllAccounts(cx)
	case scope == ScopeZone && id == "*":
		return locales.AllZones(cx)
	case scope == ScopeUser:
		return locales.ThisUser(cx)
	case scope != "":
		return called(id)
	}
	return r.Name
}

func levelText(cx *core.Scope, l Level) string {
	switch l {
	case Read:
		return locales.Read(cx)
	case Edit:
		return locales.Write(cx)
	}
	return locales.Allow(cx)
}

// product is the groups about one thing, reading before editing.
type product struct {
	name   string
	groups []Group
}

// products gathers groups by what they are about, in the order of its name.
func products(groups []Group) []product {
	var list []product
	for _, g := range groups {
		name, _ := g.Product()
		i := slices.IndexFunc(list, func(p product) bool { return p.name == name })
		if i < 0 {
			i = len(list)
			list = append(list, product{name: name})
		}
		list[i].groups = append(list[i].groups, g)
	}
	rank := func(g Group) int { _, l := g.Product(); return slices.Index([]Level{Read, Edit, Allowed}, l) }
	for _, p := range list {
		slices.SortStableFunc(p.groups, func(a, b Group) int { return rank(a) - rank(b) })
	}
	slices.SortStableFunc(list, func(a, b product) int { return input.CompareFold(a.name, b.name) })
	return list
}
