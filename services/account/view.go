package account

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/account/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows and changes an account's settings, the signed-in user's profile, and the accounts they are in or invited to. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Back, when set, puts a back button before the title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// tab is what the page shows.
type tab uint8

const (
	accountTab tab = iota
	profileTab
	membershipsTab
)

// loaded is what a tab about the user shows, or that the session may not see it.
type loaded[T any] struct {
	value  T
	locked bool
}

// joined are the accounts the user is in, and those they are invited to.
type joined struct {
	in      []Membership
	invited []Invitation
}

// page is the view's state.
type page struct {
	View
	cx          *core.Scope
	client      *Client
	tab         *core.Signal[tab]
	account     *core.Resource[Account]
	profile     *core.Resource[loaded[Profile]]
	memberships *core.Resource[loaded[joined]]
	task        *kit.Task
	confirm     *kit.Confirm

	// The dialogs edit copies of was and wasProfile.
	editing, editingProfile                     *core.Signal[bool]
	was                                         *core.Signal[Account]
	wasProfile                                  *core.Signal[Profile]
	name, abuse                                 *core.Signal[string]
	firstName, lastName, country, phone, postal *core.Signal[string]
}

func (v View) build(cx *core.Scope) core.Node {
	text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
	p := &page{View: v, cx: cx, client: NewClient(v.Session), tab: core.NewSignal(cx, accountTab), task: kit.NewTask(cx), confirm: kit.NewConfirm(cx),
		editing: core.NewSignal(cx, false), editingProfile: core.NewSignal(cx, false), was: core.NewSignal(cx, Account{}), wasProfile: core.NewSignal(cx, Profile{}), name: text(), abuse: text(), firstName: text(), lastName: text(), country: text(), phone: text(), postal: text()}
	p.account = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Account, error) {
		return p.client.Account(ctx, v.AccountID)
	})
	p.profile = kit.NewResource(cx, v.Session, "", nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (loaded[Profile], error) {
		u, err := p.client.Profile(ctx)
		return unlocked(u, err)
	})
	p.memberships = kit.NewResource(cx, v.Session, "", nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (loaded[joined], error) {
		in, invited, err := p.client.Memberships(ctx)
		return unlocked(joined{in, invited}, err)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{p.screen(cx), p.accountForm(cx), p.profileForm(cx), p.confirm}}
}

// codeUnauthorized is Cloudflare's code for a request that credentials it knows may not make.
const codeUnauthorized = 9109

// unlocked is value, or locked when err says that the session is good, but not for the user's own things.
func unlocked[T any](value T, err error) (loaded[T], error) {
	locked := session.KindOf(err) == session.KindForbidden
	if e, ok := session.AsAPIError(err); ok && session.KindOf(err) == session.KindSignedOut {
		locked = slices.ContainsFunc(e.Problems, func(p session.Problem) bool {
			return p.Code == session.CodeAuthentication || p.Code == codeUnauthorized
		})
	}
	if locked {
		return loaded[T]{locked: true}, nil
	}
	return loaded[T]{value: value}, err
}

func (p *page) screen(cx *core.Scope) core.Node {
	tabs := ui.Tabs[tab]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.tab.Set, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[tab]{
		{Value: accountTab, Label: locales.Account(cx), TestID: "tab-account"},
		{Value: profileTab, Label: locales.Profile(cx), TestID: "tab-profile"},
		{Value: membershipsTab, TestID: "tab-memberships", LabelFunc: func() string {
			if l, _ := p.memberships.Get(); len(l.value.invited) > 0 {
				return locales.Memberships(cx) + " " + kit.Count(cx, float64(len(l.value.invited)))
			}
			return locales.Memberships(cx)
		}},
	}}
	body := core.VStack(ui.FillRest,
		core.View{Style: core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{tabs}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch p.tab.Get() {
			case profileTab:
				return p.profileView(cx)
			case membershipsTab:
				return p.membershipsView(cx)
			}
			return kit.Async[Account]{Resource: p.account, Then: p.accountView}
		}))
	loading := func() bool { return p.account.Loading() || p.profile.Loading() || p.memberships.Loading() }
	refresh := func() {
		p.account.Refetch()
		p.profile.Refetch()
		p.memberships.Refetch()
	}
	edit := core.Dynamic(func(cx *core.Scope) core.Node {
		button := func(open func(), disabled func() bool) core.Node {
			return ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, OnPress: open, Disabled: disabled, TestID: "edit"}
		}
		switch p.tab.Get() {
		case accountTab:
			return button(p.editAccount, func() bool { _, ok := p.account.Get(); return !ok })
		case profileTab:
			return button(p.editProfile, func() bool { l, ok := p.profile.Get(); return !ok || l.locked })
		}
		return core.Group{}
	})
	menu := core.Dynamic(func(cx *core.Scope) core.Node {
		place := map[tab]kit.Place{accountTab: kit.DashConfigurations, profileTab: kit.DashProfile, membershipsTab: kit.DashAccounts}[p.tab.Get()]
		return kit.DashboardMenu(cx, place.In(p.AccountID))
	})
	return kit.Single(cx, kit.Page{Title: locales.Title(cx), Back: p.Back, Body: body, Actions: []core.Node{kit.Refresh(cx, loading, refresh), menu, edit}, TestID: "account"})
}

