package aigateway

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Period is the time a Client's numbers cover, up to now.
type Period uint8

const (
	// Last24Hours comes by the hour.
	Last24Hours Period = iota
	// Last7Days and Last30Days come by the day, in UTC. Cloudflare answers for 32 days at most at once.
	Last7Days
	Last30Days
)

// Counts are the requests of a stretch of time and what they took. Cloudflare counts a sample of them, and estimates the cost from the tokens.
type Counts struct {
	Requests, Cached, Errors float64
	TokensIn, TokensOut      float64
	// Cost is in US dollars.
	Cost float64
}

// Tokens are those in and out.
func (c Counts) Tokens() float64 { return c.TokensIn + c.TokensOut }

// CacheRate is the part of the requests that the cache answered, from 0 to 1.
func (c Counts) CacheRate() float64 { return c.Cached / max(c.Requests, 1) }

func (c Counts) and(o Counts) Counts {
	return Counts{c.Requests + o.Requests, c.Cached + o.Cached, c.Errors + o.Errors, c.TokensIn + o.TokensIn, c.TokensOut + o.TokensOut, c.Cost + o.Cost}
}

// Usage is what went through a gateway over a period.
type Usage struct {
	Period Period
	// Times are the starts of its hours or days, the oldest first and none left out, and Each what was counted in each of them.
	Times []time.Time
	Each  []Counts
	Total Counts
	// Models are the counts by model, the one with the most requests first: up to a thousand of them.
	Models []ModelCounts
}

// ModelCounts are the counts of one model at one provider, named as in Log. Either is empty for requests Cloudflare has none for.
type ModelCounts struct {
	Provider, Model string
	Counts
}

// Providers are the counts by provider, the one with the most requests first.
func (u Usage) Providers() []ModelCounts {
	var out []ModelCounts
	for _, m := range u.Models {
		i := slices.IndexFunc(out, func(p ModelCounts) bool { return p.Provider == m.Provider })
		if i < 0 {
			out = append(out, ModelCounts{Provider: m.Provider, Counts: m.Counts})
			continue
		}
		out[i].Counts = out[i].and(m.Counts)
	}
	slices.SortStableFunc(out, func(a, b ModelCounts) int { return cmp.Compare(b.Requests, a.Requests) })
	return out
}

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

// usageQuery asks for the hours or days and for the models. Cloudflare's guide has the dataset with its count, cost, providers and models, and groups it by datetimeMinute; the other sums, the hour and the day are in no guide of its own, but in what other programs ask it for.
const usageQuery = `query Usage($account: string!, $gateway: string!, $from: Time!, $to: Time!) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      groups: aiGatewayRequestsAdaptiveGroups(limit: 1000, filter: {gateway: $gateway, datetime_geq: $from, datetime_leq: $to}) {
        count
        sum { cost cachedRequests erroredRequests tokensIn tokensOut }
        dimensions { time: %s }
      }
      models: aiGatewayRequestsAdaptiveGroups(limit: 1000, filter: {gateway: $gateway, datetime_geq: $from, datetime_leq: $to}, orderBy: [count_DESC]) {
        count
        sum { cost cachedRequests erroredRequests tokensIn tokensOut }
        dimensions { provider model }
      }
    }
  }
}`

type usageGroup struct {
	Count float64 `json:"count"`
	Sum   struct {
		Cost      float64 `json:"cost"`
		Cached    float64 `json:"cachedRequests"`
		Errors    float64 `json:"erroredRequests"`
		TokensIn  float64 `json:"tokensIn"`
		TokensOut float64 `json:"tokensOut"`
	} `json:"sum"`
	Dimensions struct {
		Time     string `json:"time"`
		Provider string `json:"provider"`
		Model    string `json:"model"`
	} `json:"dimensions"`
}

func (g usageGroup) counts() Counts {
	return Counts{Requests: g.Count, Cached: g.Sum.Cached, Errors: g.Sum.Errors, TokensIn: g.Sum.TokensIn, TokensOut: g.Sum.TokensOut, Cost: g.Sum.Cost}
}

// Usage returns what went through the gateway called id. Unlike its logs it is there for every account, and needs the permission to read the account's analytics.
func (c *Client) Usage(ctx context.Context, id string, p Period) (Usage, error) {
	now := time.Now().UTC()
	times, dimension, layout := p.times(now)
	var data struct {
		Viewer struct {
			Accounts []struct {
				Groups []usageGroup `json:"groups"`
				Models []usageGroup `json:"models"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	err := c.session.GraphQL(ctx, fmt.Sprintf(usageQuery, dimension), map[string]any{"account": c.accountID, "gateway": id, "from": times[0].Format(time.RFC3339), "to": now.Format(time.RFC3339)}, &data)
	if err != nil {
		return Usage{}, err
	}
	if len(data.Viewer.Accounts) == 0 {
		// Reading this as an idle gateway would be wrong.
		return Usage{}, errors.New("Cloudflare returned no analytics for this account")
	}
	u := Usage{Period: p, Times: times, Each: make([]Counts, len(times))}
	for _, g := range data.Viewer.Accounts[0].Groups {
		at, err := time.Parse(layout, g.Dimensions.Time)
		if err != nil {
			return Usage{}, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		if i := slices.IndexFunc(times, at.Equal); i >= 0 {
			u.Each[i] = u.Each[i].and(g.counts())
			u.Total = u.Total.and(g.counts())
		}
	}
	for _, g := range data.Viewer.Accounts[0].Models {
		u.Models = append(u.Models, ModelCounts{Provider: g.Dimensions.Provider, Model: g.Dimensions.Model, Counts: g.counts()})
	}
	return u, nil
}
