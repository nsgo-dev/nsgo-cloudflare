package workers

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
)

// Period is the time a script's numbers cover, up to now.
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
	// Total is their sum, or for a time that of the whole period, which its parts do not add up to.
	Total float64
}

// Metrics are a script's numbers over a period.
type Metrics struct {
	Requests, Errors, Subrequests Series
	// CPUP50 and CPUP99 are the CPU time that half and 99% of the runs stay under, WallP50 and WallP99 the time from their start to their end, all in milliseconds.
	CPUP50, CPUP99, WallP50, WallP99 Series
	// Outcomes are the ways the runs ended, the most frequent first.
	Outcomes []Outcome
}

// Outcome is how many runs of a script ended in one way.
type Outcome struct {
	// Status is Cloudflare's word: "success", "clientDisconnected", "scriptThrewException", "exceededResources", "internalError" or one that is newer than this package.
	Status string
	Runs   int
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

// metricsQuery asks for the whole period, whose percentiles cannot be made of its parts' own, for each part, and for how the runs ended.
const metricsQuery = `query ($account: string, $script: string, $from: string, $to: string) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      total: workersInvocationsAdaptive(limit: 1, filter: {scriptName: $script, datetime_geq: $from, datetime_leq: $to}) {
        sum { requests errors subrequests }
        quantiles { cpuTimeP50 cpuTimeP99 wallTimeP50 wallTimeP99 }
      }
      parts: workersInvocationsAdaptive(limit: 1000, filter: {scriptName: $script, datetime_geq: $from, datetime_leq: $to}) {
        dimensions { time: %s }
        sum { requests errors subrequests }
        quantiles { cpuTimeP50 cpuTimeP99 wallTimeP50 wallTimeP99 }
      }
      outcomes: workersInvocationsAdaptive(limit: 100, filter: {scriptName: $script, datetime_geq: $from, datetime_leq: $to}) {
        dimensions { status }
        sum { requests }
      }
    }
  }
}`

// errNoAnalytics is for an answer without the account, which would be wrong to read as no traffic.
var errNoAnalytics = errors.New("Cloudflare returned no analytics for this account")

// invocations is a group of a script's runs.
type invocations struct {
	Dimensions struct{ Time, Status string }
	Sum        struct{ Requests, Errors, Subrequests float64 }
	Quantiles  struct{ CPUTimeP50, CPUTimeP99, WallTimeP50, WallTimeP99 float64 }
}

// numbers are those of g in the order of Metrics' series. Cloudflare counts times in microseconds.
func (g invocations) numbers() [7]float64 {
	return [7]float64{g.Sum.Requests, g.Sum.Errors, g.Sum.Subrequests, g.Quantiles.CPUTimeP50 / 1000, g.Quantiles.CPUTimeP99 / 1000, g.Quantiles.WallTimeP50 / 1000, g.Quantiles.WallTimeP99 / 1000}
}

// Metrics returns the script's numbers. Cloudflare samples the runs of a busy script, so they are close rather than exact.
func (c *Client) Metrics(ctx context.Context, accountID, script string, p Period) (Metrics, error) {
	now := time.Now().UTC()
	times, dimension, layout := p.times(now)
	var got struct {
		Viewer struct {
			Accounts []struct{ Total, Parts, Outcomes []invocations }
		}
	}
	err := c.session.GraphQL(ctx, fmt.Sprintf(metricsQuery, dimension), map[string]any{"account": accountID, "script": script, "from": times[0].Format(time.RFC3339), "to": now.Format(time.RFC3339)}, &got)
	if err != nil {
		return Metrics{}, err
	}
	if len(got.Viewer.Accounts) == 0 {
		return Metrics{}, errNoAnalytics
	}
	account := got.Viewer.Accounts[0]
	var m Metrics
	all := [7]*Series{&m.Requests, &m.Errors, &m.Subrequests, &m.CPUP50, &m.CPUP99, &m.WallP50, &m.WallP99}
	for i, s := range all {
		*s = Series{Period: p, Times: times, Values: make([]float64, len(times))}
		if len(account.Total) > 0 {
			s.Total = account.Total[0].numbers()[i]
		}
	}
	for _, g := range account.Parts {
		at, err := time.Parse(layout, g.Dimensions.Time)
		if err != nil {
			return Metrics{}, fmt.Errorf("reading Cloudflare's analytics: %w", err)
		}
		if j := slices.IndexFunc(times, at.Equal); j >= 0 {
			for i, n := range g.numbers() {
				all[i].Values[j] = n
			}
		}
	}
	for _, g := range account.Outcomes {
		m.Outcomes = append(m.Outcomes, Outcome{Status: g.Dimensions.Status, Runs: int(g.Sum.Requests)})
	}
	slices.SortStableFunc(m.Outcomes, func(a, b Outcome) int { return cmp.Compare(b.Runs, a.Runs) })
	return m, nil
}
