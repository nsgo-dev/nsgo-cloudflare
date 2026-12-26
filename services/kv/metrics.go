package kv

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
	// Total is their sum, or the newest one of what does not add up, such as a size.
	Total float64
}

// Operations is what was asked of a namespace, by the kinds Cloudflare bills.
type Operations struct{ Reads, Writes, Deletes, Lists Series }

// Storage is how much a namespace held.
type Storage struct {
	// Keys and Bytes are the largest reading in each hour or day; where there was none they are the last one's.
	Keys, Bytes Series
	// Measured reports whether there was a reading at all.
	Measured bool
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

func newSeries(p Period) Series {
	times, _, _ := p.times(time.Now())
	return Series{Period: p, Values: make([]float64, len(times))}
}

// analyticsQuery asks a dataset for its hours or days.
const analyticsQuery = `query KV($account: string, $namespace: string, $from: string, $to: string) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      groups: %s(limit: 1000, filter: {namespaceId: $namespace, datetime_geq: $from, datetime_leq: $to}) {
        dimensions { time: %s %s }
        %s
      }
    }
  }
}`

type group struct {
	Dimensions struct {
		Time   string `json:"time"`
		Action string `json:"action"`
	} `json:"dimensions"`
	Sum struct {
		Requests float64 `json:"requests"`
	} `json:"sum"`
	Max struct {
		Keys  float64 `json:"keyCount"`
		Bytes float64 `json:"byteCount"`
	} `json:"max"`
}

// groups gives each every group of the answer with its place among times, -1 for one of the time before them.
func (c *Client) groups(ctx context.Context, accountID, namespaceID string, p Period, before time.Duration, dataset, dimensions, fields string, each func(i int, g group)) (times []time.Time, err error) {
	now := time.Now().UTC()
	times, dimension, layout := p.times(now)
	var data struct {
		Viewer struct {
			Accounts []struct {
				Groups []group `json:"groups"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	variables := map[string]any{"account": accountID, "namespace": namespaceID, "from": times[0].Add(-before).Format(time.RFC3339), "to": now.Format(time.RFC3339)}
	if err := c.session.GraphQL(ctx, fmt.Sprintf(analyticsQuery, dataset, dimension, dimensions, fields), variables, &data); err != nil {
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

// Operations returns what was asked of the namespace. Cloudflare samples busy ones, so the numbers are close rather than exact.
func (c *Client) Operations(ctx context.Context, accountID, namespaceID string, p Period) (Operations, error) {
	o := Operations{Reads: newSeries(p), Writes: newSeries(p), Deletes: newSeries(p), Lists: newSeries(p)}
	kinds := map[string]*Series{"read": &o.Reads, "write": &o.Writes, "delete": &o.Deletes, "list": &o.Lists}
	times, err := c.groups(ctx, accountID, namespaceID, p, 0, "kvOperationsAdaptiveGroups", "action: actionType", "sum { requests }", func(i int, g group) {
		if s := kinds[g.Dimensions.Action]; s != nil && i >= 0 {
			s.Values[i] += g.Sum.Requests
			s.Total += g.Sum.Requests
		}
	})
	if err != nil {
		return Operations{}, err
	}
	for _, s := range kinds {
		s.Times = times
	}
	return o, nil
}

// Storage returns how much the namespace held.
func (c *Client) Storage(ctx context.Context, accountID, namespaceID string, p Period) (Storage, error) {
	s := Storage{Keys: newSeries(p), Bytes: newSeries(p)}
	read := make([]bool, len(s.Bytes.Values))
	earlier := ""
	// The first hour may have only the reading before it. A day more than the longest period is the most Cloudflare keeps.
	times, err := c.groups(ctx, accountID, namespaceID, p, 24*time.Hour, "kvStorageAdaptiveGroups", "", "max { keyCount byteCount }", func(i int, g group) {
		s.Measured = true
		if i < 0 {
			// Times of one form sort as text.
			if g.Dimensions.Time > earlier {
				earlier, s.Keys.Total, s.Bytes.Total = g.Dimensions.Time, g.Max.Keys, g.Max.Bytes
			}
			return
		}
		read[i] = true
		s.Keys.Values[i], s.Bytes.Values[i] = max(s.Keys.Values[i], g.Max.Keys), max(s.Bytes.Values[i], g.Max.Bytes)
	})
	if err != nil {
		return Storage{}, err
	}
	for _, one := range []*Series{&s.Keys, &s.Bytes} {
		one.Times = times
		for i := range read {
			if !read[i] {
				one.Values[i] = one.Total
			}
			one.Total = one.Values[i]
		}
	}
	return s, nil
}
