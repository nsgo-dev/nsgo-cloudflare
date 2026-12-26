package console

import (
	"context"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// accountInfo is a button beside the account's name for the dialog with the account's ID and what the session signs in with.
type accountInfo struct {
	session *session.Session
	account func() session.Account
}

// Render implements core.Node.
func (a accountInfo) Render(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	// Each opening asks again: a token can be turned off or given a new end at any time.
	credential := core.NewResource(cx, func() (string, bool) { return a.account().ID, open.Get() }, func(ctx context.Context, id string, _ core.ResourceInfo) (session.Credential, error) {
		return a.session.Credential(ctx, id)
	})
	return core.Group{
		ui.IconButton{Icon: lucide.Info, Label: locales.AccountDetails(cx), TestID: "account-details", OnPress: func() { open.Set(true) }},
		core.Dynamic(func(cx *core.Scope) core.Node {
			account := a.account()
			return kit.Info{Open: open, Title: account.Name, TestID: "account-info", Children: []core.Node{
				ui.FormSection{Children: []core.Node{
					// The ID has no room beside its title on a phone.
					ui.FormRow{Title: locales.AccountID(cx), Detail: account.ID, DetailStyle: core.Style{FontFamily: ui.Mono, FontSize: 11}, TestID: "account-id",
						Control: kit.CopyButton(cx, locales.AccountID(cx), func() string { return account.ID })},
				}},
				kit.Async[session.Credential]{Resource: credential, Style: core.Style{Padding: core.All(core.Zero), FlexGrow: 0}, Then: func(cx *core.Scope, get func() session.Credential) core.Node {
					return core.Dynamic(func(cx *core.Scope) core.Node { return credentialSection(cx, get()) })
				}},
			}}
		}),
	}
}

// soon is how long before its end a token's expiry is said as the time that is left.
const soon = 30 * 24 * time.Hour

func credentialSection(cx *core.Scope, c session.Credential) core.Node {
	row := func(title, value string) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return value }}
	}
	kind := locales.UserToken(cx)
	switch {
	case c.GlobalKey:
		kind = locales.GlobalKey(cx)
	case c.AccountID != "":
		kind = locales.AccountToken(cx)
	}
	rows := []core.Node{row(locales.CredentialKind(cx), kind)}
	if c.Name != "" {
		rows = append(rows, row(locales.TokenName(cx), c.Name))
	}
	if c.Email != "" {
		rows = append(rows, row(locales.User(cx), c.Email))
	}
	if !c.GlobalKey {
		expires := ui.FormRow{Title: locales.Expires(cx), Value: func() string { return locales.NoExpiry(cx) }, TestID: "credential-expires"}
		if !c.Expires.IsZero() {
			expires.Value = func() string { return kit.Date(cx, c.Expires.Local(), "yMMMd") }
			if time.Until(c.Expires) < soon {
				expires.DetailFunc = func() string { return kit.FromNow(cx, c.Expires) }
			}
		}
		rows = append(rows, ui.FormRow{Title: locales.Status(cx), Control: tokenStatus(cx, c.State(time.Now()))}, expires)
	}
	return ui.FormSection{Title: locales.SignedInWith(cx), Children: rows, TestID: "credential"}
}

func tokenStatus(cx *core.Scope, s session.TokenStatus) core.Node {
	text, look := string(s), ui.BadgeNeutral
	switch s {
	case session.TokenActive:
		text, look = locales.Active(cx), ui.BadgeSuccess
	case session.TokenDisabled:
		text = locales.Disabled(cx)
	case session.TokenExpired:
		text, look = locales.Expired(cx), ui.BadgeWarn
	}
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{Text: text, Variant: look, TestID: "credential-status"}}}
}
