package registrar

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/registrar/locales"
)

// detail is a registered domain's page.
type detail struct {
	*page
	cx       *core.Scope
	name     string
	domain   *core.Resource[Domain]
	contacts *core.Resource[[]Contact]
	// purchase is how far the registration is while that is under way.
	purchase *core.Resource[*Purchase]
	confirm  *kit.Confirm
}

func newDetail(p *page, cx *core.Scope, first Domain) *detail {
	d := &detail{page: p, cx: cx, name: first.Name, confirm: kit.NewConfirm(cx)}
	d.domain = core.NewResourceWithValue(cx, first, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Domain, error) {
		return p.client.Get(ctx, p.AccountID, first.Name)
	})
	d.contacts = kit.NewResource(cx, p.Session, p.AccountID+"/"+first.Name, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Contact, error) {
		return p.client.Contacts(ctx, p.AccountID, first.Name)
	})
	d.purchase = core.NewResource(cx, func() (time.Time, bool) { now, _ := d.domain.Get(); return now.Registered, now.Status == Registering }, func(ctx context.Context, _ time.Time, _ core.ResourceInfo) (*Purchase, error) {
		return p.client.Underway(ctx, p.AccountID, first.Name)
	})
	return d
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	body := kit.Async[Domain]{Resource: d.domain, Then: func(cx *core.Scope, get func() Domain) core.Node {
		value := func(title, id string, text func() string) core.Node {
			return ui.FormRow{Title: title, Value: text, TestID: id}
		}
		either := func(is func() bool, yes, no string) func() string {
			return func() string {
				if is() {
					return yes
				}
				return no
			}
		}
		return kit.Scroll(
			core.HStack(core.Style{Gap: 8}, badge(cx, get)),
			core.Show{When: func() bool { return get().Status == Registering && d.underway() != nil }, Then: func(cx *core.Scope) core.Node {
				return ui.FormSection{Children: []core.Node{progress(cx, d.underway, nil)}}
			}},
			ui.FormSection{Title: locales.Registration(cx), Children: []core.Node{
				ui.FormRow{Title: locales.Expires(cx), DetailFunc: func() string { return kit.FromNow(cx, get().Expires) }, Value: func() string { return day(cx, get().Expires) }, TestID: "expires"},
				value(locales.Registered(cx), "registered", func() string { return day(cx, get().Registered) }),
				ui.FormRow{Title: locales.AutoRenew(cx), Control: ui.Switch{Label: locales.AutoRenew(cx), Checked: func() bool { return get().AutoRenew }, OnChange: d.setAutoRenew, TestID: "auto-renew",
					// Cloudflare no longer tries once the domain has expired.
					Disabled: func() bool { return !get().Expires.After(time.Now()) }}},
				ui.FormRow{Title: locales.ByHand(cx), Control: d.toDashboard(cx)},
			}},
			ui.FormSection{Title: locales.Protection(cx), Children: []core.Node{
				value(locales.Lock(cx), "lock", either(func() bool { return get().Locked }, locales.Locked(cx), locales.Unlocked(cx))),
				value(locales.Whois(cx), "whois", either(func() bool { return get().Private }, locales.Redacted(cx), locales.Public(cx))),
			}},
			d.people(cx),
		)
	}}
	refresh := kit.Refresh(cx, func() bool { return d.domain.Loading() || d.contacts.Loading() }, func() {
		d.domain.Refetch()
		d.contacts.Refetch()
		if d.underway() != nil {
			d.purchase.Refetch()
		}
	})
	return kit.Page{Title: d.name, Body: core.Group{body, d.confirm}, Back: d.back, TestID: "domain-page", Actions: []core.Node{refresh, kit.DashboardMenu(cx, kit.DashRegistrations.In(d.AccountID))}}.Screen(cx)
}

func (d *detail) underway() *Purchase {
	p, _ := d.purchase.Get()
	return p
}

