package access

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access/locales"
)

// seatText is what a user takes a seat of.
func seatText(cx *core.Scope, u User) string {
	switch {
	case u.AccessSeat && u.GatewaySeat:
		return "Access, Gateway"
	case u.AccessSeat:
		return "Access"
	case u.GatewaySeat:
		return "Gateway"
	}
	return locales.NoSeat(cx)
}

func lastLogin(cx *core.Scope, u User) string {
	if u.LastLogin.IsZero() {
		return locales.NeverUsed(cx)
	}
	return kit.Ago(cx, u.LastLogin)
}

// usersView is the table of the people who signed in.
func (p *page) usersView(cx *core.Scope) core.Node {
	return kit.Async[[]User]{Resource: p.users, IsEmpty: func(l []User) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Users, Title: locales.NoUsers(cx), TestID: "no-users"},
		Then: func(cx *core.Scope, get func() []User) core.Node {
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterUsers(cx))),
				kit.Table[User]{TestID: "user", Label: locales.Users(cx), Rows: filtered(p, get, func(u User) []string { return []string{u.Email, u.Name} }), Key: func(u User) string { return u.ID }, OnOpen: func(u User) { p.nav.Push(route{user: &u}) }, Empty: p.noMatch(cx),
					Columns: []kit.Column[User]{
						{Title: locales.Email(cx), Flex: 3, Text: User.Label},
						{Title: locales.Name(cx), Flex: 2, Text: func(u User) string { return u.Name }},
						{Title: locales.Seat(cx), Width: 130, Wide: true, Text: func(u User) string { return seatText(cx, u) }},
						{Title: locales.LastLogin(cx), Width: 120, Text: func(u User) string { return lastLogin(cx, u) }},
					}})
		}}
}

// userScreen is the page of one of the people.
func (p *page) userScreen(cx *core.Scope, first User) base.NavPage {
	p.want(tabUsers)
	now := core.NewMemo(cx, func() User {
		list, _ := p.users.Get()
		if i := slices.IndexFunc(list, func(u User) bool { return u.ID == first.ID }); i >= 0 {
			return list[i]
		}
		return first
	})
	sessions := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]UserSession, error) {
		return p.client.UserSessions(ctx, p.AccountID, first.ID)
	})
	open := core.NewSignal(cx, false)
	menu := kit.More(open, locales.More(cx),
		ui.MenuItem{Text: locales.Revoke(cx), Icon: lucide.LogOut, TestID: "revoke", Disabled: func() bool { return now.Get().Email == "" }, OnSelect: func() {
			refused := locales.NotRevoked(p.cx)
			p.confirm.Ask(locales.RevokeTitle(p.cx, first.Label()), locales.RevokeUserText(p.cx), locales.RevokeShort(p.cx), func(ctx context.Context) error {
				err := p.client.RevokeUser(ctx, p.AccountID, first.Email)
				if errors.Is(err, ErrNotRevoked) {
					return errors.New(refused)
				}
				return err
			}, func() {
				kit.Notify(p.cx, locales.Revoked(p.cx))
				sessions.Refetch()
			})
		}},
		core.Show{When: func() bool { u := now.Get(); return u.SeatID != "" && (u.AccessSeat || u.GatewaySeat) }, Then: func(cx *core.Scope) core.Node {
			return ui.MenuItem{Text: locales.FreeSeat(cx), Icon: lucide.UserMinus, Variant: ui.MenuItemDanger, TestID: "free-seat", OnSelect: func() {
				seat := now.GetUntracked().SeatID
				p.confirm.Ask(locales.FreeSeatTitle(p.cx, first.Label()), locales.FreeSeatText(p.cx), locales.FreeSeatShort(p.cx), func(ctx context.Context) error { return p.client.FreeSeat(ctx, p.AccountID, seat) }, func() {
					kit.Notify(p.cx, locales.SeatFreed(p.cx))
					p.users.Refetch()
				})
			}}
		}})
	about := core.Dynamic(func(cx *core.Scope) core.Node {
		u := now.Get()
		var rows []core.Node
		add := func(title, value string) {
			if value != "" {
				rows = append(rows, ui.FormRow{Title: title, Value: func() string { return value }})
			}
		}
		if u.Email != "" {
			rows = append(rows, kit.Value(cx, locales.Email(cx), func() string { return u.Email }))
		}
		add(locales.Name(cx), u.Name)
		add(locales.LastLogin(cx), cmp.Or(kit.Time(cx, u.LastLogin), locales.NeverUsed(cx)))
		add(locales.FirstLogin(cx), kit.Time(cx, u.Created))
		add(locales.Seat(cx), seatText(cx, u))
		add(locales.Devices(cx), kit.Count(cx, float64(u.Devices)))
		return ui.FormSection{Children: rows, TestID: "user-about"}
	})
	lasting := kit.Field{Label: locales.Sessions(cx), Control: kit.Async[[]UserSession]{Resource: sessions, Style: core.Style{Padding: core.All(core.Zero), FlexGrow: 0}, IsEmpty: func(l []UserSession) bool { return len(l) == 0 },
		Empty: core.Text{Content: locales.NoSessions(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "no-sessions"},
		Then: func(cx *core.Scope, get func() []UserSession) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				var rows []core.Node
				for _, s := range get() {
					row := ui.FormRow{Title: cmp.Or(strings.Join(s.Apps, ", "), "Access"), TestID: "user-session"}
					if !s.Started.IsZero() {
						row.Detail = locales.SignedIn(cx, kit.Time(cx, s.Started))
					}
					if !s.Ends.IsZero() {
						row.Control = kit.Aside(func() string { return locales.Ends(cx, kit.FromNow(cx, s.Ends)) })
					}
					rows = append(rows, row)
				}
				return ui.FormSection{Children: rows}
			})
		}}}
	refresh := func() {
		p.users.Refetch()
		sessions.Refetch()
	}
	return kit.Page{TitleFunc: func() string { return now.Get().Label() }, Body: kit.Scroll(about, lasting), Back: func() { p.nav.Pop(1) }, Actions: []core.Node{kit.Refresh(cx, sessions.Loading, refresh), menu}, TestID: "user-page"}.Screen(cx)
}
