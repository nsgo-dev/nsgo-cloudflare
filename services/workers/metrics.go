package workers

import (
	"context"
	"errors"
	"time"
)

// Metrics are a script's numbers over a stretch of time.
type Metrics struct {
	Requests, Errors, Subrequests int
	// CPUP50 and CPUP99 are the CPU time half and 99% of the requests stay under.
	CPUP50, CPUP99 time.Duration
	// Hours splits the requests by hour, the oldest first, with the hours that had none.
	Hours []Hour
}

// Hour is a script's requests in the hour from Start.
type Hour struct {
	Start            time.Time
	Requests, Errors int
}

// metricsQuery asks for the whole stretch, whose quantiles cannot be made of the hours' own, and for each hour.
const metricsQuery = `query ($account: string, $script: string, $from: string, $to: string) {
  viewer {
    accounts(filter: {accountTag: $account}) {
      total: workersInvocationsAdaptive(limit: 1, filter: {scriptName: $script, datetime_geq: $from, datetime_leq: $to}) {
        sum { requests errors subrequests }
        quantiles { cpuTimeP50 cpuTimeP99 }
      }
      hours: workersInvocationsAdaptive(limit: 1000, filter: {scriptName: $script, datetime_geq: $from, datetime_leq: $to}) {
        dimensions { datetimeHour }
        sum { requests errors }
      }
    }
  }
}`

// errNoAnalytics is for an answer without the account, which would be wrong to read as no traffic.
var errNoAnalytics = errors.New("Cloudflare returned no analytics for this account")

// lastHours is the time of the last n hours up to now, the current one included.
func lastHours(n int) (from, to time.Time) {
	to = time.Now().UTC()
	return to.Truncate(time.Hour).Add(-time.Duration(n-1) * time.Hour), to
}

// Metrics returns the script's numbers for the hours up to now: 24 for the last day, the current hour included. Cloudflare samples the requests of a busy script, so they are close rather than exact.
func (c *Client) Metrics(ctx context.Context, accountID, script string, hours int) (Metrics, error) {
	from, to := lastHours(hours)
	type sum struct{ Requests, Errors, Subrequests int }
	var got struct {
		Viewer struct {
			Accounts []struct {
				Total []struct {
					Sum       sum
					Quantiles struct{ CPUTimeP50, CPUTimeP99 float64 }
				}
				Hours []struct {
					Dimensions struct{ DatetimeHour time.Time }
					Sum        sum
				}
			}
		}
	}
	err := c.session.GraphQL(ctx, metricsQuery, map[string]any{"account": accountID, "script": script, "from": from.Format(time.RFC3339), "to": to.Format(time.RFC3339)}, &got)
	if err != nil {
		return Metrics{}, err
	}
	if len(got.Viewer.Accounts) == 0 {
		return Metrics{}, errNoAnalytics
	}
	account := got.Viewer.Accounts[0]
	m := Metrics{Hours: make([]Hour, hours)}
	for i := range m.Hours {
		m.Hours[i].Start = from.Add(time.Duration(i) * time.Hour)
	}
	for _, h := range account.Hours {
		if i := int(h.Dimensions.DatetimeHour.Sub(from) / time.Hour); i >= 0 && i < hours {
			m.Hours[i].Requests += h.Sum.Requests
			m.Hours[i].Errors += h.Sum.Errors
		}
	}
	if len(account.Total) > 0 {
		t := account.Total[0]
		m.Requests, m.Errors, m.Subrequests = t.Sum.Requests, t.Sum.Errors, t.Sum.Subrequests
		// CPU times come in microseconds.
		m.CPUP50, m.CPUP99 = time.Duration(t.Quantiles.CPUTimeP50*float64(time.Microsecond)), time.Duration(t.Quantiles.CPUTimeP99*float64(time.Microsecond))
	}
	return m, nil
}
