package members

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/members/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// detail is a member's page.
type detail struct {
	*page
	cx     *core.Scope
	id     string
	member *core.Resource[Member]
	names  *core.Resource[map[string]string]
}

func newDetail(p *page, cx *core.Scope, m Member) *detail {
	d := &detail{page: p, cx: cx, id: m.ID}
	d.member = core.NewResourceWithValue(cx, m, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Member, error) {
		return p.client.Get(ctx, p.AccountID, d.id)
	})
	d.names = p.namesOf(cx, func() []Policy { return d.now().Policies })
	return d
}

// maxNamed is the most domains looked up for their names, one request each.
const maxNamed = 25

// namesOf loads what the domains of policies are called. Those it cannot find out go by their IDs.
func (p *page) namesOf(cx *core.Scope, policies func() []Policy) *core.Resource[map[string]string] {
	return core.NewResource(cx, func() (string, bool) {
		var ids []string
		for _, policy := range policies() {
			for _, s := range policy.Scopes {
				for _, o := range s.Objects {
					if id, ok := strings.CutPrefix(o, zoneKey+"."); ok && id != everything && !slices.Contains(ids, id) && len(ids) < maxNamed {
						ids = append(ids, id)
					}
				}
			}
		}
		return strings.Join(ids, " "), len(ids) > 0
	}, func(ctx context.Context, ids string, _ core.ResourceInfo) (map[string]string, error) {
		names := map[string]string{}
		for _, id := range strings.Fields(ids) {
			if name, err := p.client.ZoneName(ctx, id); err == nil {
				names[id] = name
			}
		}
		return names, ctx.Err()
	})
}

func (d *detail) now() Member {
	m, _ := d.member.Get()
	return m
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	edit := ui.Button{Text: locales.EditShort(cx), Variant: ui.ButtonSecondary, TestID: "edit", OnPress: func() {
		d.nav.Push(route{member: core.Untracked(cx, d.now), edit: true, saved: func(m Member) { kit.Settle(d.cx, d.member, m) }, reload: d.member.Refetch})
	}}
	body := kit.Async[Member]{Resource: d.member, Then: func(cx *core.Scope, _ func() Member) core.Node { return d.sections(cx) }}
	return kit.Page{TitleFunc: func() string { return d.now().Name() }, Body: body, Back: func() { d.nav.Pop(1) }, TestID: "member-page",
		Actions: []core.Node{kit.Refresh(cx, d.member.Loading, d.member.Refetch), d.menu(cx), edit}}.Screen(cx)
}

func (d *detail) menu(cx *core.Scope) core.Node {
	invited := func() bool { return !d.isMe(d.now()) && d.now().Status != Accepted }
	remove := func() string {
		switch {
		case d.isMe(d.now()):
			return locales.Leave(cx)
		case invited():
			return locales.Withdraw(cx)
		}
		return locales.Remove(cx)
	}
	return kit.MoreWhile(locales.More(cx),
		kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashMembers.In(d.AccountID))},
		kit.Choice{When: func() bool { return invited() && len(d.now().Policies) > 0 }, Item: ui.MenuItem{Text: locales.InviteAgain(cx), Icon: lucide.Send, TestID: "again", OnSelect: d.again}},
		kit.Choice{When: func() bool { return true }, Item: ui.MenuItem{TextFunc: remove, Icon: lucide.UserMinus, Variant: ui.MenuItemDanger, TestID: "remove", OnSelect: d.remove}})
}

// close takes the member's page away. The answer that ends it may come after its question was closed and another page opened, which stays.
func (d *detail) close() {
	d.nav.Remove(func(r route) bool { return r.member.ID == d.id })
}

