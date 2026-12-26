package dns

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Period is the time a Client's numbers cover, up to now.
type Period uint8

const (
	// Last24Hours comes by the hour.
	Last24Hours Period = iota
	// Last7Days and Last30Days come by the day, in UTC. No plan counts fewer than 30 days at once.
	Last7Days
	Last30Days
)

// Series is a number over a period: one of Values from each of Times on, the oldest first and none left out.
type Series struct {
	Times  []time.Time
	Values []float64
	// Total is their sum.
	Total float64
}

func (s *Series) add(i int, v float64) {
	s.Values[i] += v
	s.Total += v
}

// The answers that Queries counts apart, by their names in DNS. There are others.
const (
	NoError  = "NOERROR"
	NXDomain = "NXDOMAIN"
)

// Asked says which queries to count: those for a name, of a type, with an answer. What is empty may be anything.
type Asked struct{ Name, Type, Answer string }

// Queries is how many DNS queries a zone got.
type Queries struct {
	// Missing are those for a name that does not exist, and Failed those that got another error.
	All, Missing, Failed Series
}

// By is what TopQueries counts queries by.
type By uint8

const (
	ByName By = iota
	ByType
	ByAnswer
)

// dimension is what GraphQL calls b.
func (b By) dimension() string { return [...]string{"queryName", "queryType", "responseCode"}[b] }

// Counted is how many queries there were for one name, type or answer.
type Counted struct {
	Value string
	Count float64
}

// TopLimit is how many TopQueries returns at most.
const TopLimit = 50

// times are the starts of the period's hours or days, with the dimension that groups by them and how it is written.
func (p Period) times(now time.Time) (times []time.Time, dimension, layout string) {
	now = now.UTC()
	if p == Last24Hours {
		times = make([]time.Time, 24)
		for i := range times {
			times[i] = now.Truncate(time.Hour).Add(time.Duration(i-23) * time.Hour)
		}
		return times, "datetimeHour", time.RFC3339
	}
	times = make([]time.Time, 7)
	if p == Last30Days {
		times = make([]time.Time, 30)
	}
	for i := range times {
		times[i] = time.Date(now.Year(), now.Month(), now.Day()+i+1-len(times), 0, 0, 0, 0, time.UTC)
	}
	return times, "date", time.DateOnly
}

// queriesQuery asks for groups of queries by dimensions, those with most queries first. The limit covers every hour or day with every answer.
const queriesQuery = `query DNSQueries($zone: string, $from: string, $to: string%s) {
  viewer {
    zones(filter: {zoneTag: $zone}) {
      groups: dnsAnalyticsAdaptiveGroups(limit: %d, filter: {datetime_geq: $from, datetime_leq: $to%s}, orderBy: [count_DESC]) {
        count
        dimensions { %s }
      }
    }
  }
}`

type queryGroup struct {
	Count      float64 `json:"count"`
	Dimensions struct {
		Time   string `json:"time"`
		Name   string `json:"queryName"`
		Type   string `json:"queryType"`
		Answer string `json:"responseCode"`
	} `json:"dimensions"`
}

func (c *Client) groups(ctx context.Context, zoneID string, from, to time.Time, limit int, which Asked, dimensions string) ([]queryGroup, error) {
	variables := map[string]any{"zone": zoneID, "from": from.Format(time.RFC3339), "to": to.Format(time.RFC3339)}
	var declared, filter strings.Builder
	for i, value := range []string{which.Name, which.Type, which.Answer} {
		if value == "" {
			continue
		}
		name := By(i).dimension()
		variables[name] = value
		declared.WriteString(", $" + name + ": string")
		filter.WriteString(", " + name + ": $" + name)
	}
	var data struct {
		Viewer struct {
			Zones []struct {
				Groups []queryGroup `json:"groups"`
			} `json:"zones"`
		} `json:"viewer"`
	}
	if err := c.session.GraphQL(ctx, fmt.Sprintf(queriesQuery, declared.String(), limit, filter.String(), dimensions), variables, &data); err != nil {
		return nil, err
	}
	if len(data.Viewer.Zones) == 0 {
		// Reading this as no queries would be wrong.
		return nil, errors.New("Cloudflare returned no DNS analytics for this website")
	}
	return data.Viewer.Zones[0].Groups, nil
}

// Queries returns the DNS queries that Cloudflare answered for a zone, over a period. Cloudflare samples busy zones, so the numbers are close rather than exact, those of TopQueries too.
func (c *Client) Queries(ctx context.Context, zoneID string, p Period, which Asked) (Queries, error) {
	now := time.Now().UTC()
	times, dimension, layout := p.times(now)
	list, err := c.groups(ctx, zoneID, times[0], now, 1000, which, "time: "+dimension+" responseCode")
	if err != nil {
		return Queries{}, err
	}
	index := map[int64]int{}
	for i, t := range times {
		index[t.Unix()] = i
	}
	series := func() Series { return Series{Times: times, Values: make([]float64, len(times))} }
	q := Queries{All: series(), Missing: series(), Failed: series()}
	for _, g := range list {
		at, err := time.Parse(layout, g.Dimensions.Time)
		if err != nil {
			return Queries{}, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		i, ok := index[at.Unix()]
		if !ok {
			continue
		}
		q.All.add(i, g.Count)
		switch g.Dimensions.Answer {
		case NoError:
		case NXDomain:
			q.Missing.add(i, g.Count)
		default:
			q.Failed.add(i, g.Count)
		}
	}
	return q, nil
}

// TopQueries returns the names, types or answers with most queries in a period, TopLimit at most.
func (c *Client) TopQueries(ctx context.Context, zoneID string, p Period, by By, which Asked) ([]Counted, error) {
	now := time.Now().UTC()
	times, _, _ := p.times(now)
	list, err := c.groups(ctx, zoneID, times[0], now, TopLimit, which, by.dimension())
	if err != nil {
		return nil, err
	}
	top := make([]Counted, len(list))
	for i, g := range list {
		top[i] = Counted{[...]string{g.Dimensions.Name, g.Dimensions.Type, g.Dimensions.Answer}[by], g.Count}
	}
	return top, nil
}
