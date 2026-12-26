package gateway

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

// Period is the time a Client's numbers cover, up to now.
type Period uint8

const (
	// Last24Hours comes by the hour.
	Last24Hours Period = iota
	// Last7Days and Last30Days come by the day, in UTC.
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

// Decision is what Gateway did with a DNS query, by Cloudflare's number for it. There may be others than these.
type Decision int

const (
	AllowedDomain    Decision = 1
	BlockedDomain    Decision = 2
	BlockedCategory  Decision = 3
	NoLocation       Decision = 4
	NoPolicy         Decision = 5
	AlwaysBlocked    Decision = 6
	SafeSearchForced Decision = 7
	Overridden       Decision = 8
	BlockedByPolicy  Decision = 9
	AllowedByPolicy  Decision = 10
)

// Blocked reports whether the query got no answer.
func (d Decision) Blocked() bool {
	return d == BlockedDomain || d == BlockedCategory || d == AlwaysBlocked || d == BlockedByPolicy
}

// Outcome says which queries to count.
type Outcome uint8

const (
	AnyOutcome Outcome = iota
	OnlyBlocked
	// NotBlocked is every query but those, an overridden one too.
	NotBlocked
)

// Has reports whether o counts queries with the decision d.
func (o Outcome) Has(d Decision) bool { return o == AnyOutcome || d.Blocked() == (o == OnlyBlocked) }

// filter is the outcome in a query's filter, with the decisions Blocked knows.
func (o Outcome) filter() string {
	switch o {
	case OnlyBlocked:
		return ", resolverDecision_in: [2, 3, 6, 9]"
	case NotBlocked:
		return ", resolverDecision_notin: [2, 3, 6, 9]"
	}
	return ""
}

// Queries is how many DNS queries Gateway got.
type Queries struct {
	All, Blocked Series
	// Decisions is how they were decided, the most frequent first.
	Decisions []Decided
}

// Decided is how many queries got a decision.
type Decided struct {
	Decision Decision
	Count    float64
}

// Asked is how many queries there were for a domain.
type Asked struct {
	Domain string
	Count  float64
}

// Applied is how many queries a policy decided. The queries no policy did are one without an ID.
type Applied struct {
	PolicyID string
	// Name is what the policy was called then.
	Name  string
	Count float64
}

// TopLimit is how many domains TopDomains returns at most, and how many policies TopPolicies.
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

// queriesQuery asks for groups of queries by dimensions, those with most queries first. The limit covers every hour or day with every decision.
const queriesQuery = `query GatewayQueries($account: string, $from: string, $to: string) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      groups: gatewayResolverQueriesAdaptiveGroups(limit: %d, filter: {datetime_geq: $from, datetime_leq: $to%s}, orderBy: [count_DESC]) {
        count
        dimensions { %s }
      }
    }
  }
}`

type queryGroup struct {
	Count      float64 `json:"count"`
	Dimensions struct {
		Time       string   `json:"time"`
		Decision   Decision `json:"resolverDecision"`
		Domain     string   `json:"queryName"`
		PolicyID   string   `json:"policyId"`
		PolicyName string   `json:"policyName"`
	} `json:"dimensions"`
}

func (c *Client) groups(ctx context.Context, accountID string, from, to time.Time, limit int, filter, dimensions string) ([]queryGroup, error) {
	var data struct {
		Viewer struct {
			Accounts []struct {
				Groups []queryGroup `json:"groups"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	variables := map[string]any{"account": accountID, "from": from.Format(time.RFC3339), "to": to.Format(time.RFC3339)}
	if err := c.session.GraphQL(ctx, fmt.Sprintf(queriesQuery, limit, filter, dimensions), variables, &data); err != nil {
		return nil, err
	}
	if len(data.Viewer.Accounts) == 0 {
		// Reading this as no queries would be wrong.
		return nil, errors.New("Cloudflare returned no analytics for this account")
	}
	return data.Viewer.Accounts[0].Groups, nil
}

// Queries returns the DNS queries of a period over time and by decision. Cloudflare samples busy accounts, so the numbers are close rather than exact, those of the methods below too.
func (c *Client) Queries(ctx context.Context, accountID string, p Period) (Queries, error) {
	now := time.Now().UTC()
	times, dimension, layout := p.times(now)
	list, err := c.groups(ctx, accountID, times[0], now, 1000, "", "time: "+dimension+" resolverDecision")
	if err != nil {
		return Queries{}, err
	}
	index := map[int64]int{}
	for i, t := range times {
		index[t.Unix()] = i
	}
	q := Queries{All: Series{Times: times, Values: make([]float64, len(times))}, Blocked: Series{Times: times, Values: make([]float64, len(times))}}
	decided := map[Decision]float64{}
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
		if g.Dimensions.Decision.Blocked() {
			q.Blocked.add(i, g.Count)
		}
		decided[g.Dimensions.Decision] += g.Count
	}
	for _, d := range slices.Sorted(maps.Keys(decided)) {
		q.Decisions = append(q.Decisions, Decided{Decision: d, Count: decided[d]})
	}
	slices.SortStableFunc(q.Decisions, func(a, b Decided) int { return cmp.Compare(b.Count, a.Count) })
	return q, nil
}

func (s *Series) add(i int, v float64) {
	s.Values[i] += v
	s.Total += v
}

// TopDomains returns the domains asked for most in a period, TopLimit at most.
func (c *Client) TopDomains(ctx context.Context, accountID string, p Period, o Outcome) ([]Asked, error) {
	now := time.Now().UTC()
	times, _, _ := p.times(now)
	list, err := c.groups(ctx, accountID, times[0], now, TopLimit, o.filter(), "queryName")
	if err != nil {
		return nil, err
	}
	top := make([]Asked, len(list))
	for i, g := range list {
		top[i] = Asked{Domain: g.Dimensions.Domain, Count: g.Count}
	}
	return top, nil
}

// TopPolicies returns the policies that decided most queries in a period, TopLimit at most.
func (c *Client) TopPolicies(ctx context.Context, accountID string, p Period, o Outcome) ([]Applied, error) {
	now := time.Now().UTC()
	times, _, _ := p.times(now)
	// A policy that was renamed meanwhile comes once for each name.
	list, err := c.groups(ctx, accountID, times[0], now, 1000, o.filter(), "policyId policyName")
	if err != nil {
		return nil, err
	}
	var top []Applied
	at := map[string]int{}
	for _, g := range list {
		i, ok := at[g.Dimensions.PolicyID]
		if !ok {
			i = len(top)
			at[g.Dimensions.PolicyID] = i
			top = append(top, Applied{PolicyID: g.Dimensions.PolicyID, Name: g.Dimensions.PolicyName})
		}
		top[i].Count += g.Count
	}
	slices.SortStableFunc(top, func(a, b Applied) int { return cmp.Compare(b.Count, a.Count) })
	return top[:min(len(top), TopLimit)], nil
}
