package durableobjects

import (
	"context"
	"errors"
	"fmt"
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
	Period Period
	Times  []time.Time
	Values []float64
	// Total is their sum, 0 for sizes, which do not add up.
	Total float64
}

// Traffic is what was asked of objects.
type Traffic struct {
	// Requests counts HTTP requests, RPC sessions, WebSocket messages to hibernating objects and alarms. Errors is how many of them failed.
	Requests, Errors Series
}

// Storage is how much a namespace holds.
type Storage struct {
	// Bytes is the largest reading in each hour or day; where there was none it is the last one's.
	Bytes Series
	// Latest is the newest of them, and Measured whether there was a reading at all.
	Latest   float64
	Measured bool
	// Namespaces is how many namespaces the numbers are of: Cloudflare measures the key-value ones together.
	Namespaces int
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

// groupsQuery asks a dataset for its hours or days. what adds to the filter and to the variables it uses.
const groupsQuery = `query DurableObjects($account: string, $namespace: string, $from: string, $to: string%[1]s) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      groups: %[2]s(limit: 1000, filter: {%[3]s: $namespace, datetime_geq: $from, datetime_leq: $to%[4]s}) {
        dimensions { time: %[5]s %[6]s }
        %[7]s
      }
    }
  }
}`

// ask is a question to one dataset. Each is a request of its own, so that one the account does not have takes no other with it.
type ask struct {
	dataset string
	// namespace is the filter that takes the namespace's ID, dimensions what groups have besides their time, and fields their numbers.
	namespace, dimensions, fields string
	object                        Target
	// before is how much earlier than the period to look, for groups that each gets with -1.
	before time.Duration
}

type group struct {
	Dimensions struct {
		Time         string   `json:"time"`
		NamespaceIDs []string `json:"namespaceIds"`
	} `json:"dimensions"`
	Sum struct {
		Requests float64 `json:"requests"`
		Errors   float64 `json:"errors"`
		Duration float64 `json:"duration"`
	} `json:"sum"`
	Max struct {
		StoredBytes float64 `json:"storedBytes"`
	} `json:"max"`
}

// groups gives each every group of the answer with its place among times, -1 for one before them.
func (c *Client) groups(ctx context.Context, accountID, namespaceID string, p Period, a ask, each func(i int, g group)) (times []time.Time, err error) {
	now := time.Now().UTC()
	times, dimension, layout := p.times(now)
	variables := map[string]any{"account": accountID, "namespace": namespaceID, "from": times[0].Add(-a.before).Format(time.RFC3339), "to": now.Format(time.RFC3339)}
	declared, filter := "", ""
	switch {
	case a.object.ID != "":
		declared, filter = ", $object: string", ", objectId: $object"
		variables["object"] = a.object.ID
	case a.object.Name != "":
		declared, filter = ", $object: string", ", name: $object"
		variables["object"] = a.object.Name
	}
	var data struct {
		Viewer struct {
			Accounts []struct {
				Groups []group `json:"groups"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	query := fmt.Sprintf(groupsQuery, declared, a.dataset, a.namespace, filter, dimension, a.dimensions, a.fields)
	if err := c.session.GraphQL(ctx, query, variables, &data); err != nil {
		return nil, err
	}
	if len(data.Viewer.Accounts) == 0 {
		// Reading this as no traffic would be wrong.
		return nil, errors.New("Cloudflare returned no analytics for this account")
	}
	index := map[int64]int{}
	for i, t := range times {
		index[t.Unix()] = i
	}
	for _, g := range data.Viewer.Accounts[0].Groups {
		at, err := time.Parse(layout, g.Dimensions.Time)
		if err != nil {
			return nil, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		if i, ok := index[at.Unix()]; ok {
			each(i, g)
		} else if at.Before(times[0]) {
			each(-1, g)
		}
	}
	return times, nil
}

func newSeries(p Period) Series {
	times, _, _ := p.times(time.Now())
	return Series{Period: p, Values: make([]float64, len(times))}
}

func (s *Series) add(i int, v float64) {
	s.Values[i] += v
	s.Total += v
}

// Traffic returns what was asked of the namespace's objects, or of one with a target. By name it is the objects of that name in every jurisdiction. Cloudflare samples busy namespaces, so the numbers are close rather than exact.
func (c *Client) Traffic(ctx context.Context, accountID, namespaceID string, object Target, p Period) (Traffic, error) {
	t := Traffic{Requests: newSeries(p), Errors: newSeries(p)}
	times, err := c.groups(ctx, accountID, namespaceID, p, ask{dataset: "durableObjectsInvocationsAdaptiveGroups", namespace: "namespaceId", fields: "sum { requests errors }", object: object}, func(i int, g group) {
		t.Requests.add(i, g.Sum.Requests)
		t.Errors.add(i, g.Sum.Errors)
	})
	if err != nil {
		return Traffic{}, err
	}
	t.Requests.Times, t.Errors.Times = times, times
	return t, nil
}

// Duration returns how long the objects were active, in GB-seconds: what Cloudflare bills, for the memory an object is given. It is a few minutes late.
func (c *Client) Duration(ctx context.Context, accountID, namespaceID string, object Target, p Period) (Series, error) {
	s := newSeries(p)
	times, err := c.groups(ctx, accountID, namespaceID, p, ask{dataset: "durableObjectsPeriodicGroups", namespace: "namespaceId", fields: "sum { duration }", object: object}, func(i int, g group) {
		s.add(i, g.Sum.Duration)
	})
	if err != nil {
		return Series{}, err
	}
	s.Times = times
	return s, nil
}

// Storage returns how much the namespace holds. Cloudflare has no such number for one object, nor for one key-value namespace beside others.
func (c *Client) Storage(ctx context.Context, accountID string, ns Namespace, p Period) (Storage, error) {
	s := Storage{Bytes: newSeries(p), Namespaces: 1}
	read := make([]bool, len(s.Bytes.Values))
	// It is read about every hour and a half, so the first hour may have only the reading before it.
	a := ask{dataset: "durableObjectsSqlStorageGroups", namespace: "namespaceId", fields: "max { storedBytes }", before: 6 * time.Hour}
	if !ns.SQLite {
		a.dataset, a.namespace, a.dimensions = "durableObjectsStorageGroups", "namespaceIds_has", "namespaceIds"
	}
	earlier := ""
	times, err := c.groups(ctx, accountID, ns.ID, p, a, func(i int, g group) {
		s.Measured = true
		s.Namespaces = max(s.Namespaces, len(g.Dimensions.NamespaceIDs))
		if i < 0 {
			// Times of one form sort as text.
			if g.Dimensions.Time > earlier {
				earlier, s.Latest = g.Dimensions.Time, g.Max.StoredBytes
			}
			return
		}
		read[i] = true
		s.Bytes.Values[i] = max(s.Bytes.Values[i], g.Max.StoredBytes)
	})
	if err != nil {
		return Storage{}, err
	}
	s.Bytes.Times = times
	for i := range read {
		if !read[i] {
			s.Bytes.Values[i] = s.Latest
		}
		s.Latest = s.Bytes.Values[i]
	}
	return s, nil
}
