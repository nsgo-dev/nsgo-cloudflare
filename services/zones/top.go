package zones

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Dimension is what Client.Top divides a zone's traffic by.
type Dimension uint8

const (
	// ByCountry is where visitors are, as two letters: "T1" for the Tor network, "XX" where Cloudflare cannot tell.
	ByCountry Dimension = iota
	// ByStatus is the HTTP status visitors were answered with, such as "404".
	ByStatus
	ByPath
	ByHost
	// ByBrowser counts page views, where the others count requests.
	ByBrowser
	// ByContentType is the kind of file, such as "html" or "png".
	ByContentType
)

// TopLimit is the most shares Client.Top returns.
const TopLimit = 15

// Share is a part of a zone's traffic.
type Share struct {
	// Name is what the part has in common, as Cloudflare writes it, and may be empty.
	Name  string
	Count int64
}

// Top is the largest parts of a zone's traffic over a period, the largest first, and the Total they are part of.
type Top struct {
	Total  int64
	Shares []Share
}

// mapQuery asks the datasets of Client.Traffic for one of the maps they keep, which have every country, status, browser and content type.
const mapQuery = `query ZoneTop($zone: string, $since: %[1]s, $until: %[1]s) {
  viewer {
    zones(filter: {zoneTag: $zone}) {
      maps: %[2]s(limit: 1, filter: {%[3]s_geq: $since, %[3]s_lt: $until}) { sum { parts: %[4]s } }
    }
  }
}`

// groupQuery asks for what the maps leave out. "eyeball" leaves out what Workers request themselves.
const groupQuery = `query ZoneTop($zone: string, $since: Time, $until: Time) {
  viewer {
    zones(filter: {zoneTag: $zone}) {
      all: httpRequestsAdaptiveGroups(limit: 1, filter: {datetime_geq: $since, datetime_lt: $until, requestSource: "eyeball"}) { count }
      groups: httpRequestsAdaptiveGroups(limit: %[1]d, orderBy: [count_DESC], filter: {datetime_geq: $since, datetime_lt: $until, requestSource: "eyeball"}) { count dimensions { name: %[2]s } }
    }
  }
}`

// dimensionFields are what the queries ask for: a map of mapQuery's, or for paths and hosts a dimension of groupQuery's.
var dimensionFields = [...]string{
	ByCountry: "countryMap { name: clientCountryName count: requests }", ByStatus: "responseStatusMap { name: edgeResponseStatus count: requests }",
	ByPath: "clientRequestPath", ByHost: "clientRequestHTTPHost",
	ByBrowser: "browserMap { name: uaBrowserFamily count: pageViews }", ByContentType: "contentTypeMap { name: edgeResponseContentTypeName count: requests }",
}

var errNoAnalytics = errors.New("Cloudflare has no analytics for this zone")

// Top returns the largest parts of what visitors did on the zone in p, divided by by. Paths and hosts come from a dataset that Cloudflare samples when there are many requests: their counts are estimates, and need not add up to those of Client.Traffic.
func (c *Client) Top(ctx context.Context, zoneID string, by Dimension, p Period) (Top, error) {
	return c.top(ctx, zoneID, by, p, time.Now().UTC())
}

func (c *Client) top(ctx context.Context, zoneID string, by Dimension, p Period, now time.Time) (Top, error) {
	w := windowOf(p, now)
	query, variables := fmt.Sprintf(mapQuery, w.typ, w.dataset, w.field, dimensionFields[by]), w.variables(zoneID)
	if by == ByPath || by == ByHost {
		query = fmt.Sprintf(groupQuery, TopLimit, dimensionFields[by])
		// Up to now rather than to the end of the day: 30 days are all most plans may ask for at once.
		variables = map[string]any{"zone": zoneID, "since": w.at(1 - w.count).Format(time.RFC3339), "until": now.Format(time.RFC3339)}
	}
	type part struct {
		// Name is a text, or the number of a status.
		Name  any   `json:"name"`
		Count int64 `json:"count"`
	}
	var data struct {
		Viewer struct {
			Zones []struct {
				Maps []struct {
					Sum struct {
						Parts []part `json:"parts"`
					} `json:"sum"`
				} `json:"maps"`
				All []struct {
					Count int64 `json:"count"`
				} `json:"all"`
				Groups []struct {
					Count      int64 `json:"count"`
					Dimensions part  `json:"dimensions"`
				} `json:"groups"`
			} `json:"zones"`
		} `json:"viewer"`
	}
	if err := c.session.GraphQL(ctx, query, variables, &data); err != nil {
		return Top{}, err
	}
	if len(data.Viewer.Zones) == 0 {
		return Top{}, errNoAnalytics
	}
	var t Top
	add := func(name any, count int64) {
		if count > 0 {
			t.Shares = append(t.Shares, Share{Name: fmt.Sprint(cmp.Or(name, any(""))), Count: count})
		}
	}
	for _, m := range data.Viewer.Zones[0].Maps {
		for _, one := range m.Sum.Parts {
			add(one.Name, one.Count)
			t.Total += one.Count
		}
	}
	for _, g := range data.Viewer.Zones[0].Groups {
		add(g.Dimensions.Name, g.Count)
	}
	for _, all := range data.Viewer.Zones[0].All {
		t.Total += all.Count
	}
	slices.SortStableFunc(t.Shares, func(a, b Share) int { return cmp.Or(cmp.Compare(b.Count, a.Count), strings.Compare(a.Name, b.Name)) })
	t.Shares = t.Shares[:min(len(t.Shares), TopLimit)]
	return t, nil
}
