package billing

import (
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/billing/locales"
)

// report is the usage of a period.
type report struct {
	Usage
	period Period
}

// period is the one chosen, once there are any.
func (p *page) period() (Period, bool) {
	list, _ := p.periods.Get()
	if len(list) == 0 {
		return Period{}, false
	}
	return list[min(p.chosen.Get(), len(list)-1)], true
}

func (p *page) loadingUsage() bool { return p.periods.Loading() || p.usage.Loading() }

func (p *page) refreshUsage() {
	p.periods.Refetch()
	p.usage.Refetch()
}

// route leads to the product's page.
func (p Product) route() route { return route{family: p.Family, name: p.Name, unit: p.Unit} }

func (p *page) usageView(cx *core.Scope) core.Node {
	return kit.Async[[]Period]{Resource: p.periods, IsEmpty: func(l []Period) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.ChartColumn, Title: locales.NotCovered(cx), TestID: "not-covered"},
		Then: func(cx *core.Scope, get func() []Period) core.Node {
			total := func(r report) Money { return r.Total }
			return kit.Scroll(
				core.HStack(core.Style{Gap: 12, RowGap: 12, Wrap: core.Wrap, JustifyContent: core.JustifySpaceBetween}, p.sum(cx, total), p.choice(cx, get)),
				p.found(cx, func(cx *core.Scope, get func() report) core.Node {
					return core.VStack(core.Style{Gap: 20},
						p.chart(cx, get, total, func(r report) []Money { return r.Daily }),
						core.Dynamic(func(cx *core.Scope) core.Node { return p.products(cx, get().Products) }))
				}))
		}}
}

// found shows what was used in the period, or that nothing was.
func (p *page) found(cx *core.Scope, then func(cx *core.Scope, get func() report) core.Node) core.Node {
	return kit.Async[report]{Resource: p.usage, IsEmpty: func(r report) bool { return len(r.Products) == 0 }, Style: core.Style{Padding: core.All(core.Zero)},
		Empty: kit.Blank{Icon: lucide.ChartColumn, Title: locales.NoUsage(cx), TestID: "no-usage"}, Then: then}
}

// choice is the billing period to show.
func (p *page) choice(cx *core.Scope, get func() []Period) core.Node {
	return ui.Select[int]{Label: locales.Period(cx), Value: p.chosen.Get, OnChange: p.chosen.Set, TestID: "period", Style: core.Style{Width: core.Pt(190)}, OptionsFunc: func() []ui.Option[int] {
		var options []ui.Option[int]
		for i, at := range get() {
			options = append(options, ui.Option[int]{Value: i, Label: periodText(cx, at)})
		}
		return options
	}}
}

// periodText is a period's first and last day.
func periodText(cx *core.Scope, at Period) string {
	if at.Start.IsZero() {
		return locales.Current(cx)
	}
	return kit.Date(cx, at.Start, "MMMd") + " – " + kit.Date(cx, at.End.Add(-day), "MMMd")
}

