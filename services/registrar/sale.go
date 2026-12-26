package registrar

import (
	"context"
	"errors"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/registrar/locales"
)

// sale is the page of a domain that is not the account's: what its registry says now, and what it costs.
type sale struct {
	*page
	name  string
	offer *core.Resource[Offer]
}

func newSale(p *page, cx *core.Scope, name string) *sale {
	s := &sale{page: p, name: name}
	unknown := errors.New(locales.NotDomain(cx, name))
	s.offer = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Offer, error) {
		found, err := p.client.Check(ctx, p.AccountID, name)
		if err != nil {
			return Offer{}, err
		}
		if len(found) == 0 {
			return Offer{}, unknown
		}
		return found[0], nil
	})
	return s
}

func (s *sale) screen(cx *core.Scope) base.NavPage {
	body := kit.Async[Offer]{Resource: s.offer, Then: func(cx *core.Scope, get func() Offer) core.Node {
		cost := func(title, id string, amount func(Offer) string) core.Node {
			return ui.FormRow{Title: title, Value: func() string { return money(cx, amount(get()), get().Currency) }, TestID: id}
		}
		return kit.Scroll(
			core.HStack(core.Style{Gap: 8}, offerBadge(cx, get)),
			core.Show{When: func() bool { return why(cx, get()) != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return why(cx, get()) }, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "why"}
			}},
			core.Show{When: func() bool { return get().Price != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.FormSection{Title: locales.Price(cx), Children: []core.Node{
					cost(locales.FirstYear(cx), "price", func(o Offer) string { return o.Price }),
					cost(locales.Renewal(cx), "renewal", func(o Offer) string { return o.Renewal }),
				}}
			}},
			core.Show{When: func() bool { return get().Available || get().Reason == DashboardOnly }, Then: func(cx *core.Scope) core.Node {
				return ui.FormSection{Children: []core.Node{ui.FormRow{Title: locales.Register(cx), Control: s.toDashboard(cx)}}}
			}},
		)
	}}
	return kit.Page{Title: s.name, Body: body, Back: s.back, TestID: "offer-page", Actions: []core.Node{kit.Refresh(cx, s.offer.Loading, s.offer.Refetch)}}.Screen(cx)
}

// why says why o cannot be registered here, and is empty where the badge has said it all.
func why(cx *core.Scope, o Offer) string {
	switch o.Reason {
	case Taken:
		return locales.TakenText(cx)
	case Premium:
		return locales.PremiumText(cx)
	case DashboardOnly:
		return locales.DashboardOnlyText(cx)
	case Unsupported:
		return locales.UnsupportedText(cx)
	case Closed:
		return locales.ClosedText(cx)
	}
	return ""
}
