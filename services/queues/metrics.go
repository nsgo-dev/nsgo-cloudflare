package queues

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
	// Total is the number of the whole period: the sum of what is counted, the average of an average.
	Total float64
	// Measured says that Cloudflare had a reading at all. An hour or day without one is 0.
	Measured bool
}

// Outcomes is what became of the messages that left a queue.
type Outcomes struct {
	// Delivered counts those a consumer acknowledged, DeadLettered those that went to the dead letter queue after their last retry, and Failed those deleted after it.
	Delivered, DeadLettered, Failed Series
	// Retries is how often one was delivered again, on average.
	Retries Series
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

// groupsQuery asks a dataset for its hours or days. Of the documentation's names it uses those of its queries, queueBacklogAdaptiveGroups and queueId, not those of its tables, queuesBacklogAdaptiveGroups and queueID.
const groupsQuery = `query Queues($account: string!, $queue: string!, $from: Time!, $to: Time!) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      groups: %[1]s(limit: 1000, filter: {queueId: $queue, datetime_geq: $from, datetime_leq: $to%[2]s}) {
        dimensions { time: %[3]s %[4]s }
        %[5]s
      }
    }
  }
}`

// ask is a question to one dataset: filter adds to the queue and the time, and dimensions to the time.
type ask struct{ dataset, filter, dimensions, fields string }

type group struct {
	Count      float64 `json:"count"`
	Dimensions struct {
		Time    string `json:"time"`
		Outcome string `json:"outcome"`
	} `json:"dimensions"`
	Avg struct {
		Messages    float64 `json:"messages"`
		Concurrency float64 `json:"concurrency"`
		Retries     float64 `json:"retryCount"`
	} `json:"avg"`
}

// groups gives each every group of the answer with its place among times.
func (c *Client) groups(ctx context.Context, accountID, queueID string, p Period, a ask, each func(i int, g group)) (times []time.Time, err error) {
	now := time.Now().UTC()
	times, dimension, layout := p.times(now)
	var data struct {
		Viewer struct {
			Accounts []struct {
				Groups []group `json:"groups"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	err = c.session.GraphQL(ctx, fmt.Sprintf(groupsQuery, a.dataset, a.filter, dimension, a.dimensions, a.fields),
		map[string]any{"account": accountID, "queue": queueID, "from": times[0].Format(time.RFC3339), "to": now.Format(time.RFC3339)}, &data)
	if err != nil {
		return nil, err
	}
	if len(data.Viewer.Accounts) == 0 {
		// Reading this as an idle queue would be wrong.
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
		}
	}
	return times, nil
}

// average returns a number that each hour or day has one average of.
func (c *Client) average(ctx context.Context, accountID, queueID string, p Period, a ask, value func(g group) float64) (Series, error) {
	s, n := Series{Period: p}, 0
	values := map[int]float64{}
	times, err := c.groups(ctx, accountID, queueID, p, a, func(i int, g group) {
		values[i] = value(g)
		s.Total += values[i]
		n++
	})
	if err != nil {
		return Series{}, err
	}
	s.Times, s.Values, s.Measured = times, make([]float64, len(times)), n > 0
	for i, v := range values {
		s.Values[i] = v
	}
	s.Total /= float64(max(n, 1))
	return s, nil
}

// Backlog returns how many messages waited in a queue, on average. Metrics has how many do now.
func (c *Client) Backlog(ctx context.Context, accountID, queueID string, p Period) (Series, error) {
	return c.average(ctx, accountID, queueID, p, ask{dataset: "queueBacklogAdaptiveGroups", fields: "avg { messages }"}, func(g group) float64 { return g.Avg.Messages })
}

// Concurrency returns how many of its consumer's instances worked on a queue at once, on average.
func (c *Client) Concurrency(ctx context.Context, accountID, queueID string, p Period) (Series, error) {
	return c.average(ctx, accountID, queueID, p, ask{dataset: "queueConsumerMetricsAdaptiveGroups", fields: "avg { concurrency }"}, func(g group) float64 { return g.Avg.Concurrency })
}

// Outcomes returns what became of a queue's messages.
func (c *Client) Outcomes(ctx context.Context, accountID, queueID string, p Period) (Outcomes, error) {
	o, all := Outcomes{}, 0.0
	times, _, _ := p.times(time.Now())
	counts := make([]float64, len(times))
	series := []*Series{&o.Delivered, &o.DeadLettered, &o.Failed, &o.Retries}
	for _, s := range series {
		s.Period, s.Values = p, make([]float64, len(times))
	}
	add := func(s *Series, i int, v float64) {
		s.Values[i] += v
		s.Total += v
	}
	times, err := c.groups(ctx, accountID, queueID, p, ask{dataset: "queueMessageOperationsAdaptiveGroups", filter: `, actionType: "DeleteMessage"`, dimensions: "outcome", fields: "count avg { retryCount }"}, func(i int, g group) {
		switch g.Dimensions.Outcome {
		case "success":
			add(&o.Delivered, i, g.Count)
		case "dlq":
			add(&o.DeadLettered, i, g.Count)
		case "fail":
			add(&o.Failed, i, g.Count)
		}
		// The averages count for as many messages as each is of.
		add(&o.Retries, i, g.Avg.Retries*g.Count)
		counts[i] += g.Count
		all += g.Count
	})
	if err != nil {
		return Outcomes{}, err
	}
	for i, n := range counts {
		o.Retries.Values[i] /= max(n, 1)
	}
	o.Retries.Total /= max(all, 1)
	for _, s := range series {
		s.Times, s.Measured = times, all > 0
	}
	return o, nil
}
