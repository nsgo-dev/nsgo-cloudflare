package members

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/members/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists who is in an account, shows what each may do, and invites people, changes their roles and removes them. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the member with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the stack: the list when it is zero, the page of member, or the form that changes their roles, or invites someone new.
type route struct {
	member Member
	edit   bool
	// saved receives what a changed member then is.
	saved func(Member)
	// reload reads the member again after a change that may have been made though its answer never came.
	reload func()
}

// page is the view's state: the list, and what its pages share.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	members *core.Resource[[]Member]
	// me is the UserID of the person signed in.
	me      *core.Resource[string]
	query   *core.Signal[string]
	confirm *kit.Confirm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx)}
	p.members = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Member, error) {
		return p.client.List(ctx, v.AccountID)
	})
	p.me = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (string, error) { return p.client.Me(ctx) })
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.members, func(m Member) route { return route{member: m} }), func(r route) kit.Item { return kit.Item{ID: r.member.ID, Name: r.member.Email} })
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			switch {
			case r.edit:
				return newForm(p, cx, r).screen(cx)
			case r.member.ID != "":
				return newDetail(p, cx, r.member).screen(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.list(cx)
		}),
		p.confirm,
	}}
}

func (p *page) list(cx *core.Scope) base.NavPage {
	refresh := func() {
		p.me.Refetch()
		p.members.Refetch()
	}
	shown := func() []Member {
		q := p.query.Get()
		members, _ := p.members.Get()
		return slices.DeleteFunc(slices.Clone(members), func(m Member) bool { return !kit.Matches(q, m.Name(), m.Email, rolesText(m)) })
	}
	export := kit.ExportItem(cx, "members", p.members, []string{"name", "email", "status", "roles", "two_factor", "id"}, shown, func(m Member) []string {
		factor := ""
		if m.Status == Accepted {
			factor = strconv.FormatBool(m.TwoFactor)
		}
		return []string{m.Name(), m.Email, string(m.Status), rolesText(m), factor, m.ID}
	})
	invite := kit.New(ui.Button{Text: locales.InviteShort(cx), Icon: lucide.UserPlus, TestID: "invite", OnPress: func() { p.nav.Push(route{edit: true}) }})
	body := kit.Async[[]Member]{Resource: p.members, IsEmpty: func(l []Member) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Users, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, _ func() []Member) core.Node {
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Member]{TestID: "member", Label: locales.Title(cx), Rows: shown, Key: func(m Member) string { return m.ID },
					OnOpen: func(m Member) { p.nav.Push(route{member: m}) },
					Name: func(m Member) string {
						if p.isMe(m) {
							return m.Name() + ", " + locales.You(cx)
						}
						return m.Name()
					},
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Columns: []kit.Column[Member]{
						{Title: locales.Name(cx), Flex: 3, Compare: kit.ByText(Member.Name), Text: Member.Name, Cell: func(cx *core.Scope, row func() Member) core.Node {
							return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)},
								core.Text{ContentFunc: func() string { return row().Name() }, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
								p.youBadge(row))
						}},
						// Beside long roles on a phone neither could be read; the member's page has it.
						{Title: locales.Email(cx), Flex: 3, Wide: true, Text: func(m Member) string {
							if m.Email == m.Name() {
								return ""
							}
							return m.Email
						}},
						{Title: locales.Roles(cx), Flex: 3, Text: rolesText},
						{Title: locales.TwoFactorShort(cx), Width: 64, Wide: true, Text: func(m Member) string { return twoFactorText(cx, m) }},
						{Title: locales.Status(cx), Width: 88, Trailing: true, Text: func(m Member) string { return statusText(cx, m.Status) }, Cell: statusBadge},
					}})
		}}
	return kit.Page{Title: locales.Title(cx), TestID: "members", Body: body, Actions: []core.Node{kit.Refresh(cx, p.members.Loading, refresh), kit.DashboardMenu(cx, kit.DashMembers.In(p.AccountID), export), invite}}.Screen(cx)
}

func rolesText(m Member) string {
	var names []string
	for _, r := range m.Roles() {
		names = append(names, r.Name)
	}
	return strings.Join(names, ", ")
}

// twoFactorText is empty for someone invited, of whom Cloudflare does not say.
func twoFactorText(cx *core.Scope, m Member) string {
	if m.Status != Accepted {
		return ""
	}
	return kit.OnOff(cx, m.TwoFactor)
}

func statusText(cx *core.Scope, s Status) string {
	switch s {
	case Accepted:
		return locales.Active(cx)
	case Pending:
		return locales.Invited(cx)
	case Rejected:
		return locales.Declined(cx)
	}
	return string(s)
}

func statusBadge(cx *core.Scope, member func() Member) core.Node {
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { return statusText(cx, member().Status) }, TestID: "status", VariantFunc: func() ui.BadgeVariant {
		switch member().Status {
		case Accepted:
			return ui.BadgeSuccess
		case Pending:
			return ui.BadgeWarn
		}
		return ui.BadgeNeutral
	}}}}
}

// isMe reports whether m is the person signed in, as far as that is known.
func (p *page) isMe(m Member) bool {
	me, _ := p.me.Get()
	return me != "" && me == m.UserID
}

// youBadge marks the person signed in.
func (p *page) youBadge(member func() Member) core.Node {
	return core.Show{When: func() bool { return p.isMe(member()) }, Then: func(cx *core.Scope) core.Node {
		return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{Text: locales.You(cx), Variant: ui.BadgeAccent, TestID: "you"}}}
	}}
}

// self reports whether m is the person signed in, and whether that is known.
func (p *page) self(m Member) (self, known bool) {
	core.Untracked(p.cx, func() struct{} {
		_, ok := p.me.Get()
		known = ok && p.me.State() != core.ResourceErrored
		self = known && p.isMe(m)
		return struct{}{}
	})
	return self, known
}

// lastSuper reports whether m is the only one who can do everything in the account, as far as the list says.
func (p *page) lastSuper(m Member) bool {
	list := core.Untracked(p.cx, func() []Member { l, _ := p.members.Get(); return l })
	return m.Status == Accepted && m.Super() && len(list) > 0 && !slices.ContainsFunc(list, func(o Member) bool { return o.ID != m.ID && o.Status == Accepted && o.Super() })
}