// again asks, and sends the invitation again.
func (d *detail) again() {
	cx, m := d.page.cx, core.Untracked(d.cx, d.now)
	accepted, withdrawn := locales.AlreadyIn(cx), locales.Withdrawn(cx)
	d.confirm.AskPlain(locales.AgainTitle(cx, m.Email), locales.AgainText(cx), locales.Send(cx), func(ctx context.Context) error {
		// Closing the question must not stop it between withdrawing the old invitation and sending the new one.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		_, err := d.client.InviteAgain(ctx, d.AccountID, m)
		switch {
		case errors.Is(err, ErrAccepted):
			cx.Post(d.members.Refetch)
			return errors.New(accepted)
		case errors.Is(err, ErrWithdrawn):
			cx.Post(d.members.Refetch)
			return errors.New(kit.Sentences(withdrawn, session.Message(err)))
		}
		return err
	}, func() {
		// The new invitation makes them another member.
		kit.Notify(cx, locales.Sent(cx))
		d.members.Refetch()
		d.close()
	})
}

// remove asks in words that say who goes, and what of theirs.
func (d *detail) remove() {
	cx, m := d.page.cx, core.Untracked(d.cx, d.now)
	self, known := d.self(m)
	title, text, action, done := locales.RemoveTitle(cx, m.Name()), locales.RemoveText(cx), locales.RemoveShort(cx), locales.Removed(cx)
	switch {
	case self:
		title, text, action, done = locales.LeaveTitle(cx), locales.LeaveText(cx), locales.LeaveShort(cx), locales.Left(cx)
	case m.Status != Accepted:
		title, text, action, done = locales.WithdrawTitle(cx, m.Email), locales.WithdrawText(cx), locales.WithdrawShort(cx), locales.WithdrawDone(cx)
	case !known:
		text = kit.Sentences(text, locales.MaybeYou(cx))
	}
	if d.lastSuper(m) {
		text = kit.Sentences(text, locales.LastSuper(cx))
	}
	work := func(ctx context.Context) error { return d.client.Remove(ctx, d.AccountID, d.id) }
	after := func() {
		kit.Notify(cx, done)
		d.members.Refetch()
		d.close()
	}
	if self {
		d.confirm.AskTyped(m.Email, title, text, action, work, after)
		return
	}
	d.confirm.Ask(title, text, action, work, after)
}

func (d *detail) sections(cx *core.Scope) core.Node {
	return kit.Scroll(
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Status(cx), Control: core.HStack(core.Style{Gap: 6}, d.youBadge(d.now), statusBadge(cx, d.now))},
			kit.Value(cx, locales.Email(cx), func() string { return d.now().Email }),
			core.Show{When: func() bool { return twoFactorText(cx, d.now()) != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.TwoFactor(cx), Value: func() string { return twoFactorText(cx, d.now()) }, TestID: "two-factor"}
			}},
			kit.Value(cx, locales.Id(cx), func() string { return d.id }),
		}},
		core.Dynamic(func(cx *core.Scope) core.Node { return policies(cx, d.now().Policies, d.names) }),
	)
}

// policies shows what each of list allows or denies, under what it is about.
func policies(cx *core.Scope, list []Policy, names *core.Resource[map[string]string]) core.Node {
	parts := make([]core.Node, len(list))
	for i, p := range list {
		rows := make([]core.Node, len(p.Roles))
		for i, r := range p.Roles {
			rows[i] = ui.FormRow{Title: r.Name, Detail: r.Description}
		}
		parts[i] = ui.FormSection{TestID: "policy", Children: rows, TitleFunc: func() string {
			known, _ := names.Get()
			on := scopesText(cx, p, known)
			if p.Deny {
				return locales.DeniedOn(cx, on)
			}
			return on
		}}
	}
	return core.VStack(core.Style{Gap: 20}, parts...)
}

// scopesText names what p is about.
func scopesText(cx *core.Scope, p Policy, names map[string]string) string {
	if p.Whole() {
		return locales.WholeAccount(cx)
	}
	var list []string
	for _, s := range p.Scopes {
		for _, o := range s.Objects {
			name := o
			if id, ok := strings.CutPrefix(o, zoneKey+"."); ok {
				name = id
				if names[id] != "" {
					name = names[id]
				}
			}
			switch {
			case s.whole():
				name = locales.WholeAccount(cx)
			case o == everything:
				name = s.Name
			case name == everything:
				name = locales.AllDomains(cx)
			}
			if !slices.Contains(list, name) {
				list = append(list, name)
			}
		}
	}
	return strings.Join(list, ", ")
}
