package webanalytics

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/webanalytics/locales"
)

const (
	// fewShares are what a breakdown shows until the user asks for the rest.
	fewShares = 5
	// breakdownHeight is that of so many, held while they load.
	breakdownHeight core.Points = 260
	// shareWidth is the room for a part's numbers, the same in every row: the meters beside them are to be compared.
	shareWidth core.Points = 130
)

// topSource is what a load of a breakdown depends on.
type topSource struct {
	period    Period
	refreshes int
}

// breakdown is what the period's traffic is made of, by one dimension at a time.
func (d *detail) breakdown(cx *core.Scope) core.Node {
	by := core.NewSignal(cx, ByPath)
	return core.VStack(core.Style{Gap: 8},
		// They scroll sideways where they do not fit, as on a phone in some languages.
		core.Scroll{Horizontal: true, HideIndicator: true, Children: []core.Node{ui.Tabs[Dimension]{Size: ui.SizeSmall, Label: locales.TrafficBy(cx), TestID: "breakdown", Value: by.Get, OnChange: by.Set, Options: []ui.Option[Dimension]{
			{Value: ByPath, Label: locales.Pages(cx), TestID: "by-path"}, {Value: ByCountry, Label: locales.Countries(cx), TestID: "by-country"},
			{Value: ByReferrer, Label: locales.Referrers(cx), TestID: "by-referrer"}, {Value: ByBrowser, Label: locales.Browsers(cx), TestID: "by-browser"}}}}},
		core.View{Style: core.Style{MinHeight: core.Pt(breakdownHeight)}, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node { return d.shares(cx, by.Get()) })}})
}

// shares are the largest parts of the traffic by one dimension: pages by their views, and where visitors came from or came with by their visits.
func (d *detail) shares(cx *core.Scope, by Dimension) core.Node {
	top := core.NewResource(cx, func() (topSource, bool) {
		return topSource{Period(d.metrics.Period.Get()), d.refreshes.Get()}, true
	}, func(ctx context.Context, s topSource, _ core.ResourceInfo) (Top, error) {
		return d.client.Top(ctx, d.AccountID, d.id, by, s.period)
	})
	number, unit := func(s Share) float64 { return s.Visits }, locales.Visits(cx)
	if by == ByPath {
		number, unit = func(s Share) float64 { return s.Views }, locales.Views(cx)
	}
	every := core.NewSignal(cx, false)
	return kit.Async[Top]{Resource: top, IsEmpty: func(t Top) bool { return len(t.Shares) == 0 },
		Empty: kit.Blank{Icon: lucide.ChartColumn, Title: locales.NoTraffic(cx), TestID: "no-shares"},
		Then: func(cx *core.Scope, get func() Top) core.Node {
			shown := func() []Share {
				list := get().Shares
				if !every.Get() {
					list = list[:min(len(list), fewShares)]
				}
				return list
			}
			row := func(cx *core.Scope, item func() Share, _ func() int) core.Node {
				part := func() float64 { return number(item()) / max(number(get().Total), number(item()), 1) }
				return ui.FormRow{TitleFunc: func() string { return shareName(cx, by, item().Name) }, TitleMaxLines: 2, TestID: "share-" + item().Name,
					Below: core.View{Style: core.Style{Margin: core.Edges{Top: 5, Bottom: 2}}, Children: []core.Node{ui.Meter{Value: part, Variant: ui.MeterAccent}}},
					Control: core.View{Style: core.Style{MinWidth: core.Pt(shareWidth), AlignItems: core.AlignEnd}, Children: []core.Node{kit.Aside(func() string {
						return kit.Count(cx, number(item())) + " · " + i18n.FormatNumberWith(cx.Env().Language(), part(), i18n.NumberOptions{Percent: true, MaxFraction: 1})
					})}}}
			}
			return ui.FormSection{TestID: "shares", Footer: unit, Children: []core.Node{
				core.Each(shown, func(s Share) string { return s.Name }, row),
				core.Show{When: func() bool { return !every.Get() && len(get().Shares) > fewShares }, Then: func(cx *core.Scope) core.Node {
					return ui.FormRow{Title: locales.ShowMore(cx), Variant: ui.FormRowAccent, OnPress: func() { every.Set(true) }, TestID: "more-shares"}
				}},
			}}
		}}
}

// shareName is what a part of the traffic is called.
func shareName(cx *core.Scope, by Dimension, name string) string {
	switch {
	case name == "" && by == ByReferrer:
		return locales.Direct(cx)
	// XX is Cloudflare's own code for a country it does not know, and T1 that for Tor.
	case name == "", by == ByCountry && name == "XX", by == ByBrowser && strings.EqualFold(name, "unknown"):
		return locales.Unknown(cx)
	case by == ByCountry && name == "T1":
		return "Tor"
	}
	return name
}
