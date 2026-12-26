package zones

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfzones "github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Price is what a plan costs each time it is paid.
type Price struct {
	Amount   float64
	Currency string
	// Frequency is "weekly", "monthly", "quarterly" or "yearly".
	Frequency string
}

// Plan is a plan that a zone has or could have.
type Plan struct {
	// ID is Cloudflare's short name for it where it has one, such as "free" or "pro".
	ID, Name string
	Price    Price
	// Contract is whether someone else than the dashboard sells it, at a price of its own.
	Contract bool
	// Current is the plan the zone has, and Open whether the zone could go over to this one.
	Current, Open bool
}

// Subscription is what a zone's plan is paid by.
type Subscription struct {
	Plan  string
	Price Price
	// Contract is whether its price is agreed on elsewhere, so that Price may not be it.
	Contract bool
	// Ends is when the period that is paid ends and the next one is billed.
	Ends time.Time
}

// Plans returns the plans of the zone, the cheapest first. To change it is the dashboard's: that charges the account.
func (c *Client) Plans(ctx context.Context, zoneID string) ([]Plan, error) {
	list, err := session.All(ctx, c.plans.ListAutoPaging(ctx, cfzones.PlanListParams{ZoneID: cloudflare.F(zoneID)}))
	if err != nil {
		return nil, err
	}
	plans := make([]Plan, len(list))
	for i, p := range list {
		plans[i] = Plan{ID: cmp.Or(p.LegacyID, p.ID), Name: p.Name, Price: Price{Amount: p.Price, Currency: p.Currency, Frequency: string(p.Frequency)}, Contract: p.ExternallyManaged, Current: p.IsSubscribed, Open: p.CanSubscribe}
	}
	amount := func(p Plan) float64 {
		if p.unpriced() {
			return math.Inf(1)
		}
		return p.Price.Amount
	}
	slices.SortStableFunc(plans, func(a, b Plan) int { return cmp.Compare(amount(a), amount(b)) })
	return plans, nil
}

// unpriced reports whether Cloudflare has a price for the plan only on request.
func (p Plan) unpriced() bool { return p.Contract || p.Price.Amount == 0 && p.ID != "free" }

// Subscription returns what the zone's plan is paid by, which is empty for one on the free plan.
func (c *Client) Subscription(ctx context.Context, zoneID string) (Subscription, error) {
	s, err := c.subscriptions.Get(ctx, cfzones.SubscriptionGetParams{ZoneID: cloudflare.F(zoneID)})
	if session.KindOf(err) == session.KindNotFound {
		return Subscription{}, nil
	}
	if err != nil {
		return Subscription{}, err
	}
	return Subscription{Plan: s.RatePlan.PublicName, Price: Price{Amount: s.Price, Currency: s.Currency, Frequency: string(s.Frequency)}, Contract: s.RatePlan.IsContract || s.RatePlan.ExternallyManaged, Ends: s.CurrentPeriodEnd}, nil
}

// plansPage is the page of a route that has the zone's plans.
const plansPage = "zone/plans"

// plans compares what the zone could have, and leads to where it can change.
func (s *site) plans(cx *core.Scope, z Zone, back func()) base.NavPage {
	list := kit.NewResource(cx, s.session, z.ID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Plan, error) {
		return s.client.Plans(ctx, z.ID)
	})
	paid := kit.NewResource(cx, s.session, z.ID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Subscription, error) {
		return s.client.Subscription(ctx, z.ID)
	})
	dash := kit.DashZone.In(z.AccountID, z.Name)
	return kit.Page{Title: locales.Plans(cx), TestID: "plans", Back: back, Actions: []core.Node{kit.Refresh(cx, func() bool { return list.Loading() || paid.Loading() }, func() { list.Refetch(); paid.Refetch() }), kit.DashboardMenu(cx, dash)},
		Body: kit.Async[[]Plan]{Resource: list, IsEmpty: func(l []Plan) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.CreditCard, Title: locales.NoPlans(cx), TestID: "empty"}, Then: func(cx *core.Scope, get func() []Plan) core.Node {
			change := core.Node(core.Group{})
			if dash != "" {
				change = ui.FormSection{Children: []core.Node{kit.Row(ui.FormRow{Title: locales.ChangePlan(cx), Detail: locales.ChangePlanDetail(cx), Variant: ui.FormRowAccent, TestID: "change-plan", OnPress: func() { cx.OpenURL(dash, nil) },
					Control: core.Icon{SVGFunc: lucide.ExternalLink, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: core.ColorTextMuted}}})}}
			}
			return kit.Scroll(
				core.Show{When: func() bool { p, ok := paid.Get(); return ok && paid.Err() == nil && p.Plan != "" }, Then: func(cx *core.Scope) core.Node {
					now := func() Subscription { p, _ := paid.Get(); return p }
					return ui.FormSection{Title: locales.CurrentPlan(cx), TestID: "current", Children: []core.Node{
						ui.FormRow{TitleFunc: func() string { return now().Plan }, Value: func() string {
							if p := now(); p.Contract && p.Price.Amount == 0 {
								return locales.PlanContract(cx)
							}
							return priceText(cx, now().Price)
						}},
						ui.FormRow{Title: locales.NextBill(cx), Value: func() string { return billedOn(cx, now().Ends) }},
					}}
				}},
				kit.Trouble(cx, paid.Err, paid.Refetch),
				ui.FormSection{TestID: "plan-list", Children: []core.Node{core.Each(get, func(p Plan) string { return p.ID + " " + p.Price.Frequency }, func(cx *core.Scope, item func() Plan, _ func() int) core.Node {
					return ui.FormRow{TitleFunc: func() string { return item().Name }, TestID: "plan-" + strings.ReplaceAll(core.Untracked(cx, item).ID, " ", "-"), DetailFunc: func() string {
						if p := item(); !p.Current && !p.Open {
							return locales.PlanClosed(cx)
						}
						return ""
					}, Control: core.HStack(core.Style{Gap: 10, FlexShrink: core.NoShrink}, core.Show{When: func() bool { return item().Current }, Then: func(cx *core.Scope) core.Node {
						return ui.Badge{Text: locales.CurrentPlan(cx), Variant: ui.BadgeAccent}
					}}, kit.Aside(func() string {
						switch p := item(); {
						case p.unpriced():
							return locales.PlanContract(cx)
						case p.Price.Amount == 0:
							return locales.PlanFree(cx)
						default:
							return priceText(cx, p.Price)
						}
					}))}
				})}},
				change)
		}}}.Screen(cx)
}

func priceText(cx *core.Scope, p Price) string {
	lang, currency := i18n.Language(cx), p.Currency+"\u00a0"
	switch {
	case p.Currency == "":
		currency = ""
	case p.Currency != "USD":
	case strings.HasPrefix(lang, "en"):
		currency = "$"
	default:
		currency = "US$"
	}
	price := currency + i18n.FormatNumberWith(lang, p.Amount, i18n.NumberOptions{MinFraction: 2, MaxFraction: 2, StripIfInteger: true})
	switch p.Frequency {
	case "weekly":
		return locales.PriceWeekly(cx, price)
	case "monthly":
		return locales.PriceMonthly(cx, price)
	case "quarterly":
		return locales.PriceQuarterly(cx, price)
	case "yearly":
		return locales.PriceYearly(cx, price)
	}
	return price
}

// billedOn writes a billing date, which Cloudflare has in UTC.
func billedOn(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return kit.Date(cx, t.UTC(), "yMMMd")
}
