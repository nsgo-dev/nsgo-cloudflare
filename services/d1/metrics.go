package d1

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
	// Total is their sum. A latency's is that of the whole period, and a size's its newest one.
	Total float64
}

// Traffic is what was asked of a database.
type Traffic struct {
	// RowsRead and RowsWritten are what Cloudflare bills, counting indexes too. ReadQueries and WriteQueries are how many queries there were, which it does not.
	RowsRead, RowsWritten, ReadQueries, WriteQueries Series
	// Latency is the time in milliseconds that nine of ten queries stayed within, inside the database and without the network's.
	Latency Series
}

// Storage is how large a database was.
type Storage struct {
	// Bytes is the largest reading in each hour or day; where there was none it is the last one's.
	Bytes Series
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

// analyticsQuery asks a dataset for its hours or days, and once more for the whole of them, which percentiles do not add up to.
const analyticsQuery = `query D1($account: string, $database: string, $from: string, $to: string) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      groups: %[1]s(limit: 1000, filter: {databaseId: $database, datetime_geq: $from, datetime_leq: $to}) {
        dimensions { time: %[2]s }
        %[3]s
      }
      %[4]s
    }
  }
}`

// wholeQuery is the part of analyticsQuery that asks for the whole period.
const wholeQuery = `whole: d1AnalyticsAdaptiveGroups(limit: 1, filter: {databaseId: $database, datetime_geq: $from, datetime_leq: $to}) {
        quantiles { queryBatchTimeMsP90 }
      }`

type group struct {
	Dimensions struct {
		Time string `json:"time"`
	} `json:"dimensions"`
	Sum struct {
		ReadQueries  float64 `json:"readQueries"`
		WriteQueries float64 `json:"writeQueries"`
		RowsRead     float64 `json:"rowsRead"`
		RowsWritten  float64 `json:"rowsWritten"`
	} `json:"sum"`
	Quantiles struct {
		P90 float64 `json:"queryBatchTimeMsP90"`
	} `json:"quantiles"`
	Max struct {
		Bytes float64 `json:"databaseSizeBytes"`
	} `json:"max"`
}

// errNoAnalytics is an answer without the account, which would be wrong to read as no traffic.
var errNoAnalytics = errors.New("Cloudflare returned no analytics for this account")

// groups gives each every group of the answer with its place among times, -1 for one of the time before them, and returns those of the whole period.
func (c *Client) groups(ctx context.Context, accountID, databaseID string, p Period, before time.Duration, dataset, fields, more string, each func(i int, g group)) (times []time.Time, whole []group, err error) {
	now := time.Now().UTC()
	times, dimension, layout := p.times(now)
	var data struct {
		Viewer struct {
			Accounts []struct {
				Groups []group `json:"groups"`
				Whole  []group `json:"whole"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	variables := map[string]any{"account": accountID, "database": databaseID, "from": times[0].Add(-before).Format(time.RFC3339), "to": now.Format(time.RFC3339)}
	if err := c.session.GraphQL(ctx, fmt.Sprintf(analyticsQuery, dataset, dimension, fields, more), variables, &data); err != nil {
		return nil, nil, err
	}
	if len(data.Viewer.Accounts) == 0 {
		return nil, nil, errNoAnalytics
	}
	index := map[int64]int{}
	for i, t := range times {
		index[t.Unix()] = i
	}
	for _, g := range data.Viewer.Accounts[0].Groups {
		at, err := time.Parse(layout, g.Dimensions.Time)
		if err != nil {
			return nil, nil, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		if i, ok := index[at.Unix()]; ok {
			each(i, g)
		} else if at.Before(times[0]) {
			each(-1, g)
		}
	}
	return times, data.Viewer.Accounts[0].Whole, nil
}

// Traffic returns what was asked of the database. Cloudflare samples busy ones, so the numbers are close rather than exact, and leaves out what failed before its SQL began.
func (c *Client) Traffic(ctx context.Context, accountID, databaseID string, p Period) (Traffic, error) {
	var t Traffic
	all := []*Series{&t.RowsRead, &t.RowsWritten, &t.ReadQueries, &t.WriteQueries, &t.Latency}
	starts, _, _ := p.times(time.Now())
	for _, s := range all {
		*s = Series{Period: p, Values: make([]float64, len(starts))}
	}
	times, whole, err := c.groups(ctx, accountID, databaseID, p, 0, "d1AnalyticsAdaptiveGroups", "sum { readQueries writeQueries rowsRead rowsWritten } quantiles { queryBatchTimeMsP90 }", wholeQuery, func(i int, g group) {
		if i < 0 {
			return
		}
		for j, v := range []float64{g.Sum.RowsRead, g.Sum.RowsWritten, g.Sum.ReadQueries, g.Sum.WriteQueries} {
			all[j].Values[i] += v
			all[j].Total += v
		}
		t.Latency.Values[i] = g.Quantiles.P90
	})
	if err != nil {
		return Traffic{}, err
	}
	for _, s := range all {
		s.Times = times
	}
	if len(whole) > 0 {
		t.Latency.Total = whole[0].Quantiles.P90
	}
	return t, nil
}

// Storage returns how large the database was. Get has its size now.
func (c *Client) Storage(ctx context.Context, accountID, databaseID string, p Period) (Storage, error) {
	starts, _, _ := p.times(time.Now())
	s := Storage{Bytes: Series{Period: p, Values: make([]float64, len(starts))}}
	read := make([]bool, len(starts))
	earlier := ""
	// The first hour may have only the reading before it. A day more than the longest period is the most Cloudflare keeps.
	times, _, err := c.groups(ctx, accountID, databaseID, p, 24*time.Hour, "d1StorageAdaptiveGroups", "max { databaseSizeBytes }", "", func(i int, g group) {
		s.Measured = true
		if i < 0 {
			// Times of one form sort as text.
			if g.Dimensions.Time > earlier {
				earlier, s.Bytes.Total = g.Dimensions.Time, g.Max.Bytes
			}
			return
		}
		read[i] = true
		s.Bytes.Values[i] = max(s.Bytes.Values[i], g.Max.Bytes)
	})
	if err != nil {
		return Storage{}, err
	}
	s.Bytes.Times = times
	for i := range read {
		if !read[i] {
			s.Bytes.Values[i] = s.Bytes.Total
		}
		s.Bytes.Total = s.Bytes.Values[i]
	}
	return s, nil
}
