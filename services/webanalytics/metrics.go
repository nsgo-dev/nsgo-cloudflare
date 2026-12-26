package webanalytics

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"
)

// Period is the time the numbers cover, up to now. Cloudflare keeps them for six months.
type Period uint8

const (
	// Last24Hours comes by the hour.
	Last24Hours Period = iota
	// Last7Days and Last30Days come by the day, in UTC.
	Last7Days
	Last30Days
)

// times are the hours or days of p, the last one not over yet, with the dimension that groups by them and how it writes them.
func (p Period) times(now time.Time) (times []time.Time, dimension, layout string) {
	now = now.UTC()
	times = make([]time.Time, 7)
	switch p {
	case Last24Hours:
		times = make([]time.Time, 24)
		for i := range times {
			times[i] = now.Truncate(time.Hour).Add(time.Duration(i-23) * time.Hour)
		}
		return times, "datetimeHour", time.RFC3339
	case Last30Days:
		times = make([]time.Time, 30)
	}
	for i := range times {
		times[i] = time.Date(now.Year(), now.Month(), now.Day()+i+1-len(times), 0, 0, 0, 0, time.UTC)
	}
	return times, "date", time.DateOnly
}

// Traffic is how often a site's pages were viewed: a number for each of Times on, an hour or a day.
type Traffic struct {
	Period Period
	Times  []time.Time
	// Views are pages that loaded, or routes of a page that loads none. Visits are those that came from another site or from nowhere.
	Views, Visits           []float64
	TotalViews, TotalVisits float64
}

// Vital is one of the Core Web Vitals, by which Google rates a page's experience.
type Vital uint8

const (
	// LCP is Largest Contentful Paint, when the largest text or picture showed, in milliseconds.
	LCP Vital = iota
	// INP is Interaction to Next Paint, how long the page took to answer the user, in milliseconds.
	INP
	// CLS is Cumulative Layout Shift, how much the page moved by itself, a score without a unit.
	CLS
	vitals
)

// Rating is what a Vital's 75th percentile stands for.
type Rating uint8

const (
	Good Rating = iota
	NeedsImprovement
	Poor
)

// Rate rates v's 75th percentile.
func (v Vital) Rate(p75 float64) Rating {
	good, poor := 2500.0, 4000.0
	switch v {
	case INP:
		good, poor = 200, 500
	case CLS:
		good, poor = 0.1, 0.25
	}
	switch {
	case p75 <= good:
		return Good
	case p75 <= poor:
		return NeedsImprovement
	}
	return Poor
}

// Measure is a Vital over a period, NaN where no browser reported it.
type Measure struct {
	// P75 is what three quarters of the page views stay within, over the whole period, and Points that of each of its times.
	P75    float64
	Points []float64
}

// Vitals are a site's Core Web Vitals.
type Vitals struct {
	Period Period
	Times  []time.Time
	// Of has a Measure for each Vital.
	Of [vitals]Measure
}

// Dimension is what Top parts the traffic by.
type Dimension uint8

const (
	// ByPath parts it by the page, its largest parts by views; the others go by visits.
	ByPath Dimension = iota
	// ByCountry has the country as Cloudflare gives it, and ByReferrer the host that led to the site, empty for none.
	ByCountry
	ByReferrer
	ByBrowser
)

// Share is a part of the traffic.
type Share struct {
	Name          string
	Views, Visits float64
}

// Top is the largest parts of the traffic, and all of it.
type Top struct {
	Shares []Share
	Total  Share
}

// topShares are how many parts Top has at most.
const topShares = 50

// groupsQuery asks a dataset for the whole period and for its parts. Bots that say what they are do not count, as in Cloudflare's dashboard.
const groupsQuery = `query WebAnalytics($account: string, $site: string, $from: Time, $to: Time) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      total: %[1]s(limit: 1, filter: {siteTag: $site, bot: 0, datetime_geq: $from, datetime_leq: $to}) { %[2]s }
      parts: %[1]s(limit: %[3]d, orderBy: [%[4]s], filter: {siteTag: $site, bot: 0, datetime_geq: $from, datetime_leq: $to}) { dimensions { key: %[5]s } %[2]s }
    }
  }
}`

// ask is a question to one dataset: the numbers wanted, and the dimension that parts them.
type ask struct {
	dataset, numbers, dimension, order string
	limit                              int
}

var (
	traffic   = ask{dataset: "rumPageloadEventsAdaptiveGroups", numbers: "count sum { visits }"}
	webVitals = ask{dataset: "rumWebVitalsEventsAdaptiveGroups", numbers: "sum { lcpTotal inpTotal clsTotal } quantiles { largestContentfulPaintP75 interactionToNextPaintP75 cumulativeLayoutShiftP75 }"}
)

type group struct {
	Dimensions struct {
		Key string `json:"key"`
	} `json:"dimensions"`
	Count float64 `json:"count"`
	Sum   struct {
		Visits float64 `json:"visits"`
		LCP    float64 `json:"lcpTotal"`
		INP    float64 `json:"inpTotal"`
		CLS    float64 `json:"clsTotal"`
	} `json:"sum"`
	Quantiles struct {
		LCP *float64 `json:"largestContentfulPaintP75"`
		INP *float64 `json:"interactionToNextPaintP75"`
		CLS *float64 `json:"cumulativeLayoutShiftP75"`
	} `json:"quantiles"`
}