// lockedNote says what the session needs for something of the user's.
func lockedNote(cx *core.Scope, permission string) core.Node {
	return core.View{TestID: "locked", Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 10, Padding: core.All(kit.Gutter * 2)}, Children: []core.Node{
		core.Icon{SVGFunc: lucide.LockKeyhole, Style: core.Style{Width: core.Pt(28), Height: core.Pt(28), Color: ui.ColorFaint}},
		core.Text{Content: locales.LockedTitle(cx), Style: ui.TypeTitle.Merge(core.Style{TextAlign: core.TextAlignCenter})},
		core.Text{Content: locales.LockedText(cx, permission), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, TextAlign: core.TextAlignCenter, MaxWidth: core.Pt(420)})},
	}}
}

// or is text, or none in its place when it is empty.
func or(text, none string) string {
	if text == "" {
		return none
	}
	return text
}

// some is a row that is there while it has something to say.
func some(title string, value func() string) core.Node {
	return core.Show{When: func() bool { return value() != "" }, Then: func(*core.Scope) core.Node { return ui.FormRow{Title: title, Value: value} }}
}

func (p *page) accountView(cx *core.Scope, get func() Account) core.Node {
	return kit.Scroll(
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Name(cx), Value: func() string { return get().Name }, TestID: "name"},
			ui.FormRow{Title: locales.Abuse(cx), Value: func() string { return or(get().AbuseContact, locales.SuperAdmin(cx)) }, TestID: "abuse"},
			some(locales.Organization(cx), func() string { return get().Organization }),
			some(locales.Type(cx), func() string { return typeText(cx, get().Type) }),
			some(locales.Created(cx), func() string { return kit.Time(cx, get().Created) }),
		}},
		ui.FormSection{Footer: locales.TwoFactorNote(cx), Children: []core.Node{
			ui.FormRow{Title: locales.RequireTwoFactor(cx), Control: ui.Switch{Label: locales.RequireTwoFactor(cx), Checked: func() bool { return get().TwoFactor }, Disabled: p.task.Busy, TestID: "require-two-factor", OnChange: p.requireTwoFactor}},
		}},
	)
}

func typeText(cx *core.Scope, t string) string {
	switch t {
	case "standard":
		return locales.Standard(cx)
	case "enterprise":
		return "Enterprise"
	}
	return t
}

// requireTwoFactor turns the rule on once the user knows whom it shuts out, themselves above all, or off.
func (p *page) requireTwoFactor(on bool) {
	var saved Account
	set := func(ctx context.Context) (err error) {
		saved, err = p.client.UpdateAccount(ctx, p.AccountID, func(a *Account) error { a.TwoFactor = on; return nil })
		return err
	}
	done := func() {
		kit.Settle(p.cx, p.account, saved)
		kit.Notify(p.cx, locales.Saved(p.cx))
	}
	if !on {
		p.task.Run(set, done)
		return
	}
	text := locales.RequireText(p.cx)
	if me := core.Untracked(p.cx, func() loaded[Profile] { l, _ := p.profile.Get(); return l }); me.value.ID == "" {
		text = kit.Sentences(text, locales.RequireMaybeYou(p.cx))
	} else if !me.value.TwoFactor {
		text = kit.Sentences(text, locales.RequireYou(p.cx))
	}
	p.confirm.Ask(locales.RequireTitle(p.cx), text, locales.Require(p.cx), set, done)
}

func (p *page) editAccount() {
	a := core.Untracked(p.cx, func() Account { a, _ := p.account.Get(); return a })
	p.was.Set(a)
	p.name.Set(a.Name)
	p.abuse.Set(a.AbuseContact)
	p.editing.Set(true)
}

func (p *page) accountForm(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := p.was.Get()
		name, abuse := func() string { return strings.TrimSpace(p.name.Get()) }, func() string { return strings.TrimSpace(p.abuse.Get()) }
		var saved Account
		nameField := kit.TextField(locales.Name(cx), p.name, ui.Input{AutoFocus: true, TestID: "account-name", Invalid: func() bool { return len(name()) > nameLimit }})
		nameField.Rule = locales.NameRule(cx)
		return kit.Form{Open: p.editing, Title: locales.EditAccount(cx), TestID: "account-form", Reload: p.account.Refetch,
			Valid: func() bool {
				return ValidName(name()) && (abuse() == "" || strings.Contains(abuse(), "@")) && (name() != old.Name || abuse() != old.AbuseContact)
			},
			Fields: []core.Node{
				nameField,
				kit.TextField(locales.Abuse(cx), p.abuse, ui.Input{Placeholder: locales.SuperAdmin(cx), KeyboardType: core.KeyboardEmail, TestID: "account-abuse"}),
			},
			Submit: func() func(ctx context.Context) error {
				next, changed := old, locales.Changed(p.cx)
				next.Name, next.AbuseContact = core.Untracked(cx, name), core.Untracked(cx, abuse)
				return func(ctx context.Context) (err error) {
					saved, err = p.client.UpdateAccount(ctx, p.AccountID, func(now *Account) error {
						if !set(&now.Name, old.Name, next.Name) || !set(&now.AbuseContact, old.AbuseContact, next.AbuseContact) {
							return errors.New(changed)
						}
						return nil
					})
					return err
				}
			},
			Done: func() {
				kit.Settle(p.cx, p.account, saved)
				kit.Notify(p.cx, locales.Saved(p.cx))
			}}
	})
}

// set puts into now what the form changed from old to next, and reports false when it was changed elsewhere too.
func set(now *string, old, next string) bool {
	if next == old || next == *now {
		return true
	}
	if *now != old {
		return false
	}
	*now = next
	return true
}