// sum is what the period cost, or a product in it.
func (p *page) sum(cx *core.Scope, of func(report) Money) core.Node {
	return core.VStack(core.Style{Gap: 2},
		core.Text{ContentFunc: func() string {
			if at, ok := p.period(); ok && !at.Start.IsZero() && !at.End.After(time.Now()) {
				return locales.Cost(cx)
			}
			return locales.SoFar(cx)
		}, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		core.Text{ContentFunc: func() string {
			at, _ := p.period()
			// Until the period just chosen comes, the usage is still that of the one before.
			if r, ok := p.usage.Get(); ok && r.period == at && p.usage.State() != core.ResourceErrored && len(r.Products) > 0 {
				return money(cx, of(r))
			}
			return "—"
		}, Style: ui.TypeHeading.Merge(core.Style{Color: core.ColorText, FontVariant: core.FontTabularNums}), TestID: "total"})
}

// chart draws the cost of each day, unless there was none.
func (p *page) chart(cx *core.Scope, get func() report, total func(report) Money, daily func(report) []Money) core.Node {
	// The chart's numbers are billionths too, which it can hold exactly.
	amount := func(v float64) Money { return Money{Nanos: int64(v), Currency: total(get()).Currency} }
	return core.Show{When: func() bool { return total(get()).Nanos > 0 }, Then: func(cx *core.Scope) core.Node {
		return kit.Chart(cx, kit.Metric{Title: func(cx *core.Scope) string { return locales.Cost(cx) }, Color: core.ColorAccent,
			Text:  func(cx *core.Scope, v float64) string { return money(cx, amount(v)) },
			Short: func(cx *core.Scope, v float64) string { return moneyBriefly(cx, amount(v)) },
		}, func() kit.Series {
			r := get()
			s := kit.Series{Times: r.Days}
			for _, m := range daily(r) {
				s.Values = append(s.Values, float64(m.Nanos))
			}
			return s
		})
	}}
}

// products are the rows that open each product's page.
func (p *page) products(cx *core.Scope, list []Product) core.Node {
	var rows []core.Node
	for _, one := range list {
		used := quantity(cx, one.Used, one.Unit)
		if one.Family != "" && !strings.HasPrefix(one.Name, one.Family) {
			used = one.Family + " · " + used
		}
		rows = append(rows, kit.Row(ui.FormRow{Title: one.Name, Detail: used, Value: func() string { return money(cx, one.Total) }, TestID: "product-" + one.Name,
			OnPress: func() { p.nav.Push(one.route()) }}))
	}
	return ui.FormSection{Title: locales.Products(cx), Footer: locales.PlansApart(cx), Children: rows, TestID: "product"}
}

// quantity is how much of something was used, in Cloudflare's word for its unit.
func quantity(cx *core.Scope, n float64, unit string) string {
	return strings.TrimSpace(kit.Decimal(cx, n) + " " + unit)
}

// product is the page of one product in the period.
func (p *page) product(cx *core.Scope, at route) base.NavPage {
	of := func(r report) Product {
		if i := slices.IndexFunc(r.Products, func(o Product) bool { return o.route() == at }); i >= 0 {
			return r.Products[i]
		}
		return Product{Daily: make([]Money, len(r.Days)), DailyUsed: make([]float64, len(r.Days)), Total: Money{Currency: r.Total.Currency}}
	}
	total := func(r report) Money { return of(r).Total }
	body := kit.Scroll(p.sum(cx, total), p.found(cx, func(cx *core.Scope, get func() report) core.Node {
		return core.VStack(core.Style{Gap: 20},
			p.chart(cx, get, total, func(r report) []Money { return of(r).Daily }),
			core.Dynamic(func(cx *core.Scope) core.Node {
				r := get()
				one := of(r)
				row := func(title, value, testID string) core.Node {
					return ui.FormRow{Title: title, Value: func() string { return value }, TestID: testID}
				}
				days := make([]core.Node, len(r.Days))
				for i, d := range r.Days {
					days[len(days)-1-i] = ui.FormRow{Title: kit.Date(cx, d, "MMMEd"), Detail: quantity(cx, one.DailyUsed[i], one.Unit), Value: func() string { return money(cx, one.Daily[i]) }, TestID: "day-" + d.Format(time.DateOnly)}
				}
				return core.VStack(core.Style{Gap: 20},
					ui.FormSection{Children: []core.Node{row(locales.Used(cx), quantity(cx, one.Used, one.Unit), "used"), row(locales.Priced(cx), quantity(cx, float64(one.Priced), one.PricedUnit), "priced")}},
					ui.FormSection{Title: locales.Days(cx), Children: days})
			}))
	}))
	return kit.Page{Title: at.name, TestID: "product-page", Body: body, Back: func() { p.nav.Pop(1) }, Actions: []core.Node{kit.Refresh(cx, p.loadingUsage, p.refreshUsage), kit.DashboardMenu(cx, kit.DashBilling.In(p.AccountID))}}.Screen(cx)
}
