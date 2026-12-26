package workers

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// CronRun is a run of a script that a cron trigger started.
type CronRun struct {
	// Cron is the trigger's expression.
	Cron string
	// Scheduled is the time the expression names, and Started when the run began.
	Scheduled, Started time.Time
	// Status is "success", or how the run failed: "scriptThrewException", "exceededResources", "clientDisconnected" or "internalError".
	Status string
	CPU    time.Duration
}

// Failed reports whether the run did not end well.
func (r CronRun) Failed() bool { return r.Status != "success" }

const (
	// maxCronRuns is how many runs CronRuns returns at most, as many as Cloudflare's dashboard has.
	maxCronRuns = 100
	// cronWeeks is how many weeks back it looks: a query of these runs may cover seven days, so each week is one of its own, all in one request.
	cronWeeks = 4
)

// CronRuns returns the latest runs of the script's cron triggers, the newest first: 100 at most, from the last four weeks. A run can be missing, as Cloudflare takes a while to list the latest, up to half an hour for a new script, so one that is not there may have run all the same.
func (c *Client) CronRuns(ctx context.Context, accountID, script string) ([]CronRun, error) {
	const week = 7 * 24 * time.Hour
	now := time.Now().UTC().Truncate(time.Second).Add(time.Second)
	variables := map[string]any{"account": accountID, "script": script, "t0": now.Format(time.RFC3339)}
	var declared, weeks strings.Builder
	for i := range cronWeeks {
		variables[fmt.Sprintf("t%d", i+1)] = now.Add(-time.Duration(i+1) * week).Format(time.RFC3339)
		fmt.Fprintf(&declared, ", $t%d: string", i+1)
		fmt.Fprintf(&weeks, `
      w%d: workersInvocationsScheduled(limit: %d, filter: {scriptName: $script, datetime_geq: $t%d, datetime_lt: $t%d}, orderBy: [datetime_DESC]) {
        cron datetime scheduledDatetime status cpuTimeUs
      }`, i, maxCronRuns, i+1, i)
	}
	query := `query ($account: string, $script: string, $t0: string` + declared.String() + `) {
  viewer {
    accounts(filter: {accountTag: $account}) {` + weeks.String() + `
    }
  }
}`
	var got struct {
		Viewer struct {
			Accounts []map[string][]struct {
				Cron, Status                string
				Datetime, ScheduledDatetime time.Time
				CPUTimeUs                   float64
			}
		}
	}
	if err := c.session.GraphQL(ctx, query, variables, &got); err != nil {
		return nil, err
	}
	if len(got.Viewer.Accounts) == 0 {
		return nil, errNoAnalytics
	}
	runs := []CronRun{}
	for _, part := range got.Viewer.Accounts[0] {
		for _, r := range part {
			runs = append(runs, CronRun{Cron: r.Cron, Scheduled: r.ScheduledDatetime, Started: r.Datetime, Status: r.Status, CPU: time.Duration(r.CPUTimeUs * float64(time.Microsecond))})
		}
	}
	slices.SortFunc(runs, func(a, b CronRun) int { return cmp.Or(b.Started.Compare(a.Started), strings.Compare(a.Cron, b.Cron)) })
	return runs[:min(len(runs), maxCronRuns)], nil
}