func (p *page) toDashboard(cx *core.Scope) core.Node {
	return ui.Button{Text: locales.OpenDashboard(cx), Icon: lucide.ExternalLink, Variant: ui.ButtonSecondary, OnPress: p.dashboard, TestID: "open-dashboard"}
}

// setAutoRenew asks first either way: on, it lets Cloudflare charge the account, and off, the domain is lost in time.
func (d *detail) setAutoRenew(on bool) {
	now, _ := d.domain.Get()
	expires := day(d.cx, now.Expires)
	ask, title, text, action, said := d.confirm.Ask, locales.RenewOffTitle(d.cx, d.name), locales.RenewOffText(d.cx, expires), locales.TurnOff(d.cx), locales.RenewIsOff(d.cx)
	if on {
		ask = d.confirm.AskPlain
		title, text, action, said = locales.RenewOnTitle(d.cx, d.name), locales.RenewOnText(d.cx, expires), locales.TurnOn(d.cx), locales.RenewIsOn(d.cx)
		if now.expiresSoon() {
			text = locales.RenewOnSoon(d.cx)
		}
	}
	pending := errors.New(locales.Pending(d.cx))
	var changed Domain
	ask(title, text, action, func(ctx context.Context) (err error) {
		if changed, err = d.client.SetAutoRenew(ctx, d.AccountID, d.name, on); err != nil {
			// It may be done all the same, when only the answer was lost.
			d.cx.Post(d.reload)
		}
		if errors.Is(err, ErrPending) {
			return pending
		}
		return err
	}, func() {
		kit.Settle(d.cx, d.domain, changed)
		d.domains.Refetch()
		kit.Notify(d.cx, said)
	})
}

// reload loads the domain again, here and in the list.
func (d *detail) reload() {
	d.domain.Refetch()
	d.domains.Refetch()
}

// people are the domain's contacts. They load beside the rest, which is there without them.
func (d *detail) people(cx *core.Scope) core.Node {
	list := func() []Contact {
		if d.contacts.State() == core.ResourceErrored {
			return nil
		}
		l, _ := d.contacts.Get()
		return l
	}
	return ui.FormSection{Title: locales.Contacts(cx), Children: []core.Node{
		// The rows stand in the section itself, which draws lines only between what it can see.
		core.Each(list, func(c Contact) Role { return c.Roles[0] }, func(cx *core.Scope, contact func() Contact, _ func() int) core.Node {
			return ui.FormRow{TitleFunc: func() string { return rolesText(cx, contact().Roles) }, DetailFunc: func() string { return contactText(cx, contact()) }, TestID: "contact"}
		}),
		core.Show{When: func() bool { return len(list()) == 0 }, Then: func(cx *core.Scope) core.Node {
			return kit.Async[[]Contact]{Resource: d.contacts, IsEmpty: func(l []Contact) bool { return len(l) == 0 }, Empty: ui.FormRow{Title: locales.NoContacts(cx)},
				Then: func(*core.Scope, func() []Contact) core.Node { return nil }}
		}},
	}}
}

func rolesText(cx *core.Scope, roles []Role) string {
	names := map[Role]string{Registrant: locales.Registrant(cx), Administrator: locales.Administrator(cx), Technical: locales.Technical(cx), Billing: locales.Billing(cx)}
	var list []string
	for _, r := range roles {
		list = append(list, names[r])
	}
	return i18n.FormatList(cx.Env().Language(), list, i18n.Conjunction, i18n.LongWidth)
}

// contactText is c as on an envelope, with how to reach it below.
func contactText(cx *core.Scope, c Contact) string {
	fax := ""
	if c.Fax != "" {
		fax = locales.Fax(cx, c.Fax)
	}
	var lines []string
	for _, line := range []string{c.Name, c.Organization, c.Street, joined(" ", joined(", ", c.City, c.State), c.PostalCode), c.Country, c.Email, c.Phone, fax} {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// joined is a and b with sep between them, or the one there is.
func joined(sep, a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + sep + b
}
