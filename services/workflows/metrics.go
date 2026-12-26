package workflows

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
	// Last7Days and Last30Days come by the day, in UTC. Cloudflare keeps the numbers for 31 days.
	Last7Days
	Last30Days
)

// Series is a number over a period: one of Values from each of Times on, the oldest first and none left out.
type Series struct {
	Period Period
	Times  []time.Time
	Values []float64
	// Total is the number of the whole period: the sum of what is counted, the share or the average of the others.
	Total float64
}

// Runs is what became of a workflow's instances.
type Runs struct {
	// Started, Completed, Errored and Terminated count instances by when they did.
	Started, Completed, Errored, Terminated Series
	// ErrorRate is how many of those that ended errored, from 0 to 1.
	ErrorRate Series
	// Duration is Cloudflare's wall time of an instance that ended, in seconds, on average.
	Duration Series
	// Ended is how many ended at all, without which there is no rate and no duration.
	Ended float64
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

// runsQuery has every type of event, as Cloudflare's own sum of the wall time is over all of them.
const runsQuery = `query Workflows($account: string!, $workflow: string!, $from: Time!, $to: Time!) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      groups: workflowsAdaptiveGroups(limit: 1000, filter: {workflowName: $workflow, datetimeHour_geq: $from, datetimeHour_leq: $to}) {
        count
        dimensions { time: %s eventType }
        sum { wallTime }
      }
    }
  }
}`

// Runs returns what became of a workflow's instances over a period.
func (c *Client) Runs(ctx context.Context, account, workflow string, p Period) (Runs, error) {
	now := time.Now().UTC()
	times, dimension, layout := p.times(now)
	var data struct {
		Viewer struct {
			Accounts []struct {
				Groups []struct {
					Count      float64 `json:"count"`
					Dimensions struct {
						Time  string `json:"time"`
						Event string `json:"eventType"`
					} `json:"dimensions"`
					Sum struct {
						WallTime float64 `json:"wallTime"`
					} `json:"sum"`
				} `json:"groups"`
			} `json:"accounts"`
		} `json:"viewer"`
	}
	if err := c.session.GraphQL(ctx, fmt.Sprintf(runsQuery, dimension), map[string]any{"account": account, "workflow": workflow, "from": times[0].Format(time.RFC3339), "to": now.Format(time.RFC3339)}, &data); err != nil {
		return Runs{}, err
	}
	if len(data.Viewer.Accounts) == 0 {
		// Reading this as no instances would be wrong.
		return Runs{}, errors.New("Cloudflare returned no analytics for this account")
	}
	var r Runs
	for _, s := range []*Series{&r.Started, &r.Completed, &r.Errored, &r.Terminated, &r.ErrorRate, &r.Duration} {
		*s = Series{Period: p, Times: times, Values: make([]float64, len(times))}
	}
	index := map[int64]int{}
	for i, t := range times {
		index[t.Unix()] = i
	}
	counted := map[string]*Series{"WORKFLOW_START": &r.Started, "WORKFLOW_SUCCESS": &r.Completed, "WORKFLOW_FAILURE": &r.Errored, "WORKFLOW_TERMINATED": &r.Terminated}
	for _, g := range data.Viewer.Accounts[0].Groups {
		at, err := time.Parse(layout, g.Dimensions.Time)
		if err != nil {
			return Runs{}, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		i, ok := index[at.Unix()]
		if !ok {
			continue
		}
		r.Duration.Values[i] += g.Sum.WallTime
		r.Duration.Total += g.Sum.WallTime
		if s := counted[g.Dimensions.Event]; s != nil {
			s.Values[i] += g.Count
			s.Total += g.Count
		}
	}
	for i := range times {
		ended := r.Completed.Values[i] + r.Errored.Values[i] + r.Terminated.Values[i]
		if ended == 0 {
			// What ran without coming to an end has no duration yet.
			r.Duration.Values[i] = 0
			continue
		}
		r.Ended += ended
		r.ErrorRate.Values[i] = r.Errored.Values[i] / ended
		r.Duration.Values[i] /= ended
	}
	r.ErrorRate.Total = r.Errored.Total / max(r.Ended, 1)
	r.Duration.Total /= max(r.Ended, 1)
	return r, nil
}
