package account

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/account/locales"
)

func (p *page) profileView(cx *core.Scope) core.Node {
	return kit.Async[loaded[Profile]]{Resource: p.profile, Then: func(cx *core.Scope, get func() loaded[Profile]) core.Node {
		// Another load may lock or unlock it.
		return core.Show{When: func() bool { return get().locked }, Then: func(cx *core.Scope) core.Node { return lockedNote(cx, locales.UserDetails(cx)) }, Else: func(cx *core.Scope) core.Node {
			row := func(title, testID string, value func(u Profile) string) core.Node {
				return ui.FormRow{Title: title, TestID: testID, Value: func() string { return or(value(get().value), locales.NotSet(cx)) }}
			}
			return kit.Scroll(
				ui.FormSection{Children: []core.Node{
					row(locales.YourName(cx), "your-name", Profile.Name),
					row(locales.Country(cx), "country", func(u Profile) string { return u.Country }),
					row(locales.Phone(cx), "phone", func(u Profile) string { return u.Phone }),
					row(locales.Postal(cx), "postal", func(u Profile) string { return u.PostalCode }),
				}},
				ui.FormSection{Footer: locales.DashboardNote(cx), Children: []core.Node{
					kit.Value(cx, locales.Email(cx), func() string { return get().value.Email }),
					ui.FormRow{Title: locales.TwoFactor(cx), TestID: "two-factor", Value: func() string { return kit.OnOff(cx, get().value.TwoFactor) }, DetailFunc: func() string {
						if get().value.Required {
							return locales.RequiredByAccount(cx)
						}
						return ""
					}},
				}},
				ui.FormSection{Children: []core.Node{kit.Value(cx, locales.UserId(cx), func() string { return get().value.ID })}},
			)
		}}
	}}
}

func (p *page) editProfile() {
	u := core.Untracked(p.cx, func() loaded[Profile] { l, _ := p.profile.Get(); return l }).value
	p.wasProfile.Set(u)
	for field, text := range map[*core.Signal[string]]string{p.firstName: u.FirstName, p.lastName: u.LastName, p.country: u.Country, p.phone: u.Phone, p.postal: u.PostalCode} {
		field.Set(text)
	}
	p.editingProfile.Set(true)
}

func (p *page) profileForm(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := p.wasProfile.Get()
		next := func() Profile {
			u := old
			u.FirstName, u.LastName, u.Country, u.Phone, u.PostalCode = strings.TrimSpace(p.firstName.Get()), strings.TrimSpace(p.lastName.Get()), strings.TrimSpace(p.country.Get()), strings.TrimSpace(p.phone.Get()), strings.TrimSpace(p.postal.Get())
			return u
		}
		var saved Profile
		return kit.Form{Open: p.editingProfile, Title: locales.EditProfile(cx), TestID: "profile-form", Reload: p.profile.Refetch,
			Valid: func() bool { return next() != old },
			Fields: []core.Node{
				kit.TextField(locales.FirstName(cx), p.firstName, ui.Input{AutoFocus: true, MaxLength: maxName, TestID: "first-name"}),
				kit.TextField(locales.LastName(cx), p.lastName, ui.Input{MaxLength: maxName, TestID: "last-name"}),
				kit.TextField(locales.Country(cx), p.country, ui.Input{MaxLength: maxCountry, TestID: "form-country"}),
				kit.TextField(locales.Phone(cx), p.phone, ui.Input{KeyboardType: core.KeyboardPhone, MaxLength: maxPhone, TestID: "form-phone"}),
				kit.TextField(locales.Postal(cx), p.postal, ui.Input{MaxLength: maxPostal, TestID: "form-postal"}),
			},
			Submit: func() func(ctx context.Context) error {
				to := core.Untracked(cx, next)
				return func(ctx context.Context) (err error) {
					saved, err = p.client.UpdateProfile(ctx, old, to)
					return err
				}
			},
			Done: func() {
				kit.Settle(p.cx, p.profile, loaded[Profile]{value: saved})
				kit.Notify(p.cx, locales.ProfileSaved(p.cx))
			}}
	})
}

