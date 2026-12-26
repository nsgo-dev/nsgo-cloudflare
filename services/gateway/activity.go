package gateway

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway/locales"
)

// What the activity counts queries by.
const (
	byDomain   = "domain"
	byDecision = "decision"
	byPolicy   = "policy"
)

// activity is the tab with the DNS queries of a period: how many over time, and for which domains, with which decisions and by which policies.
type activity struct {
	*kit.Metrics
	p       *page
	by      *core.Signal[string]
	outcome *core.Signal[Outcome]
	queries *core.Resource[Queries]
	domains *core.Resource[[]Asked]
	applied *core.Resource[[]Applied]
}

// counted is which queries a list counts.
type counted struct {
	period  Period
	outcome Outcome
}

func newActivity(p *page) *activity {
	a := &activity{Metrics: kit.NewMetrics(p.cx), p: p, by: core.NewSignal(p.cx, byDomain), outcome: core.NewSignal(p.cx, AnyOutcome)}
	wanted := core.NewMemo(p.cx, func() bool { return strings.Contains(p.wanted.Get(), needActivity) })
	a.queries = core.NewResource(p.cx, func() (Period, bool) { return Period(a.Period.Get()), wanted.Get() }, func(ctx context.Context, at Period, _ core.ResourceInfo) (Queries, error) {
		return p.client.Queries(ctx, p.AccountID, at)
	})
	which := func() (counted, bool) { return counted{Period(a.Period.Get()), a.outcome.Get()}, wanted.Get() }
	a.domains = core.NewResource(p.cx, which, func(ctx context.Context, w counted, _ core.ResourceInfo) ([]Asked, error) {
		return p.client.TopDomains(ctx, p.AccountID, w.period, w.outcome)
	})
	a.applied = core.NewResource(p.cx, which, func(ctx context.Context, w counted, _ core.ResourceInfo) ([]Applied, error) {
		return p.client.TopPolicies(ctx, p.AccountID, w.period, w.outcome)
	})
	metric := func(id string, title func(cx *core.Scope) string, color core.Color, series func(Queries) Series) kit.Metric {
		return kit.Metric{ID: id, Title: title, Text: func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }, Whole: true, Color: color,
			Total: kit.TotalOf(a.queries, func(q Queries) (float64, bool) { return series(q).Total, true }),
			Body: kit.BodyOf(a.queries, func(q Queries) (kit.Series, bool) {
				s := series(q)
				return kit.Series{Hourly: len(s.Times) == 24, Times: s.Times, Values: s.Values}, s.Total > 0
			})}
	}
	a.All = []kit.Metric{
		metric("queries", func(cx *core.Scope) string { return locales.DnsQueries(cx) }, core.ColorAccent, func(q Queries) Series { return q.All }),
		metric("blocked", func(cx *core.Scope) string { return locales.BlockedQueries(cx) }, core.ColorDanger, func(q Queries) Series { return q.Blocked }),
	}
	return a
}

func (a *activity) loading() bool {
	return a.queries.Loading() || a.domains.Loading() || a.applied.Loading()
}

func (a *activity) refetch() {
	a.queries.Refetch()
	a.domains.Refetch()
	a.applied.Refetch()
}

// total is how many queries the lists count, all together.
func (a *activity) total() float64 {
	q, _ := a.queries.Get()
	switch a.outcome.Get() {
	case OnlyBlocked:
		return q.Blocked.Total
	case NotBlocked:
		return q.All.Total - q.Blocked.Total
	}
	return q.All.Total
}

func (a *activity) view(cx *core.Scope) core.Node {
	info := a.p.infoDialog(cx)
	// Without the numbers over time the lists would fail for the same reason, and say it again.
	some := core.NewMemo(cx, func() bool {
		q, ok := a.queries.Get()
		return ok && a.queries.State() != core.ResourceErrored && q.All.Total > 0
	})
	lists := core.Show{When: some.Get, Then: func(cx *core.Scope) core.Node {
		option := func(by, label string) ui.Option[string] {
			return ui.Option[string]{Value: by, Label: label, TestID: "by-" + by}
		}
		return core.VStack(core.Style{Gap: 10},
			core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8, AlignItems: core.AlignCenter, JustifyContent: core.JustifySpaceBetween}, Children: []core.Node{
				ui.Tabs[string]{Size: ui.SizeSmall, Label: locales.CountBy(cx), Value: a.by.Get, OnChange: a.by.Set, Options: []ui.Option[string]{option(byDomain, locales.DomainsType(cx)), option(byDecision, locales.Decisions(cx)), option(byPolicy, locales.Policies(cx))}},
				ui.Select[Outcome]{Value: a.outcome.Get, OnChange: a.outcome.Set, Label: locales.Outcome(cx), Style: core.Style{Width: core.Pt(140), FlexShrink: core.NoShrink}, TestID: "outcome", Options: []ui.Option[Outcome]{{Value: AnyOutcome, Label: locales.AnyOutcome(cx), TestID: "outcome-any"}, {Value: OnlyBlocked, Label: locales.BlockedQueries(cx), TestID: "outcome-blocked"}, {Value: NotBlocked, Label: locales.NotBlocked(cx), TestID: "outcome-rest"}}},
			}},
			core.Dynamic(func(cx *core.Scope) core.Node {
				switch a.by.Get() {
				case byDecision:
					return core.Dynamic(func(cx *core.Scope) core.Node {
						q, _ := a.queries.Get()
						o := a.outcome.Get()
						list := slices.DeleteFunc(slices.Clone(q.Decisions), func(d Decided) bool { return !o.Has(d.Decision) })
						return ranking(cx, a, list, func(d Decided) (ui.FormRow, float64) {
							return ui.FormRow{Title: decisionText(cx, d.Decision)}, d.Count
						})
					})
				case byPolicy:
					return top(cx, a, a.applied, func(o Applied) (ui.FormRow, float64) { return a.policyRow(cx, o, info), o.Count })
				}
				// The root of the DNS has no name.
				return top(cx, a, a.domains, func(o Asked) (ui.FormRow, float64) { return ui.FormRow{Title: cmp.Or(o.Domain, ".")}, o.Count })
			}))
	}}
	return core.VStack(ui.FillRest, kit.Scroll(a.Metrics, lists), info.node)
}

