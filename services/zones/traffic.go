package zones

import (
	"context"
	"fmt"
	"time"
)

// Period is the time Client.Traffic covers, up to now.
type Period uint8

const (
	// Last24Hours comes by the hour.
	Last24Hours Period = iota
	// Last7Days and Last30Days come by the day, in UTC.
	Last7Days
	Last30Days
)

// Sums are what a zone's visitors did in some time.
type Sums struct {
	// Requests counts all, CachedRequests those answered without the origin.
	Requests, CachedRequests int64
	// Bytes is what Cloudflare sent to visitors, CachedBytes the part of it from the cache.
	Bytes, CachedBytes int64
	// Threats are the requests Cloudflare stopped.
	Threats int64
	// Visitors are the different addresses that sent requests. The total is not the sum of the points: a visitor may come back.
	Visitors int64
}

// Point is an hour or a day of a zone's traffic, from Time on.
type Point struct {
	Time time.Time
	Sums
}

// Traffic is a zone's traffic over a period: a point for each hour or day, those without visitors included, in order.
type Traffic struct {
	Period Period
	Points []Point
	Total  Sums
}

// trafficQuery asks one of the two datasets for its points and, with no dimension, for the visitors of the whole period, which the points cannot tell.
const trafficQuery = `query ZoneTraffic($zone: string, $since: %[1]s, $until: %[1]s) {
  viewer {
    zones(filter: {zoneTag: $zone}) {
      total: %[2]s(limit: 1, filter: {%[3]s_geq: $since, %[3]s_lt: $until}) { uniq { uniques } }
      points: %[2]s(limit: 100, orderBy: [%[3]s_ASC], filter: {%[3]s_geq: $since, %[3]s_lt: $until}) {
        dimensions { time: %[3]s }
        sum { requests cachedRequests bytes cachedBytes threats }
        uniq { uniques }
      }
    }
  }
}`

// Traffic returns what visitors did on the zone in p. How far back it reaches depends on the zone's plan.
func (c *Client) Traffic(ctx context.Context, zoneID string, p Period) (Traffic, error) {
	return c.traffic(ctx, zoneID, p, time.Now().UTC())
}

// window is the hours or the days of a period, and where Cloudflare keeps their numbers.
type window struct {
	// dataset is what to query, field its time, and typ that field's type, written as layout.
	dataset, field, typ, layout string
	// count is how many hours or days there are, and at the start of the one i after the last.
	count int
	at    func(i int) time.Time
}

func windowOf(p Period, now time.Time) window {
	if p == Last24Hours {
		last := now.Truncate(time.Hour)
		return window{"httpRequests1hGroups", "datetime", "Time", time.RFC3339, 24, func(i int) time.Time { return last.Add(time.Duration(i) * time.Hour) }}
	}
	last := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	w := window{"httpRequests1dGroups", "date", "Date", time.DateOnly, 7, func(i int) time.Time { return last.AddDate(0, 0, i) }}
	if p == Last30Days {
		w.count = 30
	}
	return w
}

// variables are a query's, for the whole window.
func (w window) variables(zoneID string) map[string]any {
	return map[string]any{"zone": zoneID, "since": w.at(1 - w.count).Format(w.layout), "until": w.at(1).Format(w.layout)}
}

func (c *Client) traffic(ctx context.Context, zoneID string, p Period, now time.Time) (Traffic, error) {
	w := windowOf(p, now)
	type uniq struct {
		Uniques int64 `json:"uniques"`
	}
	var data struct {
		Viewer struct {
			Zones []struct {
				Total []struct {
					Uniq uniq `json:"uniq"`
				} `json:"total"`
				Points []struct {
					Dimensions struct {
						Time string `json:"time"`
					} `json:"dimensions"`
					Sum struct {
						Requests       int64 `json:"requests"`
						CachedRequests int64 `json:"cachedRequests"`
						Bytes          int64 `json:"bytes"`
						CachedBytes    int64 `json:"cachedBytes"`
						Threats        int64 `json:"threats"`
					} `json:"sum"`
					Uniq uniq `json:"uniq"`
				} `json:"points"`
			} `json:"zones"`
		} `json:"viewer"`
	}
	err := c.session.GraphQL(ctx, fmt.Sprintf(trafficQuery, w.typ, w.dataset, w.field), w.variables(zoneID), &data)
	if err != nil {
		return Traffic{}, err
	}
	if len(data.Viewer.Zones) == 0 {
		return Traffic{}, errNoAnalytics
	}
	t := Traffic{Period: p, Points: make([]Point, w.count)}
	index := map[int64]int{}
	for i := range t.Points {
		t.Points[i].Time = w.at(i + 1 - w.count)
		index[t.Points[i].Time.Unix()] = i
	}
	for _, g := range data.Viewer.Zones[0].Points {
		when, err := time.Parse(w.layout, g.Dimensions.Time)
		if err != nil {
			return Traffic{}, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		i, ok := index[when.Unix()]
		if !ok {
			continue
		}
		t.Points[i].Sums = Sums{Requests: g.Sum.Requests, CachedRequests: g.Sum.CachedRequests, Bytes: g.Sum.Bytes, CachedBytes: g.Sum.CachedBytes, Threats: g.Sum.Threats, Visitors: g.Uniq.Uniques}
		t.Total.Requests += g.Sum.Requests
		t.Total.CachedRequests += g.Sum.CachedRequests
		t.Total.Bytes += g.Sum.Bytes
		t.Total.CachedBytes += g.Sum.CachedBytes
		t.Total.Threats += g.Sum.Threats
	}
	for _, g := range data.Viewer.Zones[0].Total {
		t.Total.Visitors = g.Uniq.Uniques
	}
	return t, nil
}