// vital is v's 75th percentile in g. Cloudflare has times in microseconds, and a negative number for what a browser does not report.
func (g group) vital(v Vital) float64 {
	samples, p75, unit := g.Sum.CLS, g.Quantiles.CLS, 1.0
	switch v {
	case LCP:
		samples, p75, unit = g.Sum.LCP, g.Quantiles.LCP, 1000
	case INP:
		samples, p75, unit = g.Sum.INP, g.Quantiles.INP, 1000
	}
	// A missing one is not a zero, which would rate as good.
	if samples <= 0 || p75 == nil || *p75 < 0 {
		return math.NaN()
	}
	return *p75 / unit
}

// groups returns the numbers from the time from on, all together and in parts.
func (c *Client) groups(ctx context.Context, accountID, siteID string, a ask, from, to time.Time) (total group, parts []group, err error) {
	var data struct {
		Viewer struct {
			Accounts []struct {
				Total []group `json:"total"`
				Parts []group `json:"parts"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	query := fmt.Sprintf(groupsQuery, a.dataset, a.numbers, a.limit, a.order, a.dimension)
	if err := c.session.GraphQL(ctx, query, map[string]any{"account": accountID, "site": siteID, "from": from.Format(time.RFC3339), "to": to.UTC().Format(time.RFC3339)}, &data); err != nil {
		return group{}, nil, err
	}
	if len(data.Viewer.Accounts) == 0 {
		// Reading this as no traffic would be wrong.
		return group{}, nil, errors.New("Cloudflare returned no analytics for this account")
	}
	for _, g := range data.Viewer.Accounts[0].Total {
		total = g
	}
	return total, data.Viewer.Accounts[0].Parts, nil
}

// over returns the numbers of the whole of p and those of each of its times, which has none where nothing was counted.
func (c *Client) over(ctx context.Context, accountID, siteID string, a ask, p Period) (total group, times []time.Time, each []group, err error) {
	now := time.Now()
	times, dimension, layout := p.times(now)
	a.dimension, a.order, a.limit = dimension, dimension+"_ASC", len(times)+1
	total, parts, err := c.groups(ctx, accountID, siteID, a, times[0], now)
	if err != nil {
		return group{}, nil, nil, err
	}
	index := map[int64]int{}
	for i, t := range times {
		index[t.Unix()] = i
	}
	each = make([]group, len(times))
	for _, g := range parts {
		at, err := time.Parse(layout, g.Dimensions.Key)
		if err != nil {
			return group{}, nil, nil, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		if i, ok := index[at.Unix()]; ok {
			each[i] = g
		}
	}
	return total, times, each, nil
}

// Traffic returns how often the site's pages were viewed in p. Cloudflare samples busy sites and what is older than a week, so the numbers are close rather than exact.
func (c *Client) Traffic(ctx context.Context, accountID, siteID string, p Period) (Traffic, error) {
	_, times, each, err := c.over(ctx, accountID, siteID, traffic, p)
	if err != nil {
		return Traffic{}, err
	}
	t := Traffic{Period: p, Times: times}
	for _, g := range each {
		t.Views, t.Visits = append(t.Views, g.Count), append(t.Visits, g.Sum.Visits)
		t.TotalViews += g.Count
		t.TotalVisits += g.Sum.Visits
	}
	return t, nil
}

// Vitals returns the site's Core Web Vitals in p.
func (c *Client) Vitals(ctx context.Context, accountID, siteID string, p Period) (Vitals, error) {
	total, times, each, err := c.over(ctx, accountID, siteID, webVitals, p)
	if err != nil {
		return Vitals{}, err
	}
	all := Vitals{Period: p, Times: times}
	for v := range all.Of {
		all.Of[v].P75 = total.vital(Vital(v))
		for _, g := range each {
			all.Of[v].Points = append(all.Of[v].Points, g.vital(Vital(v)))
		}
	}
	return all, nil
}

// Top returns the largest parts of the site's traffic in p by d.
func (c *Client) Top(ctx context.Context, accountID, siteID string, d Dimension, p Period) (Top, error) {
	a := traffic
	a.dimension, a.order, a.limit = "requestPath", "count_DESC", topShares
	switch d {
	case ByCountry:
		a.dimension, a.order = "countryName", "sum_visits_DESC"
	case ByReferrer:
		a.dimension, a.order = "refererHost", "sum_visits_DESC"
	case ByBrowser:
		a.dimension, a.order = "userAgentBrowser", "sum_visits_DESC"
	}
	now := time.Now()
	times, _, _ := p.times(now)
	total, parts, err := c.groups(ctx, accountID, siteID, a, times[0], now)
	if err != nil {
		return Top{}, err
	}
	top := Top{Total: Share{Views: total.Count, Visits: total.Sum.Visits}}
	for _, g := range parts {
		// A site's own pages lead to each other without a visit.
		if d == ByPath || g.Sum.Visits > 0 {
			top.Shares = append(top.Shares, Share{Name: g.Dimensions.Key, Views: g.Count, Visits: g.Sum.Visits})
		}
	}
	return top, nil
}