// policyRow opens the policy, unless it is gone.
func (a *activity) policyRow(cx *core.Scope, o Applied, info info) ui.FormRow {
	if o.PolicyID == "" {
		return ui.FormRow{Title: locales.NoPolicy(cx)}
	}
	row := ui.FormRow{Title: cmp.Or(o.Name, locales.Unnamed(cx))}
	plain := func(id string) string { return strings.ToLower(strings.ReplaceAll(id, "-", "")) }
	list, _ := a.p.policies.Get()
	i := slices.IndexFunc(list, func(p Policy) bool { return plain(p.ID) == plain(o.PolicyID) })
	if i < 0 {
		return row
	}
	now := list[i]
	row.Title = policyName(cx, now)
	row.OnPress = func() {
		if now.ReadOnly || now.Kind != DNS {
			info.show(now)
			return
		}
		a.p.push(route{policy: &now})
	}
	return row
}

// top is a list of r, the most frequent first.
func top[T any](cx *core.Scope, a *activity, r *core.Resource[[]T], row func(T) (ui.FormRow, float64)) core.Node {
	return kit.Async[[]T]{Resource: r, Style: core.Style{MinHeight: core.Pt(120)}, Then: func(cx *core.Scope, get func() []T) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node { return ranking(cx, a, get(), row) })
	}}
}

// ranking is a section with a row for each of list: how many queries, and what part of all.
func ranking[T any](cx *core.Scope, a *activity, list []T, row func(T) (ui.FormRow, float64)) core.Node {
	if len(list) == 0 {
		return kit.Blank{Icon: lucide.ChartColumn, Title: locales.NoQueries(cx), TestID: "no-queries"}
	}
	rows := make([]core.Node, len(list))
	for i, item := range list {
		r, count := row(item)
		r.TestID = "rank-" + strconv.Itoa(i+1)
		r.Value = func() string {
			text := kit.Count(cx, count)
			// The two are counted one after the other, so a list may be ahead.
			if all := a.total(); all > 0 {
				text += " · " + shareText(cx, min(count/all, 1))
			}
			return text
		}
		rows[i] = kit.Row(r)
	}
	return ui.FormSection{TestID: "ranking", Children: rows}
}

// shareText is a part of all in percent. What rounds to nothing is still there.
func shareText(cx *core.Scope, share float64) string {
	const least = 0.001
	less := ""
	if share > 0 && share < least/2 {
		less, share = "<", least
	}
	return less + i18n.FormatNumberWith(cx.Env().Language(), share, i18n.NumberOptions{Percent: true, MaxFraction: 1})
}

// decisionText is what Gateway did with a query, and why.
func decisionText(cx *core.Scope, d Decision) string {
	switch d {
	case AllowedDomain:
		return locales.DecidedAllowDomain(cx)
	case BlockedDomain:
		return locales.DecidedBlockDomain(cx)
	case BlockedCategory:
		return locales.DecidedBlockCategory(cx)
	case NoLocation:
		return locales.DecidedNoLocation(cx)
	case NoPolicy:
		return locales.DecidedNoPolicy(cx)
	case AlwaysBlocked:
		return locales.DecidedAlways(cx)
	case SafeSearchForced:
		return locales.DecidedSafeSearch(cx)
	case Overridden:
		return locales.DecidedOverride(cx)
	case BlockedByPolicy:
		return locales.DecidedBlockPolicy(cx)
	case AllowedByPolicy:
		return locales.DecidedAllowPolicy(cx)
	case 0:
		return locales.DecidedUnknown(cx)
	}
	return locales.DecidedOther(cx, strconv.Itoa(int(d)))
}
