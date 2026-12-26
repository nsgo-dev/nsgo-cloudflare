package email

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email/locales"
)

// addressForm is the dialog that adds a destination address, and the one that shows one.
type addressForm struct {
	open, info *core.Signal[bool]
	email      *core.Signal[string]
	shown      *core.Signal[Address]
}

func newAddressForm(cx *core.Scope) addressForm {
	return addressForm{open: core.NewSignal(cx, false), info: core.NewSignal(cx, false), email: core.NewSignal(cx, ""), shown: core.NewSignal(cx, Address{})}
}

// ask opens the dialog that adds an address.
func (f *addressForm) ask() {
	f.email.Set("")
	f.open.Set(true)
}

// isAddress reports whether s can be an email address.
func isAddress(s string) bool {
	name, host, ok := strings.Cut(s, "@")
	return ok && name != "" && strings.Contains(strings.Trim(host, "."), ".") && !strings.ContainsAny(s, " \t")
}

func addressState(cx *core.Scope, a Address) string {
	if a.Verified.IsZero() {
		return locales.Pending(cx)
	}
	return locales.Verified(cx)
}

func (p *page) destinationsView(cx *core.Scope) core.Node {
	return kit.Async[[]Address]{Resource: p.addresses, IsEmpty: func(l []Address) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Mail, Title: locales.NoDestinations(cx), TestID: "no-destinations"},
		Then: func(cx *core.Scope, get func() []Address) core.Node {
			return kit.Table[Address]{TestID: "destination", Label: locales.Destinations(cx), Rows: get, Key: func(a Address) string { return a.ID },
				OnOpen: func(a Address) {
					p.address.shown.Set(a)
					p.address.info.Set(true)
				},
				Columns: []kit.Column[Address]{
					{Title: locales.Email(cx), Flex: 3, Text: func(a Address) string { return a.Email }},
					{Title: locales.Added(cx), Flex: 1, Text: func(a Address) string { return kit.Ago(cx, a.Created) }},
					{Title: locales.State(cx), Width: 96, Trailing: true, Text: func(a Address) string { return addressState(cx, a) }, Cell: func(cx *core.Scope, row func() Address) core.Node {
						return badge("", func() string { return addressState(cx, row()) }, func() ui.BadgeVariant {
							if row().Verified.IsZero() {
								return ui.BadgeWarn
							}
							return ui.BadgeSuccess
						})
					}},
				}}
		}}
}

func (p *page) addressDialog(cx *core.Scope) core.Node {
	f := &p.address
	email := func() string { return strings.TrimSpace(input.Narrow(f.email.Get())) }
	var made Address
	return kit.Form{Open: f.open, Title: locales.AddAddress(cx), Action: locales.AddAddress(cx), TestID: "address-form",
		Reload: p.addresses.Refetch,
		Fields: []core.Node{kit.TextField(locales.Email(cx), f.email, ui.Input{Placeholder: "you@example.net", AutoFocus: true, KeyboardType: core.KeyboardEmail, MaxLength: MaxAddress, TestID: "address-email"})},
		Valid:  func() bool { return isAddress(email()) },
		Submit: func() func(ctx context.Context) error {
			to := core.Untracked(p.cx, email)
			return func(ctx context.Context) (err error) {
				made, err = p.client.AddAddress(ctx, p.AccountID, to)
				return err
			}
		},
		Done: func() {
			if made.Verified.IsZero() {
				kit.Notify(p.cx, locales.Sent(p.cx, made.Email))
			}
			p.addresses.Refetch()
		}}
}

func (p *page) addressInfo(cx *core.Scope) core.Node {
	a := p.address.shown.Get()
	rows := []core.Node{ui.FormRow{Title: locales.Added(cx), Value: func() string { return kit.Time(cx, a.Created) }}}
	info := kit.Info{Open: p.address.info, Title: a.Email, TestID: "address-info"}
	if a.Verified.IsZero() {
		info.Text = locales.NotConfirmed(cx)
	} else {
		rows = append(rows, ui.FormRow{Title: locales.Verified(cx), Value: func() string { return kit.Time(cx, a.Verified) }})
	}
	info.Children = []core.Node{ui.FormSection{Children: rows}}
	info.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "address-delete", OnPress: func() {
		p.address.info.Set(false)
		p.confirm.Ask(locales.DeleteAddressTitle(p.cx, a.Email), locales.DeleteAddressText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteAddress(ctx, p.AccountID, a.ID) }, func() {
			kit.Notify(p.cx, locales.AddressDeleted(p.cx))
			p.addresses.Refetch()
			p.rules.Refetch()
		})
	}}
	return info
}
