package zones

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

const (
	// fewShares are what a breakdown shows until the user asks for the rest.
	fewShares = 5
	// breakdownHeight is that of so many, held while they load.
	breakdownHeight core.Points = 260
	// shareWidth is the room for a part's numbers, the same in every row: the meters beside them are to be compared.
	shareWidth core.Points = 140
)

// topSource is what a load of a breakdown depends on: refreshes counts how often the user asked for it again.
type topSource struct {
	period    Period
	refreshes int
}

// breakdown is what the period's traffic is made of, by one dimension at a time.
func (t *traffic) breakdown(cx *core.Scope) core.Node {
	by := core.NewSignal(cx, ByCountry)
	labels := map[Dimension]*core.Ref{}
	option := func(d Dimension, label, id string) ui.Option[Dimension] {
		labels[d] = &core.Ref{}
		return ui.Option[Dimension]{Value: d, Label: label, TestID: id, Content: core.Text{Content: label, MaxLines: 1, Ref: labels[d]}}
	}
	tabs := ui.Tabs[Dimension]{Size: ui.SizeSmall, Label: locales.TrafficBy(cx), TestID: "breakdown", Value: by.Get, OnChange: by.Set, Options: []ui.Option[Dimension]{
		option(ByCountry, locales.Countries(cx), "by-country"), option(ByStatus, locales.StatusCodes(cx), "by-status"), option(ByPath, locales.Paths(cx), "by-path"),
		option(ByHost, locales.Hosts(cx), "by-host"), option(ByBrowser, locales.Browsers(cx), "by-browser"), option(ByContentType, locales.ContentTypes(cx), "by-content-type")}}
	cx.Effect(func() {
		labels[by.Get()].Reveal(core.RevealOptions{Horizontal: core.ScrollAlignCenter, Animated: true})
	})
	return core.VStack(core.Style{Gap: 8},
		// They scroll sideways where they do not fit, as on a phone.
		core.Scroll{Horizontal: true, HideIndicator: true, Children: []core.Node{tabs}},
		core.View{Style: core.Style{MinHeight: core.Pt(breakdownHeight)}, Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node { return t.shares(cx, by.Get()) })}})
}

// shares are the largest parts of the traffic by d, which has a load of its own: a plan or a token may allow one and not another.
func (t *traffic) shares(cx *core.Scope, d Dimension) core.Node {
	top := core.NewResource(cx, func() (topSource, bool) { return topSource{t.period.Get(), t.refreshes.Get()}, true }, func(ctx context.Context, s topSource, _ core.ResourceInfo) (Top, error) {
		return t.client.Top(ctx, t.zoneID, d, s.period)
	})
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
				part := func() float64 { return float64(item().Count) / float64(max(get().Total, 1)) }
				return ui.FormRow{TitleFunc: func() string { return shareName(cx, d, item().Name) }, TitleMaxLines: 2, TestID: "share-" + item().Name,
					Below: core.View{Style: core.Style{Margin: core.Edges{Top: 5, Bottom: 2}}, Children: []core.Node{ui.Meter{Value: part, Variant: shareColor(d, item().Name)}}},
					Control: core.View{Style: core.Style{MinWidth: core.Pt(shareWidth), AlignItems: core.AlignEnd}, Children: []core.Node{kit.Aside(func() string {
						return kit.Count(cx, float64(item().Count)) + " · " + i18n.FormatNumberWith(cx.Env().Language(), part(), i18n.NumberOptions{Percent: true, MaxFraction: 1})
					})}}}
			}
			section := ui.FormSection{TestID: "shares", Children: []core.Node{
				core.Each(shown, func(s Share) string { return s.Name }, row),
				core.Show{When: func() bool { return !every.Get() && len(get().Shares) > fewShares }, Then: func(cx *core.Scope) core.Node {
					return ui.FormRow{Title: locales.ShowMore(cx), Variant: ui.FormRowAccent, OnPress: func() { every.Set(true) }, TestID: "more-shares"}
				}},
			}}
			if d == ByBrowser {
				section.Footer = locales.InPageViews(cx)
			}
			return section
		}}
}

// shareName is what a part of the traffic is called.
func shareName(cx *core.Scope, d Dimension, name string) string {
	switch {
	// Cloudflare's own word for a browser or a file it does not know, which is a name like any other for a path.
	case name == "", d == ByCountry && name == "XX", (d == ByBrowser || d == ByContentType) && strings.EqualFold(name, "unknown"):
		return locales.Unknown(cx)
	case d == ByCountry && name == "T1":
		return "Tor"
	case d == ByStatus:
		code, _ := strconv.Atoi(name)
		if text := statusText(code); text != "" {
			return name + " " + text
		}
	}
	return name
}

// shareColor tells what the server failed to answer from the rest.
func shareColor(d Dimension, name string) ui.MeterVariant {
	if d == ByStatus && name >= "500" {
		return ui.MeterDanger
	}
	return ui.MeterAccent
}

// statusText is an HTTP status in words, or one of those Cloudflare adds to them.
func statusText(code int) string {
	switch code {
	case 499:
		return "Client Closed Request"
	case 520:
		return "Web Server Returned an Unknown Error"
	case 521:
		return "Web Server Is Down"
	case 522:
		return "Connection Timed Out"
	case 523:
		return "Origin Is Unreachable"
	case 524:
		return "A Timeout Occurred"
	case 525:
		return "SSL Handshake Failed"
	case 526:
		return "Invalid SSL Certificate"
	}
	return http.StatusText(code)
}