func (p *page) membershipsView(cx *core.Scope) core.Node {
	return kit.Async[loaded[joined]]{Resource: p.memberships, Then: func(cx *core.Scope, get func() loaded[joined]) core.Node {
		return core.Show{When: func() bool { return get().locked }, Then: func(cx *core.Scope) core.Node { return lockedNote(cx, locales.MembershipsEdit(cx)) }, Else: func(cx *core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				now := get().value
				if len(now.in)+len(now.invited) == 0 {
					return kit.Blank{Icon: lucide.Building, Title: locales.NoMembership(cx), TestID: "no-membership"}
				}
				var parts []core.Node
				if len(now.invited) > 0 {
					rows := make([]core.Node, len(now.invited))
					for i, one := range now.invited {
						rows[i] = p.invitation(cx, one)
					}
					parts = append(parts, ui.FormSection{Title: locales.Invitations(cx), Children: rows})
				}
				if len(now.in) > 0 {
					rows := make([]core.Node, len(now.in))
					for i, one := range now.in {
						rows[i] = p.membership(cx, one)
					}
					parts = append(parts, ui.FormSection{Title: locales.Accounts(cx), Children: rows})
				}
				return kit.Scroll(parts...)
			})
		}}
	}}
}

// lines are those of parts that say something, one under the other.
func lines(parts ...string) string {
	var list []string
	for _, p := range parts {
		if p != "" {
			list = append(list, p)
		}
	}
	return strings.Join(list, "\n")
}

func (p *page) invitation(cx *core.Scope, i Invitation) core.Node {
	from, expires, second := "", "", ""
	if i.From != "" {
		from = locales.InvitedBy(cx, i.From)
	}
	if !i.Expires.IsZero() {
		expires = locales.ExpiresOn(cx, i18n.FormatDate(cx.Env().Language(), i.Expires.Local(), i18n.DateOptions{Skeleton: "yMMMd"}))
	}
	if i.TwoFactor {
		second = locales.NeedsTwoFactor(cx)
	}
	return ui.FormRow{Title: i.Account, Detail: lines(strings.Join(i.Roles, ", "), from, expires, second), TestID: "invitation",
		Below: core.HStack(core.Style{Gap: 8, Padding: core.Edges{Top: 6, Bottom: 2}},
			ui.Button{Text: locales.Accept(cx), Label: locales.AcceptFrom(cx, i.Account), Size: ui.SizeSmall, Busy: p.task.Busy, TestID: "accept", OnPress: func() {
				p.task.Run(func(ctx context.Context) error { return p.client.Answer(ctx, i, true) }, func() {
					kit.Notify(p.cx, locales.Joined(p.cx, i.Account))
					p.memberships.Refetch()
				})
			}},
			ui.Button{Text: locales.Decline(cx), Label: locales.DeclineFrom(cx, i.Account), Size: ui.SizeSmall, Variant: ui.ButtonSecondary, Disabled: p.task.Busy, TestID: "decline", OnPress: func() {
				p.confirm.Ask(locales.DeclineTitle(p.cx, i.Account), locales.DeclineText(p.cx), locales.Decline(p.cx), func(ctx context.Context) error { return p.client.Answer(ctx, i, false) }, func() {
					kit.Notify(p.cx, locales.Declined(p.cx))
					p.memberships.Refetch()
				})
			}})}
}

func (p *page) membership(cx *core.Scope, m Membership) core.Node {
	api := ""
	if m.API != nil {
		api = locales.ApiAccess(cx, kit.OnOff(cx, *m.API))
	}
	return ui.FormRow{Title: m.Account, Detail: lines(strings.Join(m.Roles, ", "), api), TestID: "membership",
		Control: ui.IconButton{Icon: lucide.LogOut, Label: locales.LeaveAccount(cx, m.Account), Disabled: p.task.Busy, TestID: "leave", OnPress: func() {
			text := locales.LeaveText(p.cx)
			if m.AccountID == p.AccountID {
				text = locales.LeaveThisText(p.cx)
			}
			p.confirm.AskTyped(m.Account, locales.LeaveTitle(p.cx, m.Account), text, locales.Leave(p.cx), func(ctx context.Context) error { return p.client.Leave(ctx, m.ID) }, func() {
				kit.Notify(p.cx, locales.Left(p.cx, m.Account))
				p.memberships.Refetch()
			})
		}}}
}
