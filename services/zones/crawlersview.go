package zones

import (
	"context"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Crawlers is a zone's page of the AI crawlers that visit it. It fills what holds it.
type Crawlers struct {
	Session *session.Session
	ZoneID  string
	// ZoneName and AccountID lead to the zone in Cloudflare's dashboard: without a name there is no way there, and without an account the dashboard asks for it.
	ZoneName, AccountID string
	// Free leaves out what the free plan has no numbers of.
	Free bool
	// Back, when set, puts a back button before the title.
	Back func()
}

// What the crawlers' requests are divided by.
const (
	crawlersByName     = "crawler"
	crawlersByOperator = "operator"
	crawlersByPath     = "path"
	crawlersByStatus   = "status"
	crawlersReferrals  = "referral"
)

// crawlerSource is what a load of the crawlers' traffic depends on.
type crawlerSource struct {
	period Period
	only   string
}

// Render implements core.Node.
func (v Crawlers) Render(cx *core.Scope) core.Node {
	return kit.Root(cx, func(cx *core.Scope) core.Node {
		client, metrics := NewClient(v.Session), kit.NewMetrics(cx)
		only, by := core.NewSignal(cx, ""), core.NewSignal(cx, crawlersByName)
		period := func() Period { return Period(metrics.Period.Get()) }
		data := core.NewResource(cx, func() (crawlerSource, bool) { return crawlerSource{period(), only.Get()}, true }, func(ctx context.Context, s crawlerSource, _ core.ResourceInfo) (CrawlerTraffic, error) {
			return client.CrawlerTraffic(ctx, v.ZoneID, s.period, s.only)
		})
		// These load once their tab first shows.
		wanted := core.NewSignal(cx, false)
		referrals := core.NewResource(cx, func() (Period, bool) { return period(), wanted.Get() }, func(ctx context.Context, p Period, _ core.ResourceInfo) ([]Share, error) {
			return client.Referrals(ctx, v.ZoneID, p)
		})
		series := func(value func(CrawlerPoint) int64) func(CrawlerTraffic) (kit.Series, bool) {
			return func(t CrawlerTraffic) (kit.Series, bool) {
				s := kit.Series{Hourly: t.Period == Last24Hours, Times: make([]time.Time, len(t.Points)), Values: make([]float64, len(t.Points))}
				for i, p := range t.Points {
					s.Times[i], s.Values[i] = p.Time, float64(value(p))
				}
				return s, t.Requests > 0
			}
		}
		metrics.All = []kit.Metric{
			{ID: "requests", Title: func(cx *core.Scope) string { return locales.Requests(cx) }, Text: kit.Count, Whole: true, Color: core.ColorAccent,
				Total: kit.TotalOf(data, func(t CrawlerTraffic) (float64, bool) { return float64(t.Requests), true }), Body: kit.BodyOf(data, series(func(p CrawlerPoint) int64 { return p.Requests }))},
			{ID: "bandwidth", Title: func(cx *core.Scope) string { return locales.Bandwidth(cx) }, Text: kit.Bytes, Bytes: true, Color: core.ColorAccent,
				Total: kit.TotalOf(data, func(t CrawlerTraffic) (float64, bool) { return float64(t.Bytes), true }), Body: kit.BodyOf(data, series(func(p CrawlerPoint) int64 { return p.Bytes }))},
		}
		choices := []ui.Option[string]{{Value: "", Label: locales.AllCrawlers(cx)}}
		for _, c := range KnownCrawlers {
			choices = append(choices, ui.Option[string]{Value: c.Name, Label: c.Name})
		}
		option := func(what, label string) ui.Option[string] {
			return ui.Option[string]{Value: what, Label: label, TestID: "by-" + what}
		}
		parts := []ui.Option[string]{option(crawlersByName, locales.Crawlers(cx)), option(crawlersByOperator, locales.Operators(cx)), option(crawlersByPath, locales.Paths(cx)), option(crawlersByStatus, locales.StatusCodes(cx))}
		if !v.Free {
			parts = append(parts, option(crawlersReferrals, locales.Referrals(cx)))
		}
		tabs := ui.Tabs[string]{Size: ui.SizeSmall, Label: locales.TrafficBy(cx), TestID: "breakdown", Value: by.Get, Options: parts, OnChange: func(what string) {
			wanted.Set(wanted.GetUntracked() || what == crawlersReferrals)
			by.Set(what)
		}}
		body := kit.Scroll(
			ui.Select[string]{Options: choices, Value: only.Get, OnChange: only.Set, Label: locales.Crawlers(cx), Style: core.Style{AlignSelf: core.AlignStart, MinWidth: core.Pt(200)}, TestID: "only"},
			metrics,
			core.VStack(core.Style{Gap: 8}, kit.Strip(cx, tabs), core.Dynamic(func(cx *core.Scope) core.Node {
				what := by.Get()
				if what == crawlersReferrals {
					return crawlerShares(cx, referrals, what, nil, func(all []Share) []Share { return all })
				}
				return crawlerShares(cx, data, what, only, func(t CrawlerTraffic) []Share {
					switch what {
					case crawlersByOperator:
						return t.Operators
					case crawlersByPath:
						return t.Paths
					case crawlersByStatus:
						return t.Statuses
					}
					return t.Crawlers
				})
			})))
		return kit.Single(cx, kit.Page{Title: locales.AiCrawlers(cx), TestID: "crawlers", Back: v.Back, Body: body, Actions: []core.Node{
			kit.Refresh(cx, func() bool { return data.Loading() || referrals.Loading() }, func() {
				data.Refetch()
				if wanted.GetUntracked() {
					referrals.Refetch()
				}
			}), kit.DashboardMenu(cx, kit.DashCrawlers.In(v.AccountID, v.ZoneName))}})
	})
}

func kindText(cx *core.Scope, k CrawlerKind) string {
	switch k {
	case Assists:
		return locales.CrawlerAssists(cx)
	case AISearch:
		return locales.CrawlerAiSearch(cx)
	case WebSearch:
		return locales.CrawlerSearch(cx)
	}
	return locales.CrawlerTrains(cx)
}

// crawlerShares are the parts of what r loads by what. Pressing a crawler sets only, which narrows the page to it.
func crawlerShares[T any](cx *core.Scope, r *core.Resource[T], what string, only *core.Signal[string], parts func(T) []Share) core.Node {
	return kit.Async[T]{Resource: r, IsEmpty: func(v T) bool { return len(parts(v)) == 0 }, Empty: kit.Blank{Icon: lucide.Bot, Title: locales.NoCrawlers(cx), TestID: "no-shares"}, Then: func(cx *core.Scope, get func() T) core.Node {
		list := func() []Share { return parts(get()) }
		total := core.NewMemo(cx, func() (sum int64) {
			for _, s := range list() {
				sum += s.Count
			}
			return sum
		})
		return ui.FormSection{TestID: "shares", Footer: locales.Requests(cx), Children: []core.Node{core.Each(list, func(s Share) string { return s.Name }, func(cx *core.Scope, item func() Share, _ func() int) core.Node {
			part := func() float64 { return float64(item().Count) / float64(max(total.Get(), 1)) }
			name := core.Untracked(cx, item).Name
			said := func() string {
				return kit.Count(cx, float64(item().Count)) + " · " + i18n.FormatNumberWith(cx.Env().Language(), part(), i18n.NumberOptions{Percent: true, MaxFraction: 1})
			}
			row := ui.FormRow{Title: name, TitleMaxLines: 2, TestID: "share-" + name,
				Below:   core.View{Style: core.Style{Margin: core.Edges{Top: 5, Bottom: 2}}, Children: []core.Node{ui.Meter{Value: part, Variant: ui.MeterAccent}}},
				Control: core.View{Style: core.Style{MinWidth: core.Pt(shareWidth), AlignItems: core.AlignEnd}, Children: []core.Node{kit.Aside(said)}}}
			if what == crawlersByStatus {
				row.Title = shareName(cx, ByStatus, name)
			}
			if what != crawlersByName {
				return row
			}
			if i := slices.IndexFunc(KnownCrawlers, func(c Crawler) bool { return c.Name == name }); i >= 0 {
				row.Detail = KnownCrawlers[i].Operator + " · " + kindText(cx, KnownCrawlers[i].Kind)
			}
			row.OnPress = func() { only.Set(name) }
			return kit.Row(row, said)
		})}}
	}}
}
