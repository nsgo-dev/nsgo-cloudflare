package registrar

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/registrar/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// finder is the page that looks for a domain to register.
type finder struct {
	*page
	// asked is what was typed when the user last searched.
	typed, asked *core.Signal[string]
	offers       *core.Resource[[]Offer]
}

func newFinder(p *page, cx *core.Scope) *finder {
	f := &finder{page: p, typed: core.NewSignal(cx, ""), asked: core.NewSignal(cx, "")}
	f.offers = core.NewResource(cx, func() (string, bool) { q := f.asked.Get(); return q, q != "" }, func(ctx context.Context, q string, _ core.ResourceInfo) ([]Offer, error) {
		return p.client.find(ctx, p.AccountID, q)
	})
	return f
}

// find is Search with the domain query is, if it is one, first and as its registry has it now: Search leaves out one it does not sell.
func (c *Client) find(ctx context.Context, accountID, query string) ([]Offer, error) {
	name := input.Host(query)
	if !strings.Contains(name, ".") || strings.Contains(name, " ") {
		return c.Search(ctx, accountID, query)
	}
	list, err := c.Search(ctx, accountID, name)
	// Search refuses names in Punycode, which Check takes.
	if e, ok := session.AsAPIError(err); err != nil && (!ok || e.Status != http.StatusBadRequest) {
		return nil, err
	}
	checked, err := c.Check(ctx, accountID, name)
	if err != nil {
		return nil, err
	}
	return append(checked, slices.DeleteFunc(list, func(o Offer) bool {
		return slices.ContainsFunc(checked, func(c Offer) bool { return c.Name == o.Name })
	})...), nil
}

func (f *finder) search() {
	q := strings.TrimSpace(input.Narrow(f.typed.GetUntracked()))
	switch {
	case q == "":
	case q == f.asked.GetUntracked():
		f.offers.Refetch()
	default:
		f.asked.Set(q)
	}
}

func (f *finder) screen(cx *core.Scope) base.NavPage {
	field := ui.Input{Value: f.typed.Get, OnChange: f.typed.Set, OnSubmit: func(string) { f.search() }, Label: locales.Query(cx), Placeholder: locales.Query(cx), MaxLength: MaxQuery, AutoFocus: true, Role: core.RoleSearchField,
		ReturnKeyType: core.ReturnKeySearch, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "find-query", Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}}
	search := ui.Button{Text: locales.Search(cx), OnPress: f.search, Busy: f.offers.Loading, Disabled: func() bool { return strings.TrimSpace(f.typed.Get()) == "" }, TestID: "find-submit"}
	body := core.VStack(ui.FillRest, kit.Bar(field, search),
		core.Show{When: func() bool { return f.asked.Get() != "" }, Else: func(cx *core.Scope) core.Node {
			return kit.Blank{Icon: lucide.Search, Title: locales.FindHint(cx), TestID: "find-hint"}
		}, Then: func(cx *core.Scope) core.Node {
			return kit.Async[[]Offer]{Resource: f.offers, Then: func(cx *core.Scope, get func() []Offer) core.Node {
				return kit.Table[Offer]{TestID: "offer", Label: locales.Find(cx), Rows: get, Key: func(o Offer) string { return o.Name },
					OnOpen: f.open,
					Empty:  kit.Blank{Icon: lucide.SearchX, Title: locales.Nothing(cx), TestID: "no-match"},
					Columns: []kit.Column[Offer]{
						{Title: locales.Domain(cx), Flex: 3, Text: func(o Offer) string { return o.Name }},
						{Title: locales.FirstYear(cx), Width: 110, End: true, Text: func(o Offer) string { return money(cx, o.Price, o.Currency) }},
						{Title: locales.Renewal(cx), Width: 120, Wide: true, End: true, Text: func(o Offer) string { return money(cx, o.Renewal, o.Currency) }},
						{Title: locales.Status(cx), Width: 130, Trailing: true, Text: func(o Offer) string { text, _ := standing(cx, o); return text }, Cell: offerBadge},
					}}
			}}
		}})
	return kit.Page{Title: locales.Find(cx), Body: body, Back: f.back, TestID: "find-page", Actions: []core.Node{kit.DashboardMenu(cx, kit.DashRegister.In(f.AccountID))}}.Screen(cx)
}

// open shows o, or the domain itself when it is the account's own.
func (f *finder) open(o Offer) {
	own, _ := f.domains.Get()
	if i := slices.IndexFunc(own, func(d Domain) bool { return d.Name == o.Name }); i >= 0 {
		f.nav.Push(route{domain: own[i]})
		return
	}
	f.nav.Push(route{offer: o.Name})
}

// money is an amount as Cloudflare writes it with its currency, empty without one. A price is not rounded or put into another form on its way to who pays it.
func money(cx *core.Scope, amount, currency string) string {
	if amount == "" {
		return ""
	}
	return strings.TrimSpace(locales.Amount(cx, amount, currency))
}

// standing is what an offer's badge says.
func standing(cx *core.Scope, o Offer) (string, ui.BadgeVariant) {
	switch {
	case o.Available:
		return locales.Available(cx), ui.BadgeSuccess
	case o.Reason == Taken:
		return locales.Taken(cx), ui.BadgeNeutral
	case o.Reason == Premium:
		return locales.Premium(cx), ui.BadgeWarn
	case o.Reason == DashboardOnly:
		return locales.DashboardOnly(cx), ui.BadgeAccent
	case o.Reason == Unsupported:
		return locales.Unsupported(cx), ui.BadgeNeutral
	case o.Reason == Closed:
		return locales.Closed(cx), ui.BadgeNeutral
	}
	return locales.Unavailable(cx), ui.BadgeNeutral
}

func offerBadge(cx *core.Scope, offer func() Offer) core.Node {
	return ui.Badge{TextFunc: func() string { text, _ := standing(cx, offer()); return text }, VariantFunc: func() ui.BadgeVariant { _, v := standing(cx, offer()); return v }, TestID: "standing"}
}
